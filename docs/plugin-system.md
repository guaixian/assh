# 插件系统重新规划

现状：插件 = `~/.assh/plugins/<id>/plugin.json` + 本地进程，JSON-RPC over stdio，
只能给 AI 提供工具。问题不在协议，在生态：没有发现、没有安装、没有更新、
没有权限声明，用户只能手动拷目录，所以显得鸡肋。

目标：像包管理器一样好用——搜得到、一键装、能更新、权限透明；
同时守住 assh 的定位：本地优先、凭据不出机器、破坏性操作要审批。

## 插件分四类（能力分级，风险递增）

| 类型 | 形态 | 例子 | 风险 |
|---|---|---|---|
| 配方包 recipe | 纯 JSON：一组命名命令 + 参数 + 风险等级 | k8s 巡检、MySQL 慢查询、证书续期检查 | 低：命令仍走 policy 分级与审批 |
| 工具插件 tool | 现有进程插件，给 AI/对话提供工具 | TLS 检查、云厂商 API、工单系统 | 中：本地进程权限 |
| 斜杠命令包 command | 注册 `/xxx` 命令（可带 @ 主机参数） | `/k8s pods @prod`、`/mysql slow @db` | 低-中：本质是配方/工具的入口 |
| 界面插件 page/theme | 静态页面（沙箱 iframe）或主题令牌 | 拓扑图、成本看板、主题 | 中：只给只读 API 桥 |

第一期只做 recipe + command（纯数据、零代码执行、最好审），
tool 保持现有协议补权限声明，page/theme 放最后。

## 发现与安装

两条来源，统一成一个“市场”页：

1. **官方索引**：`oulanxian/assh-plugins` 仓库维护 `index.json`
   （id、名称、描述、作者、版本、下载 URL、sha256、权限、星标数）。
   assh 拉取后本地搜索、排序、展示。提交插件 = 给索引仓库发 PR，人工审。
2. **GitHub 直装**：粘贴仓库 URL 或 `owner/repo`，assh 读取其
   `plugin.json`（或 `assh-plugin.json`），展示权限与文件清单，
   确认后下载 tarball 到 `~/.assh/plugins/<id>/`。
   也支持按 topic `assh-plugin` 搜索 GitHub 仓库作为发现补充。

安装流程（学 magpie 的导入体验：先看清、再确认、一步到位）：

```
搜索/粘贴 URL → 预览卡片（作者、版本、权限、工具/命令清单、源码链接）
→ 点安装 → 下载 → sha256 校验 → 解压到临时目录 → 校验 manifest
→ 原子移动到 plugins/<id> → 默认启用（配方）/ 默认禁用待确认（进程插件）
```

更新：索引/Release 有新版本时市场页出徽标，一键更新，保留旧版目录可回滚。
卸载：一键删除目录 + 清理启用状态。

## 权限声明（manifest v2）

```json
{
  "id": "k8s-ops",
  "name": "Kubernetes 巡检",
  "version": "1.2.0",
  "type": "recipe",
  "permissions": {
    "network": ["api.github.com"],
    "filesystem": "none",
    "secrets": "none",
    "hosts": "selected"
  },
  "commands": [
    {"name": "k8s-pods", "usage": "/k8s-pods @主机", "risk": "safe",
     "command": "kubectl get pods -A -o wide"}
  ],
  "tools": []
}
```

- `secrets: none` 是默认且推荐：插件永远拿不到主机凭据；
  需要在远端执行的，一律由 assh 代跑命令（走审批），插件只拿到脱敏后输出。
- 进程插件声明 network/filesystem，安装预览时明示；运行时用环境变量
  白名单 + 工作目录隔离，超时与输出截断沿用现有实现。
- 风险等级沿用 safe/caution/destructive，未声明按 destructive 处理（已实现）。

## 与 / 命令、MCP 的关系

- 插件注册的 command 自动出现在对话 `/` 菜单、CLI `assh chat /xxx`、
  MCP prompts 列表里，三处共用同一注册表。
- 插件 tool 自动进 AI 工具列表与 MCP tools/list（已实现）。
- 这样插件的价值立刻可见：装完就能在对话里 `/k8s-pods @prod`。

## 分期

1. **P1 市场骨架**：索引拉取 + 本地搜索 + GitHub 直装 + 更新/卸载，
   先支持 recipe/command 两类纯数据插件；官方索引仓库放 5-8 个示例
   （k8s、docker 深度清理、mysql、redis、nginx、证书、备份检查、端口扫描）。
2. **P2 进程插件补强**：manifest v2 权限、安装预览、默认禁用、
   sha256/签名校验、更新回滚。
3. **P3 界面插件**：沙箱 iframe + 只读数据桥（hosts/runs/masking 统计），
   主题令牌包。

## 不做什么

- 不做云端账号/付费市场，索引就是一个 Git 仓库。
- 不让插件直接持有 SSH 凭据或绕过审批——这是 assh 的底线，
  也是和“随便跑脚本”类工具的差异点。
