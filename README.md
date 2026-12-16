# assh

**本地优先的 AI SSH 运维台。** 一个二进制，管理所有服务器；人在网页里看，AI 通过 CLI / MCP 干活；凭据与真实密钥永远不离开这台机器。

> 界面与动效为 assh 自有设计；Go + 内嵌原生 Web UI + SQLite，一套独立实现。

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
- **实时路由**：网页、CLI 与 MCP 的每一次交互都实时落到对应服务器，显示执行中、终端、待审批、采集与在线状态。
- **确定性脱敏**：密码、私钥、令牌、邮箱、手机号、自定义项目代号在发往 AI 前被替换为确定性占位符；模型输出里的占位符显示前再恢复。真实值不出本机。
- **插件生态**：本地子进程 + `plugin.json` + newline-delimited JSON-RPC；插件工具自动出现在 AI 与 MCP 的工具列表里。
- **有意义的动效**：assh 标记在页面切换与命令开始时轻推雪佛龙、眨眼光标；页面与卡片分层入场；总览提供由 SSE 驱动的实时活动折线图，以及“本机 → 脱敏 → SSH → 服务器”的命令流转线。所有动效都遵循 `prefers-reduced-motion`。
- **可审计**：每次执行、审批、文件操作、设置变更都写入审计日志；数据可导出（不含凭据）。

## 下载与安装

推送 `v*` 标签后，GitHub Actions 会构建全部平台并发布到 [Releases](https://github.com/oulanxian/assh/releases)，附 `SHA256SUMS.txt`。

**桌面版（Chromium 内核）**

- macOS Intel / Apple Silicon：`assh-<version>-mac-x64.dmg`、`assh-<version>-mac-arm64.dmg`
- Windows x64：`assh-<version>-win-x64.exe`（NSIS 安装包）；Windows arm64：`assh-<version>-win-arm64.zip`
- Linux x64 / arm64：`assh-<version>-linux-x64.AppImage`、`.deb`、`.tar.gz`

桌面版只是本地 Go 服务的 Chromium 外壳，数据目录、脱敏与审批逻辑和 CLI 完全相同。

**CLI**

归档命名为 `assh_<version>_<os>_<arch>.tar.gz`（Windows 为 `.zip`），内含 `assh`/`assh.exe`、README 与 LICENSE。覆盖：

- Linux：amd64、arm64、armv7、386、ppc64le、s390x、riscv64、loong64
- macOS：amd64、arm64
- Windows：amd64、arm64、386
- FreeBSD：amd64、arm64
- OpenBSD：amd64、arm64

安装包没有代码签名，macOS 首次打开需右键「打开」，Windows 需在 SmartScreen 中选择「仍要运行」，详见 [desktop/README.md](desktop/README.md)。NetBSD 与 FreeBSD 386 因 `modernc.org/sqlite` 上游暂不支持而未构建。

## 快速开始

要求：Go 1.26+（本项目在 Go 1.27 上构建），Linux / macOS / Windows。

```bash
git clone https://github.com/oulanxian/assh.git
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

网页 **设置 → 模型**：

| 协议 | 说明 | 默认地址 |
| --- | --- | --- |
| `openai` | OpenAI Chat Completions 兼容（官方、Azure 网关、Ollama、OpenRouter、自建代理） | `https://api.openai.com/v1` |
| `anthropic` | Anthropic Messages API | `https://api.anthropic.com/v1` |

填好接口地址与 API Key 后点 **获取模型**，assh 会读取提供商的 `/models` 列表供你选择；提供商没有列表时可以点“手动填写”。Key 使用本地主密钥加密，接口只返回 `sk-…xx` 形式的提示，永远不会回传明文。

## 命令与 MCP

assh 同时是一个给 Agent 用的工具。CLI 本地直连数据库和 SSH 引擎，不依赖 HTTP 服务：

```bash
assh host ls
assh host add --name web1 --addr 10.0.0.5 --user ops --auth key --key ~/.ssh/id_ed25519 --check
assh run web1 'df -h'
assh run web1 'systemctl restart nginx'          # 破坏性操作默认询问 y/N
assh run --yes web1 'systemctl restart nginx'    # 明确批准（标志放在主机前）
assh history --limit 20 web1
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

MCP 调用默认**不自动批准**：遇到 `caution` / `destructive` 命令会登记一条审批，并在原地等待最多 5 分钟，让人在网页右上角的盾牌（审批队列）里接受或拒绝；接受后同一次 MCP 调用继续执行。Agent 不应自动重试。需要无人值守时可显式 `assh mcp --yes`，或在网页设置里选择“自动接受”（风险自负）。

## 实时路由

网页 **路由** 页是一张实时舞台：左侧只显示**已经真正用过**的网页、CLI 或 MCP 入口，某类客户端还没有请求时不会占位；第一次请求到达（包括另一个进程里的 CLI）时会自动出现。中间是本机策略（风险分类、审批闸门、脱敏），右侧是命令可以落到的服务器。AI 对话与网页终端属于网页这一侧，因此不单独占入口。每一次请求都会沿 SSH 线路飞向目标，失败时带着结果飞回；选中的请求会展开完整轨迹（入口 → 风险 → 审批 → 脱敏 → SSH → 结果）以及请求/响应正文，待审批的请求可以直接在轨迹里接受或拒绝。下方是请求列表、按天筛选、回放与统计（请求 / 审批 / 失败），工具栏可以隐藏主机名与地址，便于共享屏幕。

**路由分组** 页按服务器的“分组”字段汇总在线、执行中与待审批数量，可只看某一组、对整组做连接自检，或复制一份不含地址的摘要。它不轮询——全部由 `/api/events` 的 SSE 驱动。

## 脱敏：真实凭据不上传

assh 的脱敏是**确定性**的：同一个密码每次都会变成同一个占位符，因此对话可读、可缓存、可跨轮次引用，但无法从占位符反推原值。

```
原始：hunter2 / 私钥 / alice@corp.example / ghp_xxxxxxxx
发往 AI：{{PASSWORD_7F3K2Q}} / {{KEY_2M8A}} / {{EMAIL_9WQ1}} / {{GITHUB_TOKEN_1X4Q}}
```

映射使用本地主密钥加密保存在 `~/.assh/assh.db`；只有本机的 assh 能在显示前恢复。密码、私钥口令、AI Key 从进入 assh 的第一刻起就被记住并强制脱敏，即使服务器把密码打印到终端也只会以占位符离开本机。

设置里的 **模型** 页只需填接口地址与 API Key，点“获取模型”即可从提供商的 `/models` 读取列表并选择，不必手写模型名。

网页 **脱敏** 页展示每一条请求命中的规则、模型实际收到的脱敏文本与近期趋势；规则开关、自定义敏感词、白名单、`KIND=正则` 与实时预览都在 **设置 → 隐私**。详见 [SECURITY.md](SECURITY.md)。

## 安全模型（摘要）

- 默认只监听 `127.0.0.1`，所有 `/api` 请求需要 Bearer 令牌或 `key=` 换取的 HttpOnly 会话 Cookie。
- SSH 密码与私钥口令使用 AES-256-GCM 加密落盘，API 只返回 `hasPassword` / `hasKeyPass` 布尔值。
- 首次连接采用 TOFU 固定主机指纹；指纹变化时拒绝连接，必须人工在“详情 → 重置指纹”后重新信任。
- 命令先经过风险分类：`safe` 直接执行，`caution` 与 `destructive` 进入审批队列。AI、MCP、网页、CLI 共用同一套策略。
- 写操作默认**逐次确认**：右上角的盾牌会出现计数，打开审批队列可逐个接受/拒绝，或“全部接受”并切换到自动接受。自动接受只跳过确认，不跳过只读模式、风险分类或审计。
- 全局只读模式可一键禁止所有写操作。
- 插件是本地进程，权限与 assh 相同；只安装可信插件。
- 已知边界：本机 root/同用户进程可读取 `~/.assh`；assh 不替代服务器自身的加固、备份与最小权限。

完整威胁模型与报告方式见 [SECURITY.md](SECURITY.md)。

## 界面

全部原生 HTML/CSS/JS，无前端框架、无构建步骤，资源内嵌进二进制。设计语言、色板与动效为 assh 自有：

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

桌面外壳在 `desktop/`，是启动同一个本地服务的 Chromium（Electron）窗口：

```bash
go build -o desktop/bin/assh ./cmd/assh
cd desktop
npm ci
npm start
```

发布由标签触发，工作流会同时构建 CLI 与三端桌面安装包：

```bash
git tag v0.1.0
git push origin v0.1.0
```

更多打包与签名说明见 [desktop/README.md](desktop/README.md)。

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

参考与灵感：xterm.js（终端）、Warpgate / Teleport（访问治理）、Ansible（批量运维）、sshwifty / ttyd（Web 终端）。assh 的取舍是**本地单人优先**：先把一个人的多机运维做顺，再谈团队。

## 路线图

见 [ROADMAP.md](ROADMAP.md)。近期重点：命令片段管理、批量执行 UI、会话录制与回放、定时任务、指标历史、RBAC/SSO。

## 许可与致谢

assh 以 MIT 许可发布，见 [LICENSE](LICENSE)。界面设计令牌与动效为 assh 自有；终端为 xterm.js。完整归属与第三方许可见 [ATTRIBUTION.md](ATTRIBUTION.md)。
