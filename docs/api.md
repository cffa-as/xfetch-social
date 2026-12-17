# API 文档

![API](https://img.shields.io/badge/API-HTTP%20JSON-0A66C2)
![Auth](https://img.shields.io/badge/Auth-Bearer-111?logo=jsonwebtokens&logoColor=white)
![Prometheus](https://img.shields.io/badge/Metrics-Prometheus-E6522C?logo=prometheus&logoColor=white)

`xfetch-social` 对外提供 HTTP JSON API，用于打开目标页面、执行页面动作并返回 HTML 或 Markdown。

默认地址：`http://<host>/`

## 认证

除 `GET /healthz` 外，所有接口都需要 Bearer token：

```http
Authorization: Bearer <config.token>
```

token 来自服务配置文件 `deploy/config/xfetch-social.yaml` 中的 `token`。缺失或错误返回 `401 unauthorized`。

## 接口总览

| 方法 | 路径 | 鉴权 | 用途 |
|---|---|---|---|
| `GET` | `/healthz` | 否 | 存活检查 |
| `POST` | `/v2/scrape` | 是 | 抓取页面、执行动作、操作 session |
| `GET` | `/metrics` | 是 | Prometheus 指标 |
| `GET` | `/status` | 是 | 当前处理中的任务和并发状态 |

---

## `POST /v2/scrape`

抓取页面，或在已有 session 上继续执行动作。

### 请求头

```http
Authorization: Bearer <config.token>
Content-Type: application/json
```

请求体最大 1MB，不接受未定义的字段。

### 请求字段

| 字段 | 类型 | 必填 | 默认值 | 说明 |
|---|---|---:|---|---|
| `url` | string | 条件 | - | 目标页面，必须是 `http` / `https`，与 `session_id` 互斥 |
| `format` | string | 否 | `markdown` | 输出格式：`html` 或 `markdown` |
| `cookie` | string | 否 | - | Cookie 请求头字符串，按父域注入当前浏览器 context |
| `headers` | object | 否 | `{}` | 仅允许 `If-None-Match`、`If-Modified-Since` |
| `actions` | array | 否 | `[]` | 页面动作列表，见下方说明 |
| `keep_session` | bool | 否 | `false` | 保留浏览器上下文，响应返回 `session_id` |
| `session_id` | string | 条件 | - | 复用已有 session，与 `url` 互斥 |
| `close_session` | bool | 否 | `false` | 关闭 session，必须带 `session_id`，不能与 `actions`、`keep_session` 同时使用 |
| `timeout_ms` | int | 否 | `60000` | 整个请求的总超时预算，范围 `1000`–`300000` |

`url` 和 `session_id` 至少提供一个。

### 抓取示例

```bash
curl -X POST http://127.0.0.1/v2/scrape \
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
  "actions": [
    {"type": "click", "selector": "#user"},
    {"type": "wait", "wait_for": "selector", "selector": ".user-list-item"}
  ],
  "timeout_ms": 90000
}
```

### 页面动作

`actions` 按顺序执行，每个动作完成后固定等待 200ms。

| `type` | 字段 | 说明 |
|---|---|---|
| `click` | `selector` | 点击元素；点击后尝试等待 `domcontentloaded`，最多 10 秒 |
| `scroll` | `selector` 或 `delta` | 有 `selector` 时滚动到元素可见；否则按 `delta` 滚动，默认 `800` |
| `fill_page` | `selector`、`value` | 清空输入框并填写 `value` |
| `enter` | 可选 `key` | 发送按键，默认 `Enter` |
| `wait` | `wait_for` | `wait_for=selector` 需要 `selector`，等待元素可见；`wait_for=response` 需要 `value`，等待响应 URL 包含该子串 |

动作示例：

```json
[
  {"type": "fill_page", "selector": "input.search-input", "value": "AI客服"},
  {"type": "enter", "key": "Enter"},
  {"type": "wait", "wait_for": "response", "value": "/api/search"},
  {"type": "wait", "wait_for": "selector", "selector": ".result-item"},
  {"type": "scroll", "delta": 800}
]
```

### 会话复用

同一个 session 复用同一页面和 Cookie 状态，适合“打开页面后在多个请求里继续点击/滚动”。

1. 首次抓取时设置 `"keep_session": true`，响应返回 `session_id`；
2. 后续请求只传 `session_id`（不要传 `url`），可带 `actions`、`format`、`timeout_ms`；
3. 结束时传 `{"session_id": "sess_xxx", "close_session": true}` 主动关闭。

```bash
# 1. 创建 session
curl -X POST http://127.0.0.1/v2/scrape \
  -H "Authorization: Bearer <config.token>" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://example.com","keep_session":true,"format":"html"}'

# 2. 复用 session
curl -X POST http://127.0.0.1/v2/scrape \
  -H "Authorization: Bearer <config.token>" \
  -H "Content-Type: application/json" \
  -d '{"session_id":"sess_xxx","actions":[{"type":"click","selector":"a.more"}],"format":"html"}'

# 3. 关闭 session
curl -X POST http://127.0.0.1/v2/scrape \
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

`headers` 只支持 `If-None-Match` 和 `If-Modified-Since`。目标页面返回 304 时，响应为：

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
  "session_id": null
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
  "session_id": null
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
| `not_modified` | 条件请求命中 304 时为 `true` |
| `session_id` | 保留或复用时返回 session ID，否则为 `null` |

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
| `internal_error` | 500 | 否 | 服务内部错误 |

### 行为说明

- **超时**：`timeout_ms` 是整个请求的总预算，导航、动作和读取 HTML 共享剩余时间。
- **Cookie**：域名按可注册父域注入（例如 `www.xiaohongshu.com` 注入到 `.xiaohongshu.com`）；IP 和 `localhost` 按 URL 注入。
- **风控识别**：检查 401/403、登录/验证码 host，以及页面正文中的通用验证码/安全验证/访问频繁等文案；会忽略 `<script>` 和 `<style>`，避免正常页面误报。
- **地址限制**：拒绝 `localhost`、私网、回环、链路本地和 metadata 等目标地址。
- **页面范围**：只读取主 frame，不合并 iframe；新 Tab/弹窗不自动切换；`beforeunload` / alert 自动接受。

---

## `GET /healthz`

无鉴权，用于存活检查：

```json
{
  "ok": true,
  "sessions": 0,
  "max_sessions": 2
}
```

---

## `GET /status`

需要 Bearer token，返回当前正在处理的任务和并发/session 状态。

```json
{
  "ok": true,
  "inflight_count": 1,
  "inflight": [
    {
      "request_id": "req_xxx",
      "kind": "scrape_new",
      "target_host": "www.xiaohongshu.com",
      "started_at": "2026-12-17T03:30:00Z",
      "elapsed_ms": 1234
    }
  ],
  "sessions": 0,
  "max_sessions": 2,
  "concurrency_in_use": 1,
  "max_concurrency": 2,
  "now": "2026-12-17T03:30:01Z"
}
```

| 字段 | 说明 |
|---|---|
| `inflight_count` | 当前处理中的 `/v2/scrape` 请求数 |
| `inflight[].request_id` | 请求 ID，对应响应头 `X-Request-ID` |
| `inflight[].kind` | `scrape_new` / `session_continue` / `session_close` |
| `inflight[].target_host` | 目标 host，不返回完整 URL |
| `inflight[].session_id` | 续用/关闭 session 时出现 |
| `inflight[].started_at` / `elapsed_ms` | 开始时间和已耗时 |
| `sessions` / `max_sessions` | 当前 session 数和上限 |
| `concurrency_in_use` / `max_concurrency` | 当前并发占用和上限 |

任务结束后会自动从 `inflight` 列表移除。

---

## `GET /metrics`

需要 Bearer token，返回 Prometheus 文本格式指标：

```bash
curl -H "Authorization: Bearer <config.token>" http://127.0.0.1/metrics
```

| 指标 | 类型 | 说明 |
|---|---|---|
| `xfetch_inflight_requests` | gauge | 当前处理中的 `/v2/scrape` 请求数 |
| `xfetch_sessions` / `xfetch_max_sessions` | gauge | 当前 session 数和上限 |
| `xfetch_concurrency_in_use` / `xfetch_max_concurrency` | gauge | 当前并发占用和上限 |
| `xfetch_scrape_success_total` | counter | 抓取成功数 |
| `xfetch_scrape_errors_total{code=...}` | counter | 按错误码统计的抓取失败数 |
| `xfetch_http_requests_total{method,path,status}` | counter | HTTP 请求数 |
| `xfetch_http_request_duration_seconds` | histogram | HTTP 请求耗时 |

Prometheus 抓取配置示例：

```yaml
scrape_configs:
  - job_name: xfetch-social
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials: "<config.token>"
    static_configs:
      - targets: ["xfetch-social:8080"]
```

> 日志和指标不记录 token、Cookie、代理密码和 HTML 正文。当前任务明细请使用 `GET /status`，不要放进 Prometheus label。
