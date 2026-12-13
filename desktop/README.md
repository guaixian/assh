# assh desktop

assh desktop 是一个很薄的 Chromium（Electron）外壳：它启动与 CLI 完全相同的本地 Go 服务，把窗口指向 `127.0.0.1` 上的 assh 网页，窗口关闭时一并停止服务。没有云端中转，也没有第二套数据目录。

## 本地开发

```bash
# 1. 在仓库根目录构建当前平台的服务端
go build -o desktop/bin/assh ./cmd/assh

# 2. 安装桌面依赖并启动
cd desktop
npm install
npm start
```

`main.js` 会优先使用 `desktop/bin/assh`，找不到时回退到仓库根目录的 `assh`。数据目录与 CLI 一致：默认 `~/.assh`，可用 `ASSH_HOME` 覆盖。

## 本地打包

```bash
cd desktop
npx electron-builder --mac --arm64      # macOS
npx electron-builder --win --x64        # Windows（建议在 Windows 上执行）
npx electron-builder --linux --x64      # Linux（建议在 Linux 上执行）
```

产物写入仓库根目录的 `dist/desktop/`。打包前同样需要把对应平台的服务端放到 `desktop/bin/`（Windows 为 `assh.exe`），Electron 会把该目录作为 `extraResources` 放进安装包。

## 发布

推一个 `v*` 标签即可触发 [`.github/workflows/release.yml`](../.github/workflows/release.yml)：

```bash
git tag v0.1.0
git push origin v0.1.0
```

GitHub Actions 会并行构建：

- 17 个 CLI 目标（Linux、macOS、Windows、FreeBSD、OpenBSD 的 amd64/arm64/386/ARMv7/ppc64le/s390x/riscv64/loong64）；
- macOS 的 dmg + zip（Intel 与 Apple Silicon）；
- Windows 的 NSIS 安装包 + zip（x64 与 arm64）；
- Linux 的 AppImage + deb + tar.gz（x64 与 arm64）。

全部产物和 `SHA256SUMS.txt` 会附在同一个 GitHub Release 上。也可以在 Actions 页面手动运行 `release` 工作流并填写已有标签。

## 签名说明

当前发布包没有代码签名与公证：

- macOS 首次打开需要右键 →「打开」，或到「系统设置 → 隐私与安全性」放行；
- Windows SmartScreen 可能提示未知发布者，选择「更多信息 → 仍要运行」；
- Linux AppImage 需要 `chmod +x` 后运行。

桌面外壳本身不读取 SSH 凭据，也不直接联网；所有凭据、脱敏和 SSH 连接都在本地 Go 服务里完成。
