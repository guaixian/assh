# 插件协议

assh 的插件是**本地子进程**：一个目录、一个 manifest、一个可执行程序。assh 通过 stdin/stdout 与它交换 newline-delimited JSON-RPC。没有动态库、没有 WASM、没有语言绑定——任何能读一行 JSON、写一行 JSON 的程序都可以是插件。

> 插件以你的用户权限运行，assh **不做沙箱**。安装插件等于信任并运行它的代码。

## 1. 目录结构

```
~/.assh/plugins/
└── tls-expiry/
    ├── plugin.json      # 必需：manifest
    └── plugin.py        # 由 command 指向的可执行文件/脚本
```

目录名可以与 manifest 的 `id` 不同；`id` 是数据库里的启用键，也是 AI 工具名的来源。

## 2. Manifest

```json
{
  "id": "tls-expiry",
  "name": "TLS 证书检查",
  "version": "0.1.0",
  "description": "检查任意 HTTPS 站点的证书到期时间。",
  "author": "your-team",
  "homepage": "https://example.com",
  "command": ["python3", "plugin.py"],
  "tools": [
    {
      "name": "tls_expiry",
      "description": "返回证书颁发者、到期时间与剩余天数。",
      "parameters": {
        "type": "object",
        "properties": {
          "host": { "type": "string", "description": "域名" },
          "port": { "type": "integer", "description": "默认 443" }
        },
        "required": ["host"]
      },
      "risk": "safe"
    }
  ],
  "pages": []
}
```

| 字段 | 必需 | 说明 |
| --- | --- | --- |
| `id` | 建议 | 唯一标识；缺省时使用目录名 |
| `name` | 否 | 展示名 |
| `version` | 否 | 语义化版本 |
| `description` | 否 | 列表页与 AI 描述 |
| `command` | **是** | argv 数组，工作目录是插件目录 |
| `tools[].name` | **是** | 工具名（在插件内唯一） |
| `tools[].description` | 建议 | 会进入模型上下文 |
| `tools[].parameters` | 建议 | JSON Schema；缺省为空对象 |
| `tools[].risk` | 建议 | `safe` / `caution` / `destructive`（也接受 `write` 等别名，按 caution 处理） |
| `pages` | 否 | 预留：未来在网页挂载自定义页面 |

`command` 的 `argv[0]` 可以是绝对路径、PATH 中的命令，或相对于插件目录的文件。不要依赖 shell；assh 直接 `exec`，不会展开引号。

## 3. 协议

### 3.1 消息格式

stdin 每行一个 JSON 请求；stdout 每行一个 JSON 响应。允许插件向 stdout 打印调试日志——无法解析的行会被忽略，但**更推荐写 stderr**（assh 目前丢弃 stderr）。

请求：

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1","client":"assh"}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tls_expiry","arguments":{"host":"example.com"}}}
{"jsonrpc":"2.0","id":3,"method":"shutdown"}
```

响应：

```json
{"jsonrpc":"2.0","id":1,"result":{"ok":true,"protocolVersion":"1"}}
{"jsonrpc":"2.0","id":2,"result":{"content":"人类可读文本","data":{"daysRemaining":71}}}
{"jsonrpc":"2.0","id":3,"result":{"ok":true}}
```

错误：

```json
{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"connect timeout"}}
```

规则：

- `id` 必须原样返回；不匹配的响应会被忽略。
- `initialize` 必须先成功，否则后续工具不会调用。
- `tools/call` 的 `result` 可以是对象（`content` / `data` / `text`）或任意 JSON 值。对象形式下：
  - `content`：字符串，最终回填给模型的文本；
  - `data`：结构化数据，网页会单独展示；`content` 为空时回退为 `data` 的 JSON；
  - `text`：`content` 的旧别名。
- 每次调用 assh 都会启动新进程、initialize、调用一次工具、发送 `shutdown`、然后杀掉进程。**插件应把每次调用视为无状态**。
- 初始化与工具响应合计超时 30 秒；单行上限 4MB。

### 3.2 生命周期

```
spawn → initialize → tools/call → shutdown → kill
```

没有常驻进程、没有后台任务、没有热更新。这样做的代价是每次调用有进程启动开销；收益是状态简单、崩溃隔离、权限边界清晰。需要长期运行的逻辑应做成独立服务，再让插件通过 HTTP 访问它。

## 4. 在 assh 中暴露的名字

AI / MCP 看到的工具名会被扁平化为：

```
plugin__<plugin-id>__<tool-name>
```

非 `[A-Za-z0-9_.-]` 字符替换为 `_`。例如 `tls-expiry` + `tls_expiry` → `plugin__tls-expiry__tls_expiry`。

网页 **插件** 页会直接展示工具的原始名与风险，并提供参数输入框，可在不经过 AI 的情况下测试插件。

HTTP 端点：

```bash
curl -s -X POST http://127.0.0.1:3470/api/plugins/tls-expiry/call \
  -H 'Authorization: Bearer <token>' \
  -H 'Content-Type: application/json' \
  -d '{"tool":"tls_expiry","arguments":{"host":"example.com"}}'
```

非 `safe` 工具会创建审批并保持 HTTP 请求打开，直到网页批准/拒绝或 4 分钟超时。**没有** `approved:true` 捷径。

## 5. 审批与只读

- `risk: "safe"`：直接调用。
- `risk: "caution"` / `"destructive"`：进入审批队列。AI 对话会阻塞在 Gate；网页调用会等待；CLI/MCP 的 `--yes` 会跳过（显式选择）。
- 全局只读模式会拒绝所有非 safe 插件工具。
- 审批卡显示 `plugin <id>.<tool> <arguments-json>`；参数可能包含本机真实值（assh 在调用工具前会恢复占位符），因此审批卡不会把内容发到外部。

## 6. 安全建议

1. **只安装可信插件。** 插件没有沙箱，能读你的 SSH 目录、环境变量与网络。
2. **最小依赖。** 优先使用标准库；避免 `curl | sh`、动态下载二进制。
3. **声明真实风险。** 如果插件会修改远程状态，就写 `caution`/`destructive`；不要为了“顺手”全部标成 safe。
4. **不要打印秘密。** 插件的 stdout 会进入模型上下文（随后仍经过脱敏，但最好一开始就别输出）。
5. **限制网络。** 能本地完成的事不要外发；需要外部 API 时，明确在描述里写出来。
6. **固定版本。** 生产环境把插件目录纳入配置管理，审阅 diff 后再更新。

## 7. 示例插件：TLS 证书检查

仓库自带 `examples/plugin/tls-expiry/`：

```bash
mkdir -p ~/.assh/plugins
cp -R examples/plugin/tls-expiry ~/.assh/plugins/
```

它只使用 Python 标准库，连接目标 TLS 端口并读取证书：

```bash
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tls_expiry","arguments":{"host":"example.com"}}}' \
  '{"jsonrpc":"2.0","id":3,"method":"shutdown"}' \
  | python3 examples/plugin/tls-expiry/plugin.py
```

输出中的 `daysRemaining` 可用于 AI 判断“哪些证书该续了”，也可以直接在插件页查看。

## 8. 调试清单

| 现象 | 排查 |
| --- | --- |
| 插件页显示“plugin.json 无效” | JSON 语法、`command` 是否为数组 |
| 调用返回 `plugin exited before responding` | 手动把 JSON 行喂给脚本；检查是否在 stdout 打印了非 JSON 内容 |
| 调用超时 | 是否在等网络/交互输入；30 秒上限 |
| 工具没有出现在 AI 列表 | 插件是否启用、manifest 是否有 `tools`、名称是否为空 |
| 审批后仍失败 | 全局只读是否开启；审批是否超时；插件自身错误 |
| 脚本找不到 | `command[0]` 是否在 PATH；相对路径是相对插件目录 |

## 9. 路线图（插件相关）

- 插件签名与来源校验；
- 每次调用的资源限制（CPU/内存/网络）与可选沙箱；
- 常驻插件进程与工具级流式输出；
- `pages`：插件在网页挂载自定义面板；
- 插件市场/索引（默认关闭，需显式信任）。
