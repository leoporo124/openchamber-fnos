# OpenChamber for fnOS

飞牛 fnOS 原生应用，提供 **OpenChamber Admin**（部署、服务、工作区、快照和日志管理）与 **OpenChamber WebUI**（项目和 AI 编程会话）两个入口。支持 x86_64。

## 安装

从 [GitHub Releases](https://github.com/leoporo124/openchamber-fnos/releases/latest) 下载 `openchamber-x86.fpk`，并可使用同页的 `SHA256SUMS` 校验。

1. 安装 FPK 和依赖 `nodejs_v24`；运行时还需要 Node.js 24.14.0 或更高的 24.x 版本，以及系统 Git。
2. 按安装向导选择数据位置和运行用户；安装后不应更改这两项。
3. 打开 **OpenChamber Admin**，在线部署运行环境，再打开 **OpenChamber WebUI** 配置模型并选择项目。

FPK 不包含 OpenChamber 运行包，首次部署及后续更新需要联网。默认使用 `latest` 渠道；也可在设置中选择 `canary`。

## 网络与访问

- 部署时可设置 npm 源和网络代理。国内 npm 镜像直连；外部下载使用显式配置的代理，否则在 NAS 的 `127.0.0.1:7890` 有代理监听时自动使用该 HTTP／混合端口，未监听则直连。运行时代理另由「应用于服务进程」开关控制；适用于 HTTP／HTTPS 代理，不接管 SSH 形式的 Git 地址。
- 飞牛网关中的 Admin、管理 API 和 WebUI 要求飞牛管理员身份。独立端口 `3001` 只代理 WebUI；未设置访问密码时仅监听本机，设置密码后才接受远程连接。外部反向代理应将域名根路径转发至该端口，启用 WebSocket，并关闭 SSE 缓冲；参见[反向代理适配说明](./docs/REVERSE_PROXY_ADAPTATION.md)。
- 飞牛文件管理器集成需要从飞牛桌面的 **OpenChamber WebUI** 图标进入。独立浏览器或不具备飞牛宿主连接的外部反代页面不能调用该功能。
- 快照备份应用数据，不包括项目源码；项目目录请另行备份。还原到不同运行版本时需要联网安装对应版本。部署和更新不允许降级；运行包回滚不能撤销上游数据迁移，更新前建议先创建快照。

## 构建

需要 x86_64 Linux 或 Windows、Node.js 24、npm 和 Go 1.27.3 或更新的兼容工具链。Linux 执行 `bash build.sh`，Windows 执行 `build.cmd`，产物均为 `fnpack/openchamber.fpk`。Go 后端源码和测试位于 `cmd/openchamber/`。

首次构建从飞牛官网下载 `fnpack 1.2.3` 并缓存，每次使用前校验 SHA-256。离线使用打包器时，将 `FNPACK_BIN` 指向同版官方可执行文件（Linux 需有执行权限，Windows 使用 `.exe` 后缀）。源码版本见 [manifest](fnpack/manifest)；GitHub Actions 可手动构建，也会在推送与清单版本一致的 `v*` 标签时自动构建并发布 Release。
