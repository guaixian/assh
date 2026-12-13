# assh

**本地优先的 AI SSH 运维台。** 一个二进制，管理所有服务器；人在网页里看，AI 通过 CLI / MCP 干活；凭据与真实密钥永远不离开这台机器。

> 界面与动效致敬 [magpie](https://github.com/k8gege/magpie)（MIT）。assh 不是 Magpie 的分支，而是一套独立实现：Go + 内嵌原生 Web UI + SQLite。

```
┌──────────────────────────────────────────────────────────────┐
│  assh                                                         │
│                                                               │
│  overview   hosts   terminal   history   chat   insights      │
│  ─────────────────────────────────────────────────────────    │
│  SSH 连接池 ── 执行/PTY/SFTP ── 策略与审批 ── 脱敏 ── 审计     │
│        │              │              │           │           │
│     SQLite        SSE / WS        AI 工具循环   插件 JSON-RPC  │
└──────────────────────────────────────────────────────────────┘
```

## 为什么是 assh

日常运维被切成很多孤岛：SSH 客户端、命令历史、监控面板、AI 聊天窗口、脚本仓库。assh 把它们放回一个安静的工作台：

- **多服务器**：密码、私钥、SSH Agent、跳板机、分组、标签、只读模式、TOFU 主机指纹。
- **命令执行**：真实 SSH 执行，SSE 实时输出，按服务器保存完整历史（stdout/stderr/退出码/耗时/风险/来源）。
- **真实终端**：xterm.js + SSH PTY，WebSocket 双向流，窗口自适应。
- **文件、进程、服务、容器**：SFTP 浏览/上传/下载/删除/建目录；`ps`、`systemctl`、`docker` 一屏查看。
- **AI 对话运维**：OpenAI 兼容或 Anthropic Messages；模型可以列服务器、采集信息、执行命令、读写文件、操作服务；破坏性操作停下来等人批准。
- **AI 可调用的接口**：`assh` CLI 与 stdio MCP server，让 Claude Desktop、Codex、Cursor 等 Agent 直接把这台机器当作运维工具。
- **本地网关**：OpenAI 兼容的 `/v1/models` 与 `/v1/chat/completions`，任意客户端都能连；请求先在本机脱敏，再发往你配置的提供商，调用记录实时可见。
- **实时路由**：网页、CLI 与 MCP 的每一次交互都实时落到对应服务器，显示执行中、终端、待审批、采集与在线状态。
- **Magpie 式脱敏**：密码、私钥、令牌、邮箱、手机号、自定义项目代号在发往 AI 前被替换为确定性占位符；模型输出里的占位符显示前再恢复。真实值不出本机。
- **插件生态**：本地子进程 + `plugin.json` + newline-delimited JSON-RPC；插件工具自动出现在 AI 与 MCP 的工具列表里。
- **Magpie 式动效**：喜鹊在启动、悬停与命令开始时振翅摆尾；页面与卡片分层入场；总览提供由 SSE 驱动的实时活动折线图，以及“本机 → 脱敏 → SSH → 服务器”的命令流转线。所有动效都遵循 `prefers-reduced-motion`。
- **可审计**：每次执行、审批、文件操作、设置变更都写入审计日志；数据可导出（不含凭据）。

## 快速开始

要求：Go 1.26+（本项目在 Go 1.27 上构建），Linux / macOS。

```bash
git clone https://github.com/guaixian/assh.git
cd assh
go build -o assh ./cmd/assh
./assh serve
```

打开终端里打印的带 `?key=` 的地址。默认监听 `127.0.0.1:3470`，用本地随机令牌保护；令牌保存在 `~/.assh/token`。

```bash
./assh serve --open             # 启动并打开浏览器
./assh serve --no-auth          # 仅建议在本机回环地址、可信环境使用
./assh token                    # 查看当前令牌
./assh token --rotate           # 轮换令牌（旧浏览器会话失效）
./assh status                   # 查看服务状态
```

数据目录默认 `~/.assh`，可用 `ASSH_HOME` 或 `--home` 覆盖：

```
~/.assh/
├── assh.db        SQLite（服务器、历史、会话、审计；凭据字段为密文）
├── key            AES-256-GCM 主密钥（首次启动生成）
├── token          本地访问令牌
├── plugins/       插件目录
└── logs/          预留
```

### 配置 AI

网页 **设置 → AI 提供商**：

| 协议 | 说明 | 默认地址 |
| --- | --- | --- |
| `openai` | OpenAI Chat Completions 兼容（官方、Azure 网关、Ollama、OpenRouter、自建代理） | `https://api.openai.com/v1` |
| `anthropic` | Anthropic Messages API | `https://api.anthropic.com` |

填写模型（如 `gpt-4.1`、`claude-sonnet-4-5`）、API Key、可选自定义地址。Key 使用本地主密钥加密，接口只返回 `sk-…xx` 形式的提示，永远不会回传明文。

## 命令与 MCP

assh 同时是一个给 Agent 用的工具。CLI 本地直连数据库和 SSH 引擎，不依赖 HTTP 服务：

```bash
assh host ls
assh host add --name web1 --addr 10.0.0.5 --user ops --auth key --key ~/.ssh/id_ed25519 --check
assh run web1 'df -h'
assh run web1 'systemctl restart nginx'          # 破坏性操作默认询问 y/N
assh run web1 'systemctl restart nginx' --yes    # 明确批准
assh history web1 --limit 20
assh put web1 ./nginx.conf /etc/nginx/nginx.conf
assh get web1 /var/log/nginx/error.log ./error.log
assh chat '检查所有服务器磁盘，找出占用最大的目录并给出清理建议'
assh import-ssh                                  # 从 ~/.ssh/config 导入
```

MCP（stdio）：

```json
{
  "mcpServers": {
    "assh": {
      "command": "/absolute/path/to/assh",
      "args": ["mcp"]
    }
  }
}
```

可用工具：`list_hosts`、`probe_host`、`run_command`、`read_file`、`list_dir`、`service_action`、`get_history`，以及所有已启用插件暴露的工具（命名 `plugin__<plugin-id>__<tool>`）。

MCP 调用默认**不自动批准**：遇到 `caution` / `destructive` 命令会返回 `approval required` 与审批 id，让人在网页里批准。Agent 不应重试。需要无人值守时可显式 `assh mcp --yes`（风险自负）。

## 本地网关与实时路由

assh 的网页内置一个 OpenAI 兼容网关，把设置里配置的模型开放给任意客户端：

```bash
curl http://127.0.0.1:3470/v1/chat/completions \
  -H "Authorization: Bearer $ASSH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4.1","messages":[{"role":"user","content":"检查磁盘"}]}'
```

Base URL、API Key、模型与调用记录都在网页 **网关** 页。请求在离开本机前经过同一套确定性脱敏；模型回复里的占位符在返回前恢复。`GET /v1/models` 返回当前配置的模型，`stream: true` 会返回 SSE 分块。

网页 **路由** 页是一张实时舞台：左侧是网页、CLI 与 MCP 三个真实客户端，中间是本机策略（风险分类、审批闸门、脱敏），右侧是命令可以落到的服务器。AI 对话与网页终端属于网页这一侧，网关是模型入口而不是 SSH 客户端，因此不单独占一个入口。每一次请求都会沿 SSH 线路飞向目标，失败时带着结果飞回；选中的请求会展开完整轨迹（入口 → 风险 → 审批 → 脱敏 → SSH → 结果）以及请求/响应正文。下方是请求列表、按天筛选、回放与统计（请求 / 审批 / 失败），工具栏可以隐藏主机名与地址，便于共享屏幕。

**模型账号** 位于路由页顶部：可以为网关配置多个账号或 Key，每个账号有自己的模型、额度窗口（周 / 5 小时 / 月）与用量。网关按**额度优先**排序——有余量的账号里额度最先重置的排第一，以周额度为准；只有 5 小时额度的按 5 小时重置；用到 90% 以上的等其他账号都无法响应时才用；失败后休息中的排最后。相同会话会留在原账号，避免丢掉厂商的提示缓存。每次调用都会记录账号、耗时、Token、首字耗时、速度、缓存命中率与完整决策轨迹，显示在“最近一个请求是怎么路由的”里。

**路由分组** 页按服务器的“分组”字段汇总在线、执行中与待审批数量，可只看某一组、对整组做连接自检，或复制一份不含地址的摘要。网关调用不进入 SSH 舞台，只出现在「模型账号 → 最近一个请求」与网关页。它不轮询——全部由 `/api/events` 的 SSE 驱动。

账号管理：`GET/POST /api/ai/accounts`、`DELETE /api/ai/accounts/{id}`、`POST /api/ai/accounts/{id}/reset`。密钥加密保存在本机，接口只返回是否已保存。

## 脱敏：真实凭据不上传

assh 的脱敏是**确定性**的：同一个密码每次都会变成同一个占位符，因此对话可读、可缓存、可跨轮次引用，但无法从占位符反推原值。

```
原始：hunter2 / 私钥 / alice@corp.example / ghp_xxxxxxxx
发往 AI：<PASSWORD_7F3K2Q> / <KEY_2M8A> / <EMAIL_9WQ1> / <GITHUB_TOKEN_1X>
```

映射使用本地主密钥加密保存在 `~/.assh/assh.db`；只有本机的 assh 能在显示前恢复。密码、私钥口令、AI Key 从进入 assh 的第一刻起就被记住并强制脱敏，即使服务器把密码打印到终端也只会以占位符离开本机。

网页 **脱敏** 页可开关密钥类/个人数据/内网 IP 规则，添加自定义敏感词、白名单、`KIND=正则` 规则，并实时预览。详见 [SECURITY.md](SECURITY.md)。

## 安全模型（摘要）

- 默认只监听 `127.0.0.1`，所有 `/api` 请求需要 Bearer 令牌或 `key=` 换取的 HttpOnly 会话 Cookie。
- SSH 密码与私钥口令使用 AES-256-GCM 加密落盘，API 只返回 `hasPassword` / `hasKeyPass` 布尔值。
- 首次连接采用 TOFU 固定主机指纹；指纹变化时拒绝连接，必须人工在“详情 → 重置指纹”后重新信任。
- 命令先经过风险分类：`safe` 直接执行，`caution` 与 `destructive` 进入审批队列。AI、MCP、网页共用同一套策略。
- 全局只读模式可一键禁止所有写操作。
- 插件是本地进程，权限与 assh 相同；只安装可信插件。
- 已知边界：本机 root/同用户进程可读取 `~/.assh`；assh 不替代服务器自身的加固、备份与最小权限。

完整威胁模型与报告方式见 [SECURITY.md](SECURITY.md)。

## 界面

全部原生 HTML/CSS/JS，无前端框架、无构建步骤，资源内嵌进二进制。设计语言、色板与动效参考 Magpie 的 `app.css`（MIT）：

- 页面淡入上移、卡片错峰入场、悬停抬升、在线脉冲、模态缩放、Toast 滑入；
- 侧栏、顶栏、命令面板（⌘K）、实时活动栏（SSE 推送每条命令与输出）；
- 明暗主题跟随系统并可手动切换；
- 移动端抽屉式侧栏与底部弹层。

## 架构

```
cmd/assh            CLI、serve、MCP、host/run/history/put/get/chat
internal/config     路径、CLI 配置、ssh_config 解析
internal/vault      AES-256-GCM 密钥库
internal/store      SQLite schema / CRUD / 统计 / 审计
internal/redact     确定性脱敏、恢复、预览
internal/policy     命令风险分类与只读判定
internal/sshmgr     SSH/SFTP/PTY 连接池、探针、进程/服务/容器
internal/ai         OpenAI / Anthropic 流式客户端、工具循环、审批
internal/server     HTTP API、SSE、WebSocket、审批 Gate、插件端点
internal/plugin     插件发现与 JSON-RPC 宿主、内置配方
internal/mcp        stdio MCP server
web                 内嵌网页（index.html / app.css / app.js / theme.js / vendor）
```

关键数据流：

1. **网页执行**：浏览器 → `POST /api/exec` → 策略分类 → 直接执行或生成审批 → SSE `run_start` / `run_output` / `run_end` → 历史与活动栏。
2. **AI 执行**：对话 → 模型返回工具调用 → 同一个策略与审批 Gate → 工具结果先脱敏再回填模型 → 最终回答恢复占位符后显示。
3. **终端**：`POST /api/hosts/{id}/terminal` 创建一次性会话 → WebSocket 附着 PTY → 双向数据与 `resize`。
4. **插件**：AI/MCP/网页调用 → 风险声明 → 审批（非 safe）→ 子进程 `initialize` / `tools/call` → 输出脱敏。

更多设计取舍见 [DESIGN.md](DESIGN.md)。

## 插件

一个插件就是一个目录：

```
~/.assh/plugins/tls-expiry/
├── plugin.json
└── plugin.py
```

`plugin.json` 声明命令与工具 schema，assh 通过 stdin/stdout 的 JSON-RPC 调用。仓库自带一个可直接安装的示例：

```bash
mkdir -p ~/.assh/plugins
cp -R examples/plugin/tls-expiry ~/.assh/plugins/
# 重启 assh，或到「插件」页点「重新扫描」
```

之后你可以在插件页直接调用它，也可以让 AI 使用 `plugin__tls-expiry__tls_expiry`。协议、manifest 字段、错误处理与安全建议见 [PLUGINS.md](PLUGINS.md)。

## 开发

```bash
go test ./...
go vet ./...
go build ./...
```

如果 Go 不在 PATH（例如自定义安装）：

```bash
export PATH=/Users/you/.local/go/bin:$PATH
```

国内网络拉依赖时可使用代理：

```bash
export HTTPS_PROXY=http://127.0.0.1:10808 HTTP_PROXY=http://127.0.0.1:10808
export GOPROXY=https://proxy.golang.org,direct
```

前端没有 package.json / 构建链。改完 `web/*` 后重新 `go build` 即可（`go:embed` 会打包）。

## 与同类工具的定位

| | assh | 传统 SSH 客户端 | Web 面板 | 纯 AI Agent |
| --- | --- | --- | --- | --- |
| 多服务器与历史 | ✅ | ✅ | ✅ | 常缺 |
| 真实交互终端 | ✅ | ✅ | 部分 | ❌ |
| 本地凭据加密 + 脱敏 | ✅ | 部分 | 常上传云端 | 视实现 |
| 破坏性操作人工审批 | ✅ | 无此概念 | 部分 | 常缺 |
| AI 原生工具接口（CLI + MCP） | ✅ | ❌ | ❌ | ✅ |
| 插件生态 | ✅ | 少见 | 部分 | 部分 |
| 单二进制、本地优先 | ✅ | ✅ | ❌ | 部分 |

参考与灵感：Magpie（界面与动效）、xterm.js（终端）、Warpgate / Teleport（访问治理）、Ansible（批量运维）、sshwifty / ttyd（Web 终端）。assh 的取舍是**本地单人优先**：先把一个人的多机运维做顺，再谈团队。

## 路线图

见 [ROADMAP.md](ROADMAP.md)。近期重点：命令片段管理、批量执行 UI、会话录制与回放、定时任务、指标历史、RBAC/SSO。

## 许可与致谢

assh 以 MIT 许可发布，见 [LICENSE](LICENSE)。界面设计令牌与动效参考 Magpie；终端为 xterm.js。完整归属见 [ATTRIBUTION.md](ATTRIBUTION.md)。
