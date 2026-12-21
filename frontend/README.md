# ModelSurge Upstream 管理端

同一套 Flutter 源码支持 Windows 桌面与 Web。桌面端保留窗口管理、开机自启动、本机登录态导入与原有配置持久化；Web 端使用浏览器能力，桌面专属控件不会显示。

## Web 构建

```sh
flutter pub get
flutter build web --release
```

产物位于 `build/web/`，支持两种发布方式：

- **同域托管（默认）**：仓库根目录执行 `docker compose up -d --build backend`，Go 后端将 Web 产物嵌入二进制，在 `http://localhost:12344/` 同域提供管理端和 `/admin` API。服务地址留空，输入 `MSU_ADMIN_KEY` 登录。
- **独立静态站**：将 `build/web/` 整目录发布到支持 SPA 回退的静态服务器，登录页填写后端 HTTP(S) 地址；后端 `.env` 配置 `MSU_CORS_ORIGINS=https://管理端域名` 后重建服务。多个来源用逗号分隔，默认不开放跨域。

Web 默认只在内存保存管理密钥，刷新后需重新登录；勾选“记住我”才写入浏览器 localStorage，公共浏览器不要勾选。公网发布必须使用 HTTPS，并建议增加反向代理访问控制。

## Windows 回归

```sh
flutter analyze
flutter test
flutter build windows --release
```
