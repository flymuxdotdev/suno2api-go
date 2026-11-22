# Suno Cookie Exporter

Chrome / Edge 浏览器扩展，用于导出 Suno 的 Clerk 登录凭据。导出文件就是 suno2api 管理后台「导入账号」表单对应的 JSON，可以直接整份粘贴进 refreshToken 输入框自动填充。

```json
{
  "refreshToken": "__client cookie 的值（必填）",
  "sessionId": "sess_xxxx（必填）",
  "clerkVersion": "5.117.0",
  "accessToken": "eyJ...（可选，约 1h，导入时后台会重新刷新，仅作参考）",
  "expiresAt": "2026-10-09T12:00:00Z（可选，accessToken 的 exp）",
  "email": "you@example.com（可选，来自 accessToken JWT）",
  "name": "suno-you@example.com"
}
```

字段来源：

- `refreshToken` 是 `auth.suno.com` 上的 **HttpOnly `__client` cookie**，页面 JS 读不到，扩展通过 `chrome.cookies` API 从当前标签页所属的 cookie store 读取。它是唯一能让 suno2api 长期刷新 access token 的凭据（过期以月计）。
- `sessionId`（`sess_...`）来自 Clerk 的 `GET /v1/client` 响应体（`last_active_session_id`）或 `/v1/client/sessions/<sid>/tokens` 请求 URL。`webRequest` 读不到响应体，所以扩展在页面 MAIN world 里 hook 了 `fetch`/XHR；同时 background 的 `webRequest` 监听器从 URL 里兜底提取。
- `clerkVersion` 来自 Clerk 请求 URL 的 `_clerk_js_version` 查询参数，未捕获时默认 `5.117.0`（与后端默认一致）。
- `accessToken`（access JWT）来自 `studio-api*.suno.com` 请求的 `Authorization: Bearer` 头或 `/tokens` 响应体。约 1 小时过期，**不能替代 refreshToken**；未捕获时省略，导入后后台会用 refreshToken + sessionId 重新刷一个。

账号名在 JWT 里能读到邮箱时用 `suno-{email}`，否则 `suno-{时间戳}`。

## 安装

1. 打开 `chrome://extensions` 或 `edge://extensions`
2. 开启右上角「开发者模式」
3. 点击「加载已解压的扩展程序」
4. 选择本仓库目录 `tools/suno-cookie-exporter/`

升级扩展后，在 `chrome://extensions` 的扩展卡片上点「重新加载」。Popup 顶部应显示 `Extension v1.0.0`；若显示更旧版本说明还没重载成功。重载前已打开的 suno.com 标签页不必关闭，background 会在扩展启动时重新注入；但重载之前发生的 Clerk 请求不会留下捕获记录，需要刷新一次页面。

## 使用

1. 在浏览器登录 `https://suno.com`（会跳到 auth.suno.com 完成 Clerk 登录）
2. 等页面完全加载（让 Clerk 完成一次 `/v1/client` 请求；popup 显示 Session ID: captured 即可）
3. 点击扩展图标，确认各状态行
4. 点击 `Export suno2api JSON`，保存 JSON 文件
5. 打开管理后台 → 账号 → 导入，把整个 JSON 文件内容**粘贴进 refreshToken 输入框**，表单会自动填充；也可以手动把 `refreshToken`、`sessionId` 两个字段分别复制进去

refreshToken 或 sessionId 缺失时扩展会拒绝导出并给出提示。缺 accessToken 不影响——导入时后台会先用 refreshToken 向 `auth.suno.com` 换新 token，换不动就不入库。

## 为什么需要插件

Suno 用 Clerk 鉴权，关键凭据要么是 HttpOnly cookie（`__client`），要么只出现在跨域请求的响应体和请求头里（session id、access JWT），控制台 `document.cookie` 一概读不到。本扩展通过 `chrome.cookies` 读 cookie jar，用 background `webRequest`（`Authorization` 头、Clerk URL 参数）+ 页面内 `fetch`/XHR hook（响应体）双路捕获，互为兜底。

## 无痕模式

扩展从当前活动标签页所属的 cookie store 导出。若在无痕窗口使用 Suno：

1. 在扩展详情页开启「在无痕模式下启用」
2. 在无痕窗口打开 suno.com 并登录
3. 从该无痕标签页打开扩展并导出

## 来源

架构：MV3 + webRequest + MAIN world hook；导出格式对齐 suno2api 的账号导入格式（`ImportAccountRequest`）。
