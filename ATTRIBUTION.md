# 归属与第三方许可

assh 以 MIT 许可发布。它站在一些优秀项目与开源社区的肩膀上。

## 设计参考

- **Magpie**（yetone，MIT）— 前端设计与动效的灵感来源之一。未使用其源码或资产。
  <https://github.com/yetone/magpie>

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
