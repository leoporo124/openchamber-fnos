# 反向代理与飞牛网关适配

本文说明 fnOS 网关和独立端口的访问方式，以及外部反向代理的必要设置。当前 Admin 版本见 [manifest](../fnpack/manifest)；上游 OpenChamber WebUI 会通过 `latest` 或 `canary` 在线更新，路径兼容性应随上游版本复核。fnOS 桌面、手机 App、FnConnect 和外部代理的行为可能不同，需分别验证。

## 访问入口

- 飞牛网关通过安装目录的 Unix Socket 提供 Admin：`/app/openchamber/`；WebUI 位于 `/app/openchamber/fngateway/`。
- WebUI 服务自身仅监听 `127.0.0.1:3000`。独立 HTTP 代理默认监听 `127.0.0.1:3001`，只提供 WebUI，不提供 Admin API。
- 没有密码时独立代理仅能从 NAS 本机访问。设置应用访问密码后，它才监听远程地址；局域网或其他设备访问时应配置密码并限制网络访问范围。
- 外部反向代理应将完整域名的根路径转发至独立代理端口。当前网关适配固定路径 `/app/openchamber/fngateway/`，不支持任意自定义子路径；Admin 中的「自定义外部地址」只影响概览页按钮。

## 外部代理设置

代理服务器需保留客户端 `Host`，透传 `X-Forwarded-Proto`，提供有效 HTTPS 证书，并：

- 支持 WebSocket Upgrade，且连接超时足以覆盖长会话；
- 对 SSE 关闭响应缓冲；
- 按需提高请求体大小限制，以支持文件上传。

示例（Nginx，域名和证书路径请替换为实际值）：

```nginx
server {
    listen 443 ssl;
    server_name openchamber.example.com;
    ssl_certificate /path/to/fullchain.pem;
    ssl_certificate_key /path/to/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:3001;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_buffering off;
        proxy_read_timeout 3600s;
        client_max_body_size 100m;
    }
}
```

若 Nginx 与 fnOS 不在同一网络命名空间，须确保 `3001` 可从代理主机访问。使用容器或其他主机反代时，在 Admin 中设置访问密码；不要把无密码的 NAS 回环端口直接暴露到网络。

外部 HTTPS 的 PWA、Service Worker、通知和浏览器权限还取决于客户端和安全上下文，不能仅凭代理配置推定可用。fnOS 网关访问则依赖其内嵌浏览器、网关和账号权限。

## 认证与来源校验

飞牛网关下的 Admin、管理 API 和 WebUI 需要管理员身份；WebUI 可再设置应用访问密码。应用密码不替代飞牛管理员鉴权。独立代理仅代理 WebUI，并在设置密码后要求登录。登录状态由服务端 Cookie 保存；更改密码或重启宿主应用后需重新登录。密码连续输错三次会按网关用户或独立端口客户端地址冷却一小时；经同一外部代理访问时，客户端可能共用错误计数。

网关连接经 Unix Socket 对端 UID 校验后才信任飞牛管理员请求头；当前许可 Root 及系统中 UID 为 1–999 的 `nginx`、`www-data` 账户。飞牛官方文档说明了用户请求头，但未保证网关进程账户固定为这些名称，因此仍需在目标设备核实。若管理员页面出现 502 或连接重置，检查实际网关进程 UID、账户和 Socket 路径；若返回 403，核对飞牛管理员权限及网关转发请求头。不要通过关闭校验来绕过兼容问题。

独立代理要求请求来源与当前 Host 相符，不信任客户端自行提交的转发 Host。外部反代应保留原始 Host 并转发协议；网关来源校验使用已认证的本地 Socket 连接，不将单独的 Origin 或管理员请求头视为身份凭据。

## 飞牛文件管理器

目录定位集成需要从飞牛桌面的 **OpenChamber WebUI** 图标进入，使 WebUI 能连接飞牛宿主。Admin 概览按钮打开的新标签页、独立端口或没有宿主连接的外部反代无法调用飞牛文件管理器，会提示从飞牛桌面进入。定位文件时打开其父目录；服务运行账户和飞牛当前登录用户分别需要有目录访问权限。此功能不会调用 Linux `xdg-open`。

## 出站网络代理

此设置用于部署、更新和可选的服务进程出站连接，与上文的入站反向代理无关。默认 npm 源为国内镜像；国内镜像及配置的非官方 npm 源主机名会绕过代理，官方 npm 源和其他外部下载遵循代理设置。地址留空时，仅在 `127.0.0.1:7890` 已监听时自动使用它，不扫描其他端口，未监听则直连。显式配置优先，可使用 HTTP、HTTPS 或 SOCKS5；启用「应用于服务进程」时只支持 HTTP 或 HTTPS。

运行时代理设置变更会重启运行中的 OpenChamber 和托管 OpenCode，进行中的会话任务可能中断。代理只通过应用支持的环境变量传递，不接管使用自定义网络配置的工具，也不接管 `git@host:path` 形式的 SSH Git 操作。代理服务晚于 OpenChamber 启动时，重启服务可重新检测 NAS 本机代理。

## 排查清单

1. 先在 NAS 本机检查 WebUI 服务和独立代理端口，再检查外部代理的 DNS、证书、Host 与转发协议。
2. 验证 WebSocket 会话、SSE 实时输出、终端连接和文件上传；确认外部代理已关闭 SSE 缓冲并允许长连接。
3. 从飞牛桌面入口测试文件管理器集成；外部反代中的文件管理器提示属于入口能力限制。
4. 若网关认证失败，核对网关进程账户、Socket 和管理员请求头；不要移除对端 UID 或管理员身份校验。
5. 如需定位路径兼容性问题，检查当前 OpenChamber 版本下的页面刷新、静态资源、字体、Worker/WASM、manifest、Service Worker 及通知行为。HTTPS/PWA 能力应在实际 fnOS 客户端逐一测试。

官方上游反代说明：[OpenChamber REVERSE_PROXY.md](https://github.com/openchamber/openchamber/blob/main/docs/REVERSE_PROXY.md)。
