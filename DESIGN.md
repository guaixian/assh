# assh 设计说明

## 1. 目标与取舍

assh 的目标不是做一个“更大的 SSH 客户端”，而是把**一个人的多机运维**压缩到一个安静的表面里：看得见每台机器的状态，发得出命令，留得下证据，并且让 AI 在同样的边界内工作。

三个硬约束决定了架构：

1. **凭据不上传。** 浏览器拿不到明文密码/私钥；AI 只看得到脱敏后的内容。这要求凭据存储、脱敏与 HTTP 层都做在同一边界内。
2. **本地优先、单二进制。** 用户 `go build` 之后就能跑，不需要数据库、消息队列、前端构建、容器编排。网页资源 `go:embed` 进二进制。
3. **AI 与人在同一条执行路径上。** AI 不能拥有绕过策略的“后门”；审批、风险分类、审计必须是共享中间层。

因此选择：

- **Go 1.26+**：与 Magpie 同栈，单二进制、`go:embed`、`x/crypto/ssh` 成熟、部署成本低。Rust 也能做，但本项目的瓶颈不在运行时性能，而在“本地工具”的分发与迭代速度。
- **原生 HTML/CSS/JS**：Magpie 本身不是 React 应用；直接复用其设计令牌与交互节奏，避免引入构建链。
- **SQLite（`modernc.org/sqlite`，纯 Go）**：零 CGO、单文件、便于备份/导出。
- **SSE + WebSocket**：命令流是单向增量，SSE 足够且自动重连；终端需要双向低延迟，走 WebSocket。
- **本地令牌**：默认只监听回环地址，仍要求 Bearer/Cookie 令牌，避免同机其他网页通过浏览器发起 CSRF 式请求。

## 2. 分层

```
┌──────────────────────────── web（内嵌）────────────────────────────┐
│ index.html · app.css · app.js · theme.js · vendor/xterm            │
└───────────────┬───────────────────────────────┬────────────────────┘
                │ fetch / SSE / WebSocket        │
┌───────────────▼───────────────────────────────▼────────────────────┐
│ internal/server                                                    │
│  routes · auth guard · SSE hub · approval gate · terminal WS       │
└───────┬───────────────┬───────────────┬───────────────┬────────────┘
        │               │               │               │
┌───────▼──────┐ ┌──────▼──────┐ ┌──────▼──────┐ ┌──────▼─────────┐
│ internal/ai  │ │ internal/   │ │ internal/   │ │ internal/      │
│ tool loop    │ │ policy      │ │ redact      │ │ plugin         │
│ providers    │ │ risk levels │ │ placeholders│ │ JSON-RPC host  │
└───────┬──────┘ └─────────────┘ └──────┬──────┘ └────────────────┘
        │                               │
┌───────▼───────────────────────────────▼────────────────────────────┐
│ internal/sshmgr        internal/vault        internal/store        │
│ pool · exec · PTY      AES-GCM + HMAC       SQLite schema/CRUD     │
│ SFTP · probe           per-purpose keys     runs/approvals/audit   │
└────────────────────────────────────────────────────────────────────┘
```

依赖方向是单向的：`server` 依赖 `ai`/`sshmgr`/`store`；`ai` 依赖 `sshmgr`/`redact`/`policy`/`plugin`；底层包不知道 HTTP 的存在。CLI、MCP、网页因此共享同一套引擎。

## 3. 数据模型

SQLite 表（`internal/store`）：

| 表 | 作用 | 关键字段 |
| --- | --- | --- |
| `hosts` | 服务器 | `id,name,addr,port,username,auth_type,password_enc,key_path,key_pass_enc,jump,group,tags,note,read_only,host_key,last_status,last_latency_ms` |
| `runs` | 每次命令执行 | `id,host_id,host_name,command,via,risk,actor,status,exit_code,stdout,stderr,truncated,duration_ms,started_at,finished_at,approval_id,redacted` |
| `approvals` | 待批准/已决定的操作 | `id,host_id,host_name,command,risk,reason,actor,status,run_id,created_at,decided_at` |
| `chat_sessions` / `chat_messages` | 对话 | 会话标题、消息角色/内容/工具步骤 JSON |
| `snippets` | 命令片段与内置配方 | `id,name,command,description,risk,builtin` |
| `audit` | 审计 | `actor,action,host_id,detail,risk,ip,at` |
| `settings` | 键值设置 | AI 配置、脱敏选项、全局只读、插件开关、令牌统计 |
| `plugins` | 插件启用状态 | `id,enabled,settings,updated_at` |

约定：

- 凭据列只存密文；`HostView` 序列化时只暴露 `hasPassword` / `hasKeyPass`。
- `runs.redacted` 记录“在 AI 看到之前本机已经脱敏了多少处”，用于审计与界面提示。
- 删除服务器保留历史（历史记录里冗余了 `host_name`），避免审计断链。

## 4. 关键流程

### 4.1 网页执行

```
POST /api/exec
  → resolveHost
  → policy.Classify(command)
  → host.ReadOnly && !AllowedOnReadOnly ? 403
  → global read-only && !safe ? 403
  → NeedsApproval ? 保存 approval + PendingWeb + SSE approval : execAsync
  → SSE run_start / run_output / run_end
  → runs 更新 + 审计 + hosts_changed
```

审批通过时：

- 网页发起的命令：`PendingWeb` 里保存了原始主机/命令/超时，批准后启动执行。
- AI 发起的命令：`Gate` 中有一个等待者，批准后放行，AI 继续这一轮对话。

### 4.2 AI 工具循环

```
messages → redactMessages（每轮重新脱敏）
  → provider.Stream(toolDefs)
  → tool calls
  → runTool（list_hosts / run_command / service_action / 插件…）
  → 审批（Gate）→ 执行
  → 工具结果 RedactForced 后再回填模型
  → 最终文本 Restore 占位符 → 浏览器
```

为什么每轮都重新脱敏：用户可能刚在对话里手打了一个密钥；工具输出也可能带回新的敏感值。脱敏不是一次性过滤器，而是出站边界。

### 4.3 终端

`POST /api/hosts/{id}/terminal` 只创建一次性会话元数据；WebSocket 附着时才真正建立 SSH PTY。这样浏览器可以在拿到会话 id 后立即连接，避免长轮询，也方便把终端能力留给未来“共享会话”使用。

### 4.4 插件

```
manifest 发现 → 工具注入 AI/MCP 列表（plugin__id__tool）
调用 → 启动子进程 → initialize → tools/call → shutdown
        ↑ 30s 超时、4MB 行缓冲、stdout 容错
```

插件声明 `risk`。`safe` 直接调用；`caution`/`destructive` 进入与人相同的审批队列。插件是本地进程，**不做沙箱**——这是明确的信任边界，而不是疏忽。

## 5. 前端设计

### 5.1 设计语言

从 Magpie 的 `app.css` 抄来的是“安静表面”的参数，而不是像素级复制：

- 浅色 `--bg #f4f4f6` / 卡片 `#fff` / 强调 `#4f46e5`；深色 `#1a1a1e` / `#232327` / `#a5b4fc`。
- 圆角、1px 线、极浅阴影、胶囊标签；信息密度高但不拥挤。
- 动效服务于“发生了什么”：页面 0.36s 上移淡入、卡片按 42ms 错峰、在线点 2.6s 脉冲、审批卡上浮、Toast 弹性入场。`prefers-reduced-motion` 下全部收敛。
- 右侧活动栏是核心差异点：SSE 把每条 `run_start`/`run_output`/`run_end`/`approval` 变成可读事件，命令输出以终端风格就地滚动。

### 5.2 路由与状态

- hash 路由：`#overview`、`#hosts`、`#terminal/<hostId>`、`#history`……
- 全局状态 `S` 只保存视图需要的东西：`state`（服务器/统计/审批/活动）、当前页、筛选、聊天流、探针缓存。
- 页面函数返回 HTML 字符串，`render()` 统一替换；抽屉/模态/Toast 独立挂载，避免整页重排。
- 事件委托集中在 `document` 上：`data-act` → `ACTIONS`，`data-form` → 表单处理器。这样动态 HTML 不需要重复绑定。

### 5.3 页面

| 页面 | 主要内容 |
| --- | --- |
| 总览 | 统计卡、审批、快捷执行、服务器卡、最近命令 |
| 服务器 | 搜索、卡片、连接检查、添加/编辑、SSH config 导入 |
| 终端 | 主机选择、xterm、连接状态、窗口自适应 |
| 命令历史 | 左侧筛选列表、右侧命令详情/输出/重跑/删除 |
| 对话运维 | 会话侧栏、主机上下文、流式消息、工具步骤、审批 |
| 洞察 | 逐主机负载/内存/磁盘/能力采集 |
| 插件 | 内置配方、已安装插件、工具调用、启停 |
| 脱敏 | 规则开关、自定义词/白名单/正则、实时预览 |
| 设置 | AI、安全、只读、令牌、本机数据、CLI/MCP 示例 |

## 6. 风险分类与审批

`internal/policy` 用正则与关键词把命令分成：

- `safe`：`ls`、`df`、`uptime`、`systemctl status`、`docker ps` 等只读诊断。
- `caution`：安装、重定向写文件、`sed -i`、`systemctl reload`、未明确列入的写操作。
- `destructive`：`rm -rf`、`mkfs`、`dd`、`shutdown`、`reboot`、`DROP DATABASE`、覆盖 `/etc` 等。

分类不是沙箱，也不是防绕过机制——用户仍可在终端里直接输入任何命令。它解决的是**默认路径的安全**：AI 与快捷执行默认不会在没有人类点头的情况下做危险动作。

## 7. 与 Magpie 的关系

Magpie 是 Go + 原生 Web UI 的 SSH 工具，assh 借鉴了：

- 设计令牌、色板、圆角/阴影/胶囊/动效节奏；
- 单二进制、内嵌网页的分发方式；
- “AI 与真实 SSH 会话并置”的产品直觉。

assh 没有复用 Magpie 的后端代码或数据模型；新增了本地脱敏引擎、审批 Gate、插件协议、MCP/CLI 工具接口、多协议 AI 客户端。归属说明见 [ATTRIBUTION.md](ATTRIBUTION.md)。

## 8. 调研过的同类项目

| 项目 | 汲取 |
| --- | --- |
| Magpie | 界面语言、单二进制、AI + SSH 的产品形态 |
| Warpgate / Teleport | 访问治理、审计、会话边界 |
| sshwifty / ttyd | Web 终端与 PTY 桥接 |
| Ansible | 批量执行与幂等操作的思路（assh 暂以单机为主） |
| GitHub Actions / Terraform Cloud | 审批与运行记录的可视化 |
| OpenAI / Anthropic API | 工具调用、流式输出与系统提示的约束方式 |

## 9. 已知缺口

- 没有团队/多用户/RBAC；令牌是单用户单令牌。
- 没有会话录制（asciinema 式）与回放；终端输出只存在于当前会话。
- 没有定时任务/巡检调度；配方需要手动或 AI 触发。
- 没有指标长期存储；洞察页是即时探针。
- 插件无沙箱、无签名；供应链安全依赖用户判断。
- 批量执行后端已具备（`/api/batch-exec`），前端只提供了单机快捷执行与配方，批量 UI 仍在路线图中。
