# Honk Gateway (`honkd` + `honk-panel`)

基于 `honk-core` (eBPF tcx) + `mosdns` 的轻量级透明代理网关控制面与现代化 Web 控制台。

## 目录结构

- `honkd/` — 零外部依赖的单二进制 Go 控制面：内嵌 `honk-panel` 静态资源与运行时组件包、反向代理 `/api/*`（支持 SSE 实时流）、提供 `/sys/*` 宿主机运维/调优/DNS/升级/备份接口与原生安装器。
- `honk-panel/` — Vue 3 + Vite 控制台前端：高清深浅主题全球航线概览、交互式流量导流拓扑、节点管理与延迟探测、分流规则编排、DNS 引擎（mosdns）与统一组件升级中心。
- `.github/workflows/honk-gateway-release.yml` — GitHub Actions 自动构建与发布流水线（`linux/amd64` + `linux/arm64`）。

## 自动构建与发布

- **推送代码到 `honk-gateway` 分支**：自动构建前端、跑通 Go 单元测试、拉取最新运行时组件（`honk-core` / `mosdns` / `nexttrace` / `GeoData`）并打包 `linux/amd64` 与 `linux/arm64` 单文件二进制与安装包，产物上传至 GitHub Actions Artifacts。
- **推送标签 `honk-gateway-v*`（如 `honk-gateway-v0.1.0-beta.7`）**：在完成构建后自动创建 GitHub Release 并附带全部二进制、`.tar.gz` 安装包、`install.sh` 与 `SHA256SUMS`。
- **手动触发**：在 GitHub Actions 页面选择 **Honk Gateway Release** 点击 `Run workflow` 即可按需构建或发布。

## 本地快速构建

```powershell
# 构建前端并交叉编译 linux/amd64 + linux/arm64（含全套单元测试）
.\honkd\build.ps1 -Version "0.1.0-beta.7" -BuildPanel
```

构建产物位于 `honkd/dist/`：

- `honkd-linux-amd64` / `honkd-linux-arm64`（含 `.sha256sum`）
- `honk-gateway-v0.1.0-beta.7-linux-amd64.tar.gz` / `arm64.tar.gz`
- `install.sh` / `SHA256SUMS`

## 单独运行测试

```bash
cd honkd && go test ./...
cd honk-panel && npm ci && npm run build
```

## 网关部署

从 GitHub Releases 下载对应架构的安装包，解压到 Debian/Ubuntu 网关主机后以 root 执行：

```bash
tar -xzf honk-gateway-v0.1.0-beta.7-linux-amd64.tar.gz
sudo bash install.sh
```

更多 CLI 与接口说明见 [honkd/README.md](honkd/README.md)。
