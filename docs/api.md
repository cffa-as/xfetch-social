# API 文档

> 最近修改：2026-12-17

![API](https://img.shields.io/badge/API-HTTP%20JSON-0A66C2)
![Auth](https://img.shields.io/badge/Auth-Bearer-111?logo=jsonwebtokens&logoColor=white)

`xfetch-social` 对外提供 HTTP JSON API，用于打开目标页面、执行页面动作并返回 HTML 或 Markdown。

默认地址：`http://<host>/`

## 认证

所有接口都需要 Bearer token：

```http
Authorization: Bearer <config.token>
```

token 来自服务配置文件 `deploy/config/xfetch-social.yaml` 中的 `token`。缺失或错误返回 `401 unauthorized`。

## 接口总览

| 方法 | 路径 | 鉴权 | 用途 |
|---|---|---|---|
| `POST` | `/v1/scrape` | 是 | 页面抓取与会话操作 |

---

## `POST /v1/scrape`

在隔离的浏览器上下文中打开目标页面，按需注入 Cookie、执行页面动作并返回 HTML 或 Markdown；也可通过 session 连续完成多步操作。

### 请求头

```http
Authorization: Bearer <config.token>
Content-Type: application/json
X-Request-ID: <optional client request id>
```

请求体最大 1MB，不接受未定义的字段。响应头 `X-Request-ID` 会回传请求 ID；未传或格式非法时由服务端生成。

### 请求字段

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|---|---|---:|---|---|
| `url` | string | 条件 | - | 目标页面，必须是 `http` / `https`，与 `session_id` 互斥 |
| `format` | string | 否 | `markdown` | 输出格式：`html`、`markdown` 或 `raw`（原样返回响应体到 `body` 字段，适合 JSON API/纯文本） |
| `cookie` | string | 否 | - | Cookie 请求头字符串，按父域注入当前浏览器 context |
| `headers` | object | 否 | `{}` | 受控的通用请求头；支持 `User-Agent`、`Accept`、`Accept-Language`、`Referer`、`Origin`、`Authorization` 等；禁止 `Cookie`、`Host`、传输层头、代理转发头，最多 50 个 |
| `actions` | array | 否 | `[]` | 页面动作列表，见下方说明 |
| `keep_session` | bool | 否 | `false` | 保留浏览器上下文，响应返回 `session_id` |
| `session_id` | string | 条件 | - | 复用已有 session，与 `url` 互斥 |
| `close_session` | bool | 否 | `false` | 关闭 session，必须带 `session_id`，不能与 `actions`、`keep_session` 同时使用 |
| `timeout_ms` | int | 否 | `60000` | 整个请求的总超时预算，范围 `1000`–`300000` |
| `wait_ms` | int | 否 | `0` | 导航和页面动作完成后、读取内容前额外等待的毫秒数，范围 `0`–`30000`，计入 `timeout_ms` 总预算 |
| `fetch_mode` | string | 否 | `auto` | 取页模式：`auto`、`browser`、`http`。`auto` 先尝试 HTTP，失败或空壳时升级浏览器；`http` 不启动 Chromium，且不能搭配 `actions`、`wait_ms`、`keep_session`、`session_id`、`close_session` |

`url` 和 `session_id` 至少提供一个。

### 抓取示例

```bash
curl -X POST http://127.0.0.1/v1/scrape \
  -H "Authorization: Bearer <config.token>" \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://example.com",
    "format": "html",
    "timeout_ms": 60000
  }'
```

带 Cookie 和页面动作：

```json
{
  "url": "https://www.xiaohongshu.com/search_result?keyword=AI%E5%AE%A2%E6%9C%8D",
  "format": "html",
  "cookie": "a1=...; web_session=...",
  "fetch_mode": "browser",
  "actions": [
    {"type": "click", "selector": "#user"},
    {"type": "wait_for_selector", "selector": ".user-list-item", "state": "visible"}
  ],
  "timeout_ms": 90000
}
```

### 页面动作

`actions` 按顺序执行，每个动作完成后固定等待 200ms。

| `type` | 字段 | 说明 |
|---|---|---|
| `click` | `selector` | 点击元素；点击后尝试等待 `domcontentloaded`，最多 10 秒 |
| `fill` | `selector`、`value` | 等待输入框可见，全选后填写 `value` |
| `press` | `key`，可选 `selector` | 发送按键；提供 `selector` 时先等待元素可见并聚焦，再发送按键 |
| `scroll` | `selector` 或 `delta_y` | 有 `selector` 时滚动到元素可见；否则按 `delta_y` 垂直滚动，默认 `800` |
| `wait_for_selector` | `selector`，可选 `state` | 等待元素状态：`visible`（默认）、`attached`、`hidden`、`detached` |
| `wait_for_response` | `url_contains` | 等待响应 URL 包含指定子串；匹配从本次 `actions` 开始后收到的响应，避免快速响应漏匹配 |

每个动作都可以带可选 `timeout_ms`（`1`–`300000`），单动作超时仍受请求总预算 `timeout_ms` 限制。每个动作完成后固定等待 200ms。

动作示例：

```json
[
  {"type": "fill", "selector": "input.search-input", "value": "AI客服"},
  {"type": "press", "selector": "input.search-input", "key": "Enter"},
  {"type": "wait_for_response", "url_contains": "/api/search"},
  {"type": "wait_for_selector", "selector": ".result-item", "state": "visible"},
  {"type": "scroll", "delta_y": 800}
]
```

### 会话复用

同一个 session 复用同一页面和 Cookie 状态，适合“打开页面后在多个请求里继续点击/滚动”。

1. 首次抓取时设置 `"keep_session": true`，响应返回 `session_id`；
2. 后续请求只传 `session_id`（不要传 `url`），可带 `actions`、`format`、`timeout_ms`；
3. 结束时传 `{"session_id": "sess_xxx", "close_session": true}` 主动关闭。

```bash
# 1. 创建 session
curl -X POST http://127.0.0.1/v1/scrape \
  -H "Authorization: Bearer <config.token>" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com","keep_session":true,"format":"html"}'

# 2. 复用 session
curl -X POST http://127.0.0.1/v1/scrape \
  -H "Authorization: Bearer <config.token>" \
  -H "Content-Type: application/json" \
  -d '{"session_id":"sess_xxx","actions":[{"type":"click","selector":"a.more"}],"format":"html"}'

# 3. 关闭 session
curl -X POST http://127.0.0.1/v1/scrape \
  -H "Authorization: Bearer <config.token>" \
  -H "Content-Type: application/json" \
  -d '{"session_id":"sess_xxx","close_session":true}'
```

说明：

- session 长时间空闲会被自动回收，默认 `300` 秒；
- session 数量达到上限时，服务优先淘汰最久未使用的空闲 session；
- 如果所有 session 都在执行中且无法淘汰，返回 `503 retryable`；
- 同一 session 上的操作串行执行。

### 条件请求

`headers` 支持 `If-None-Match` 和 `If-Modified-Since` 条件请求头（也支持其他受控通用请求头）。目标页面返回 304 时，响应为：

```json
{
  "success": true,
  "status": 304,
  "final_url": "https://...",
  "headers": {
    "etag": "...",
    "last_modified": "...",
    "content_type": ""
  },
  "html": null,
  "markdown": null,
  "not_modified": true,
  "session_id": null,
  "used_mode": "browser"
}
```

### 成功响应

```json
{
  "success": true,
  "status": 200,
  "final_url": "https://example.com/",
  "headers": {
    "etag": "...",
    "last_modified": "...",
    "content_type": "text/html"
  },
  "html": "<html>...</html>",
  "markdown": null,
  "not_modified": false,
  "session_id": null,
  "used_mode": "browser"
}
```

| 字段 | 说明 |
|---|---|
| `success` | 是否成功 |
| `status` | 目标页面最终 HTTP 状态码 |
| `final_url` | 导航或动作执行后的最终 URL |
| `headers` | 目标主文档的精简响应头：`etag`、`last_modified`、`content_type` |
| `html` | `format=html` 时的主 frame HTML；否则为 `null` |
| `markdown` | `format=markdown` 时的 Markdown；否则为 `null` |
| `body` | 可选，`format=raw` 时原样返回的响应体文本（如 JSON API 原文）；其余格式不返回 |
| `not_modified` | 条件请求命中 304 时为 `true` |
| `session_id` | 保留或复用时返回 session ID，否则为 `null` |
| `warnings` | 可选，非致命提示数组；`low_visible_content` 表示页面可见文本过少，可能是空壳；没有提示时不返回 |
| `used_mode` | 实际执行的取页模式：`http` 或 `browser`；`fetch_mode=auto` 时用于判断是否发生浏览器升级 |

`close_session=true` 的响应：

```json
{
  "success": true,
  "closed": true,
  "session_id": "sess_xxx"
}
```

### 错误响应

```json
{
  "success": false,
  "request_id": "req_7f3c...",
  "used_mode": "browser",
  "error": {
    "code": "blocked",
    "message": "target page is blocked, login-required, or captcha",
    "retryable": false,
    "target_status": 403
  },
  "status": 403
}
```

| 字段 | 说明 |
|---|---|
| `request_id` | 请求 ID，与响应头 `X-Request-ID` 一致 |
| `used_mode` | 进入取页阶段后失败时的实际取页模式：`http` 或 `browser`；参数校验、鉴权等阶段不返回 |
| `error.code` | 稳定错误码，见下表 |
| `error.message` | 错误描述 |
| `error.retryable` | 调用方是否可以重试 |
| `error.target_status` | 目标页面返回的状态码，仅目标页错误时出现 |
| `error.retry_after_s` | 目标站点返回 `Retry-After` 时出现 |
| `status` | 目标页面状态码的兼容字段 |
| `session_id` | 会话相关错误时返回 |

错误码：

| code | HTTP | 可重试 | 说明 |
|---|---:|---:|---|
| `unauthorized` | 401 | 否 | Bearer token 缺失或错误 |
| `bad_params` | 400 | 否 | 请求参数校验失败 |
| `blocked` | 403 | 否 | 目标页被风控、验证码或登录墙拦截 |
| `not_found` | 404 | 否 | 目标页 404/410 |
| `rate_limited` | 429 | 是 | 目标站点限流 |
| `session_not_found` | 404 | 否 | session 不存在或已过期 |
| `retryable` | 502/504 | 是 | 网络超时、导航失败、目标 5xx、并发等待超时 |
| `too_large` | 413 | 否 | 页面响应体超过 10MB 上限（HTTP 或浏览器模式） |
| `internal_error` | 500 | 否 | 服务内部错误 |

### 行为说明

- **超时**：`timeout_ms` 是整个请求的总预算，导航、动作、`wait_ms` 和读取 HTML 共享剩余时间。
- **渲染等待**：`wait_ms` 在导航和 `actions` 完成后、读取页面内容前额外等待，适合 JS 后渲染页面。
- **取页模式**：`fetch_mode=auto`（默认）时，未使用 `actions`/`wait_ms`/session 的请求先用 HTTP GET 拉取原始 HTML；若 HTTP 成功返回非空壳页面则直接返回，若页面为空壳（可见文本少于 100 个非空白字符）、被风控拦截或网络层失败且仍有剩余超时，则自动升级为浏览器渲染。`404`/`410`、`429`、目标 `5xx`、响应过大、超时和非法重定向不会升级。显式 `fetch_mode=browser` 始终使用 Chromium；显式 `fetch_mode=http` 只走 HTTP，适合 SSR 页面和静态页面，会校验初始地址和重定向目标，响应体上限 10MB，不支持页面动作和 session。浏览器模式返回的 HTML 同样限制 10MB。默认选 `auto`：静态/SSR 页面省浏览器，动态页面又能自动兜底；已知是社媒或页面动作场景可显式传 `browser`。
- **headers**：允许受控的通用请求头，最多 50 个；禁止 `Cookie`、`Set-Cookie`、`Host`、`Content-Length`、`Transfer-Encoding`、`Connection`、`Proxy-*`、`Forwarded`、`X-Forwarded-*` 等。浏览器模式只把自定义头注入主文档请求，HTTP 模式跨域重定向时剥离 `Authorization` 等敏感头。Cookie 仍通过 `cookie` 字段传递。
- **Cookie**：浏览器模式按可注册父域注入（例如 `www.xiaohongshu.com` 注入到 `.xiaohongshu.com`，IP 和 `localhost` 按 URL 注入）；HTTP 模式直接作为 `Cookie` 请求头发送。
- **空内容提示**：浏览器模式渲染后可见文本或 HTTP 模式静态 HTML 可见文本少于 100 个非空白字符时，响应会带 `warnings: ["low_visible_content"]`，仍返回成功，由调用方决定是否重试或忽略；HTTP 模式下 `application/json` 和 `text/plain` 响应不触发空壳判断与浏览器升级。
- **风控识别**：检查 401/403、登录/验证码 host，以及页面正文中的通用验证码/安全验证/访问频繁等文案；会忽略 `<script>` 和 `<style>`，避免正常页面误报。
- **地址限制**：拒绝 `localhost`、私网、回环、链路本地和 metadata 等目标地址。
- **页面范围**：只读取主 frame，不合并 iframe；新 Tab/弹窗不自动切换；`beforeunload` / alert 自动接受。

---
