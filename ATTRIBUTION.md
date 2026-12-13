# 归属与第三方许可

assh 以 MIT 许可发布。它站在一些优秀项目与开源社区的肩膀上。

## 设计参考

- **Magpie** — SSH / AI 运维工具，MIT，Copyright (c) 2026 yetone。
  assh 的浅色/深色设计令牌、圆角/阴影/胶囊样式、页面与卡片动效节奏参考了 Magpie 的 `app.css`，并使用相同的前端技术栈（原生 HTML/CSS/JS + 单二进制内嵌资源）作为起点。assh 的后端、数据模型、脱敏引擎、审批 Gate 与插件协议均为独立实现，不复用 Magpie 源码。
  品牌中的喜鹊图形取自 Magpie 的 logo（MIT），振翅、摆尾与点头关键帧（`wing-flap` / `tail-flick` / `bird-bob`）改编自其 `app.css`，用于致敬。
  <https://github.com/k8gege/magpie>

- **Warpgate / Teleport / sshwifty / ttyd** — 产品与协议设计的调研对象（访问治理、Web 终端、审计）。未复制代码。

## 运行时依赖

### Go 模块

见 `go.mod` / `go.sum`。主要包括：

- `golang.org/x/crypto` — SSH、SSH Agent（BSD-3-Clause）
- `github.com/pkg/sftp` — SFTP 客户端（BSD-2-Clause）
- `github.com/coder/websocket` — WebSocket（MIT）
- `modernc.org/sqlite` — 纯 Go SQLite（BSD-3-Clause 等，详见模块）

### 前端 vendor

- **xterm.js** — 终端组件，MIT，Copyright (c) 2014 The xterm.js authors；包含 term.js 的部分版权（Copyright (c) 2012-2013 Christopher Jeffrey）。
  `web/vendor/xterm.css`、`xterm.js`、`addon-fit.js` 保留原始版权头与 MIT 许可。
  <https://github.com/xtermjs/xterm.js>

- 字体：使用系统字体栈（SF Pro / PingFang SC / Segoe UI 等），不随项目分发字体文件。

## 图标

界面中的方块、三角、圆点等符号为 CSS/内联 SVG 绘制，或来自通用几何形状；不包含第三方图标库。

## 示例插件

`examples/plugin/tls-expiry/` 为 assh 原创示例，MIT，随主项目发布。

## 商标

Magpie、xterm.js 及上述项目的名称与标识属于其各自所有者。assh 与它们没有官方关联，提及仅为归属与来源说明。
