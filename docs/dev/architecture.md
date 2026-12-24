# xfetch-social 架构设计

![Status](https://img.shields.io/badge/status-implemented-brightgreen)
[![Go](https://img.shields.io/badge/Go-1.18%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Chromium](https://img.shields.io/badge/Browser-Chromium-4285F4?logo=googlechrome&logoColor=white)](https://www.chromium.org/)
[![Docker](https://img.shields.io/badge/Deploy-Docker%20Compose-2496ED?logo=docker&logoColor=white)](https://docs.docker.com/compose/)

> **状态**：Go 版已实现；旧 Python 版已下线并从仓库移除，历史版本仍可通过 git 查看。
>
> 本文先说明数据流和边界，再说明接口、运行模型、配置与部署。

## 1. 一页看懂

一句话：**调用方通过 HTTP 提交 URL / Cookie / 动作，服务在隔离的 Chromium context 中打开页面，返回 HTML 或 Markdown。**

```mermaid
flowchart LR
    Client[调用方] -->|POST /v1/scrape| HTTP[httpapi]
    HTTP --> Fetch[fetch]
    Fetch --> Session[session]
    Fetch --> Browser[browser]
    Fetch --> Action[action]
    Fetch --> Blocked[blocked]
    Fetch --> HTMLMD[htmlmd]
    Session --> Browser
    Browser --> Chromium[(Chromium / CDP)]
    Chromium --> Target[目标站点]
    Prom[Prometheus] -->|GET /metrics| HTTP
    Ops[运维] -->|GET /status| HTTP
```

| 模块 | 职责 |
|---|---|
| `httpapi` | HTTP 路由、Bearer 鉴权、JSON 校验、metrics、当前任务状态 |
| `fetch` | 抓取用例编排：导航、动作、输出格式、错误映射 |
| `browser` | Chromium 生命周期、incognito context/page、CDP 设置与响应追踪 |
| `session` | session 池、LRU 淘汰、空闲回收、并发名额、Cookie 注入 |
| `action` | 白名单动作校验和执行 |
| `blocked` | 通用登录墙/验证码/风控页识别 |
| `htmlmd` | HTML → Markdown |

核心约束：

- 服务保持**站点无关**，站点差异留在调用方配置；
- 每次新抓取使用独立 incognito context，请求结束或异常时释放；
- 全局并发和 session 数量都有上限，超时按整个请求的总预算计算；
- 日志、指标和状态接口不输出 token、Cookie、代理密码和 HTML 正文。

## 2. 背景与目标

`xfetch-social` 是 xfetch 的社媒浏览器变体，主要用于小红书、B 站、微博等社媒站点的 HTML 抓取。原 Python 版使用 FastAPI + Playwright，已下线；Go 版目标是把服务做成简单、可控的浏览器抓取单元。

目标：

- 单二进制部署，进程模型简单；
- 保留 `/v1/scrape` 接口契约和客户端调用方式；
- 保留完整 Chromium + Xvfb + 反自动化启动参数；
- 支持 Cookie 注入、页面动作、会话复用、风控页识别和代理；
- 低并发、内存可控、可观测、可回滚。

非目标：

- 不做账号注册、登录、验证码绕过；
- 不承诺突破平台风控；
- 不在服务中写站点专用分支、选择器或字段解析；
- 不支持微信公众号账号搜索和认证主体获取（需要微信客户端会话，不属于普通网页抓取）；
- 不把 xfetch 主仓和本服务合并发布。

## 3. 技术选型

使用 `github.com/go-rod/rod` 直接通过 Chrome DevTools Protocol 控制 Chromium。

| 方案 | 结论 | 原因 |
|---|---|---|
| `go-rod/rod` | **已选** | 封装导航、Cookie、点击、输入、等待和 CDP 事件；单二进制，不依赖 Node/Playwright driver |
| `chromedp` | 未选 | 同样直接 CDP，但动作、会话和等待的样板代码更多 |
| `playwright-go` | 未选 | 仍需 Playwright driver 和浏览器安装流程 |
| 原 Python 版 | 已下线 | 源码已从仓库移除；线上旧镜像可在观察期内用旧 tag 回滚 |

## 4. 代码结构

### 4.1 仓库布局

```text
xfetch-social/
  cmd/
    xfetch-social/
      main.go                # 解析 -config、加载 YAML、组装依赖、启动 HTTP server
  internal/
    config/                  # YAML 配置读取、默认值、校验
    fetch/                   # 抓取用例编排
    browser/                 # Chromium 启动、incognito context、响应追踪
    session/                 # session 池、并发限制、Cookie 注入
    action/                  # Action 校验与执行
    blocked/                 # 风控页识别
    htmlmd/                  # HTML -> Markdown
    httpapi/                 # 路由、鉴权、HTTP DTO、metrics、status
  deploy/                    # Docker、文档、监控配置
  docs/
    openapi.yaml             # OpenAPI 3.1 契约（docs 服务数据源）
    api.md                   # Markdown 版 API 使用说明
    dev/
      architecture.md        # 面向开发者架构文档
      development.md         # 面向开发者开发与测试文档
  e2e/                       # Go 版 E2E 烟测命令
  Makefile
  go.mod / go.sum
```

依赖方向：

```text
httpapi -> fetch -> browser / session / action / blocked / htmlmd
```

约束：

- `cmd/xfetch-social/main.go` 只做启动 wiring，不写业务逻辑；
- `httpapi` 不直接操作浏览器，只调用 `fetch`；
- `fetch` 不关心 HTTP 细节；
- `browser` 封装 Chromium/CDP，后续替换实现不影响 HTTP 层；
- `blocked` 和 `htmlmd` 保持纯函数，方便单测；
- 只有确有多个实现时才抽接口，避免为了“架构感”堆 interface。

### 4.2 站点无关原则

`xfetch-social` 是**通用浏览器抓取服务**，不是社媒站点适配器集合。

| 归属 | 内容 |
|---|---|
| `xfetch-social` 服务 | 浏览器启动、Cookie 注入、页面导航、动作执行、超时、session、通用错误映射、HTML/Markdown 输出 |
| 调用方配置 | 站点 URL、查询词、Cookie、页面动作 `actions`、字段解析、站点专属验收 |

具体约束：

- 不写 `if site == "xiaohongshu"`、站点专用选择器或站点专用字段解析；
- 站点差异通过请求参数表达：`url`、`cookie`、`headers`、`actions`、`timeout_ms`；
- 新增站点优先验证能否用现有参数组合完成；缺少通用能力时再扩展 `/v1/scrape`；
- `blocked` 只保留通用 HTTP 状态和通用验证文案，站点专属判断由调用方负责；
- 站点配方变更不需要改服务代码或重新发版。

> 可维护性的核心：**服务保持小而稳定，站点变化留在配置层。**

### 4.3 部署目录

```text
deploy/
  compose.yml               # xfetch-social、docs、prometheus、grafana、gateway
  gateway/nginx.conf       # nginx 统一入口（/、/docs/、/monitor/）
  xfetch/
    Dockerfile              # xfetch-social 镜像
    entrypoint.sh
  docs/
    Dockerfile              # OpenAPI + Scalar 静态 API 文档 + nginx
    index.html
  monitoring/
    prometheus.yml.example  # Prometheus 抓取配置模板
    grafana.ini.example     # Grafana 管理员配置模板
    grafana/
      provisioning/         # 数据源和 dashboard provider
      dashboards/           # xfetch-social 监控面板 JSON
  config/
    xfetch-social.yaml.example
  scripts/
    healthcheck.sh
```

部署目录只负责“怎么跑起来”，不包含浏览器操作逻辑；真实配置、token、Cookie、代理密码不提交到仓库。

## 5. 运行模型

### 5.1 浏览器生命周期

- 进程启动：读取 YAML，校验 `token`，启动一个 Chromium 实例。
- Docker 中由 `entrypoint.sh` 通过 `xvfb-run` 启动，Chromium 使用完整有头模式。
- 一次性请求：创建独立 incognito context/page，请求结束关闭，避免 Cookie 互相污染。
- `keep_session=true`：保留 context/page，返回 `session_id` 供后续请求复用。
- 异常路径同样关闭 context/page，不能泄漏浏览器资源。
- 页面关闭不等待 `TargetDestroyed` 事件，而是带超时调用 `Target.disposeBrowserContext`，失败时回退 `Target.closeTarget`；并发槽在页面清理之前释放。
- 进程退出：先停止接收新请求，等待在途请求短暂 drain，再关闭 session 和 Chromium。

浏览器启动参数：

```text
--no-sandbox
--disable-dev-shm-usage
--disable-gpu
--disable-blink-features=AutomationControlled
```

浏览器可执行文件通过 `chromium_path` 指定；未配置时自动查找常见 Chromium 命令。

### 5.2 代理

- 配置 `proxy.server` 后，Chromium 启动时传入 `--proxy-server`；
- 配置 `proxy.bypass` 时传入 `--proxy-bypass-list`；
- 配置 `proxy.username` / `proxy.password` 时，通过 CDP Fetch 鉴权事件响应代理 407；
- `/v1/scrape` 的条件请求 HTTP 回退和 `fetch_mode=http`/`auto` 的 HTTP 取页也复用同一代理配置；
- 代理密码不进入日志和状态接口。

### 5.3 并发与会话

- `max_concurrency`：全局 semaphore，限制同时执行的页面抓取数；续用 `session_id` 和关闭 session 也占用名额。
- 请求结束或异常时先释放并发名额，再清理 page/context，避免页面关闭卡住导致并发槽永久占用。
- `max_sessions`：最多保留的 session 数。
- `session_idle_seconds`：空闲回收时间，后台定时清理。
- session 保存 context/page、`last_used`、操作锁和活跃计数，不引入正式状态机。
- 达到 `max_sessions` 时优先淘汰最久未使用的空闲 session；如果所有 session 都在执行中，返回 `503 retryable`，不关闭 active session。
- 同一 session 的续操作串行执行；`close_session` 等待当前操作结束。

### 5.4 健康检查与异常

- 启动时 Chromium 启动失败：直接退出，由 Docker `restart: unless-stopped` 拉起。
- 运行期 Chromium 崩溃：当前在途请求失败；进程内 watchdog 每 15 秒通过 CDP `Browser.getVersion` 检查 Chromium，连续 2 次失败后记录错误并退出，由 Docker 拉起。
- `/healthz` 无鉴权，用于 Docker HEALTHCHECK；会做一次最多 2 秒的 Chromium CDP ping，浏览器不可用时返回 `503`：

```json
{
  "ok": true,
  "browser_ok": true,
  "sessions": 0,
  "max_sessions": 2
}
```

## 6. HTTP API

### 6.1 接口总览

| 方法 | 路径 | 鉴权 | 范围 | 用途 |
|---|---|---|---|---|
| `POST` | `/v1/scrape` | 是 | 使用者 API | 抓取页面、执行动作、session 操作 |
| `GET` | `/healthz` | 否 | 内部/运维 | 存活检查 |
| `GET` | `/metrics` | 是 | 内部/监控 | Prometheus 指标，供 Prometheus 抓取 |
| `GET` | `/status` | 是 | 内部/运维 | 当前任务和并发/session 状态 |

使用者 API 文档只包含 `POST /v1/scrape`；监控通过独立 Grafana 前端页面查看，`/metrics`、`/status`、`/healthz` 属于内部/运维接口，不在 Scalar 文档中展示。

除 `/healthz` 外，请求头都带：

```http
Authorization: Bearer <config.token>
```

### 6.2 `POST /v1/scrape`

请求示例：

```json
{
  "url": "https://www.xiaohongshu.com/search_result?keyword=AI%E5%AE%A2%E6%9C%8D",
  "format": "html",
  "cookie": "a1=...; web_session=...",
  "headers": {
    "If-None-Match": "..."
  },
  "actions": [
    {"type": "click", "selector": "#user"},
    {"type": "wait_for_selector", "selector": ".user-list-item", "state": "visible"}
  ],
  "keep_session": false,
  "session_id": null,
  "close_session": false,
  "timeout_ms": 60000,
  "wait_ms": 0,
  "fetch_mode": "auto"
}
```

约束：

- `url` 与 `session_id` 互斥；
- `close_session` 必须带 `session_id`，不能和 `actions`、`keep_session` 同时使用；
- `url` 只允许 `http` / `https`，并拒绝 loopback/private/link-local/metadata 地址；
- `headers` 允许受控通用请求头，禁止 `Cookie`、`Host`、传输层头、代理转发头；浏览器模式只注入主文档请求，HTTP 模式跨域重定向剥离敏感头；
- `actions` 只允许白名单动作：`click`、`fill`、`press`、`scroll`、`wait_for_selector`、`wait_for_response`；
- `timeout_ms` 是**整个请求的总超时预算**，导航、Action、`wait_ms`、读取 HTML 共享剩余时间；浏览器模式返回的 HTML 超过 10MB 时返回 `413 too_large`；
- `wait_ms` 在导航和 Action 完成后、读取 HTML 前额外等待，范围 `0`–`30000`；
- `fetch_mode=auto`（默认）时先 HTTP GET，遇到空壳页面（可见文本少于 100 个非空白字符）、风控拦截或网络层失败且超时预算尚余时升级浏览器；`fetch_mode=http` 时不启动 Chromium，直接 HTTP GET 获取原始 HTML；与 `actions`、`wait_ms`、`keep_session`、`session_id`、`close_session` 互斥，响应体上限 10MB，重定向目标同样做私网地址校验。

成功响应：

```json
{
  "success": true,
  "status": 200,
  "final_url": "https://...",
  "headers": {
    "etag": "...",
    "last_modified": "...",
    "content_type": "text/html"
  },
  "html": "...",
  "markdown": null,
  "not_modified": false,
  "session_id": null,
  "warnings": [],
  "used_mode": "browser"
}
```

字段语义：

- `format=html`：返回 `html`，`markdown=null`；
- `format=markdown`：返回 `markdown`，`html=null`；
- `not_modified=true`：`html=null`，`markdown=null`；
- `warnings` 仅在存在提示时出现；渲染后可见文本少于 100 个非空白字符时返回 `low_visible_content`，不影响 `success`；
- `close_session=true`：

```json
{
  "success": true,
  "closed": true,
  "session_id": "sess_xxx"
}
```

错误响应：

```json
{
  "success": false,
  "request_id": "req_xxx",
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

> `error.target_status` 与顶层 `status` 同时返回：前者用于新调用方，后者保持与 Python 版响应兼容。`retry_after_s` 仅在目标站点返回 `Retry-After` 时出现。

错误码：

| code | HTTP | 说明 |
|---|---:|---|
| `unauthorized` | 401 | Bearer token 缺失或错误 |
| `bad_params` | 400 | 请求参数校验失败 |
| `blocked` | 403 | 目标页被风控、验证码或登录墙拦截 |
| `not_found` | 404 | 目标页 404/410 |
| `rate_limited` | 429 | 目标站点限流，可能带 `retry_after_s` |
| `session_not_found` | 404 | session 已过期或不存在 |
| `retryable` | 502/504 | 网络超时、目标 5xx、导航失败、session 忙碌或并发等待超时 |
| `too_large` | 413 | HTTP 或浏览器模式响应体超过 10MB |
| `internal_error` | 500 | 服务内部错误 |

风控页识别忽略 `<script>`/`<style>` 内容，避免正常页面中的隐藏弹窗或前端 bundle 误判。

### 6.3 `GET /metrics`

需要 Bearer token，返回 Prometheus 文本格式：

| 指标 | 类型 | 说明 |
|---|---|---|
| `xfetch_inflight_requests` | gauge | 当前处理中的 `/v1/scrape` 请求数 |
| `xfetch_sessions` / `xfetch_max_sessions` | gauge | 当前 session 数和上限 |
| `xfetch_concurrency_in_use` / `xfetch_max_concurrency` | gauge | 当前并发占用和上限 |
| `xfetch_scrape_success_total` | counter | 抓取成功数 |
| `xfetch_scrape_errors_total{code=...}` | counter | 按错误码统计的抓取失败数 |
| `xfetch_http_requests_total{method,path,status}` | counter | HTTP 请求数 |
| `xfetch_http_request_duration_seconds` | histogram | HTTP 请求耗时 |

### 6.4 `GET /status`

需要 Bearer token，返回当前正在处理的请求和会话/并发状态。只暴露 `request_id`、类型、目标 host、session_id 和耗时，不返回完整 URL、Cookie 或页面内容；任务结束后自动移除。

```json
{
  "ok": true,
  "inflight_count": 1,
  "inflight": [
    {
      "request_id": "req_xxx",
      "kind": "scrape_new",
      "target_host": "example.com",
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

`kind`：`scrape_new` / `session_continue` / `session_close`。

## 7. 请求执行流程

```mermaid
sequenceDiagram
    participant C as Client
    participant S as HTTP Server
    participant T as Session Manager
    participant B as Browser Manager
    participant P as Page/Action Runner
    C->>S: POST /v1/scrape
    S->>S: Bearer 鉴权 + JSON 校验 + 总超时 context
    alt 带 session_id
        S->>T: 取 session（占用并发名额）
    else 新请求
        S->>T: 获取并发名额
        S->>B: 创建 incognito context/page
    end
    S->>P: 设置 UA/时区/视口/Cookie
    P->>P: 导航 + 等待 load（受剩余超时约束）
    P->>P: 执行 actions（受剩余超时约束）
    P->>P: 获取 HTML + 风控检测 + Markdown 转换
    alt keep_session
        S->>T: 保存 session
    else 一次性请求
        S->>B: 关闭 context/page
    end
    S-->>C: JSON 响应
```

### 7.1 页面参数

- 视口：`1365x900`
- 语言：`zh-CN`
- 时区：`Asia/Shanghai`
- 默认 UA 来自 YAML `user_agent`；不在服务内按站点切换 UA。
- 页面参数通过 per-context / per-page 的 CDP emulate 设置，不影响其他 session。

### 7.2 Cookie 注入

- 使用 `golang.org/x/net/publicsuffix` 推导可注册域，不硬编码二级后缀表；
- 目标 host 为 IP 或 `localhost` 时，不设置 `domain`，按 URL 注入；
- 目标为域名时按目标 scheme 设置 `secure`、`path=/`，按父域注入以适配跨子域登录态；
- Cookie 只存在于目标请求的浏览器 context，不落盘、不打印日志。

### 7.3 导航与响应追踪

- 导航等待页面响应，受剩余总超时约束；随后尝试等待 `load`，最多 `min(剩余时间, 10s)`，失败不直接报错；
- 监听 CDP document 响应，只取**主 frame**，避免 iframe 覆盖 `status` / `final_url` / `headers`；
- Action 触发跳转后，用最新主 frame 响应更新状态；
- 304 返回 `not_modified=true`，不返回 HTML/Markdown；
- 读取主 frame 的 `documentElement.outerHTML`，失败短暂重试 8 次，最后回退到页面 HTML。

### 7.4 页面内容与格式

- `format=html`：返回主 frame 当前 DOM 的序列化 HTML；
- `format=markdown`：使用 `github.com/JohannesKaufmann/html-to-markdown`（v1.6.0，CommonMark 规则）转换，封装在 `internal/htmlmd`；
- JSON API 场景下 HTML 可能是 Chromium 的 `<pre>` 包装，调用方按 HTML 解析；当前不提供 raw 格式。

### 7.5 页面边界

- 只提取主 frame，不合并 iframe 内容；
- 新 Tab/弹窗不自动切换，避免读到错误页面；
- `beforeunload` / alert 弹窗自动接受；
- 下载未做专门处理；
- 超时或取消时关闭本请求创建的 page/context；
- 页面响应 URL 追踪只保留最近 1024 条，避免长页面/长会话无限增长；
- 浏览器模式返回的 HTML 上限 10MB。

### 7.6 Action 语义

| Action | Go/rod 实现 |
|---|---|
| `click` | 定位元素并点击；点击后尝试等待 `domcontentloaded`，最多 `min(剩余时间, 10s)`，忽略等待错误 |
| `fill` | 等待输入框可见，全选后填写 value |
| `press` | 可选 selector 先等待元素可见并聚焦，再发送 `key`；随后尝试等待 `domcontentloaded`，最多 `min(剩余时间, 10s)` |
| `scroll` | 有 selector 时滚动到元素可见；否则 `mouse.wheel(0, delta_y)`，`delta_y` 默认 `800` |
| `wait_for_selector` | 等待 selector 的 `visible`/`attached`/`hidden`/`detached` 状态，默认 `visible` |
| `wait_for_response` | 从页面创建开始记录 CDP 响应 URL；按本次 actions 开始时的索引匹配包含 `url_contains` 的响应，避免快速响应漏匹配 |

每个 Action 执行完成后固定等待 200ms。

### 7.7 风控页识别

保留通用判断维度，不写站点专用规则：

- HTTP 状态码 401/403；
- 最终 URL 命中登录/验证码 host；
- HTML 去除 `<script>`/`<style>` 后命中验证码、安全验证、访问频繁、浏览器环境异常、请切换可靠网络等通用标记；
- 命中返回 `403 blocked`，`retryable=false`。

所有通用规则集中在 `internal/blocked`。未命中的站点由调用方根据 `status` / `html` 自行判断。

## 8. 配置

服务通过启动参数 `-config <path>` 读取 YAML，不使用环境变量。示例见 `deploy/config/xfetch-social.yaml.example`。

```yaml
token: change-me
bind: ":8080"
max_sessions: 2
max_concurrency: 2
session_idle_seconds: 300
chromium_path: /usr/bin/chromium
user_agent: "Mozilla/5.0 ... Chrome/131.0.0.0 Safari/537.36"
timezone: "Asia/Shanghai"
proxy:
  server: ""
  username: ""
  password: ""
  bypass: ""
```

| 字段 | 默认值 | 说明 |
|---|---|---|
| `token` | 无 | Bearer token，必填 |
| `bind` | `:80` | HTTP 监听地址；Docker 内示例为 `:8080` |
| `max_sessions` | `2` | 最大会话数 |
| `max_concurrency` | `2` | 最大并发抓取数 |
| `session_idle_seconds` | `300` | 会话空闲回收时间 |
| `chromium_path` | 自动查找 | 完整 Chromium 可执行文件路径 |
| `user_agent` | 桌面 Chrome UA | 默认 User-Agent |
| `timezone` | `Asia/Shanghai` | 浏览器时区 |
| `proxy.server` | 空 | 可选，出站代理地址（`http` / `https` / `socks4` / `socks5`） |
| `proxy.username` / `proxy.password` | 空 | 可选，代理认证凭据 |
| `proxy.bypass` | 空 | 可选，Chromium 代理绕过列表 |

配置加载规则：

- 启动时一次性读取并校验，失败直接退出；
- 配置结构体只存在于 `internal/config`，其他包接收结构化配置；
- 配置文件挂载进容器，不通过环境变量传 token 或其他配置；
- 真实配置文件不提交到仓库。

## 9. 部署

`deploy/compose.yml` 按三个功能模块部署，统一由 `gateway` 暴露 80 端口：

| 容器服务 | 端口 | 说明 |
|---|---|---|
| `gateway` | `80:80` | nginx 反向代理：`/` → `xfetch-social:8080`，`/docs/` → `docs:80`，`/monitor/` → `grafana:3000` |
| `xfetch-social` | 仅内部 `8080` | Go 二进制 + 完整 Chromium + Xvfb + 字体；`shm_size=512m`，`mem_limit=1g` |
| `docs` | 仅内部 `80` | Scalar API Reference 渲染 `docs/openapi.yaml`，nginx 提供静态 API 文档 |
| `prometheus` | 仅内部 `prometheus:9090` | 抓取 `xfetch-social:8080/metrics`，配置 Bearer token |
| `grafana` | 仅内部 `3000` | 预置 Prometheus 数据源和 `xfetch-social 监控` 面板，管理员配置来自 `grafana.ini` |

启动入口：

```text
tini -> xvfb-run -> /app/xfetch-social -config /app/config.yaml
```

`xfetch-social` 挂载：

```text
deploy/config/xfetch-social.yaml -> /app/config.yaml:ro
```

监控配置：

```text
deploy/monitoring/prometheus.yml -> /etc/prometheus/prometheus.yml:ro
deploy/monitoring/grafana.ini -> /etc/grafana/grafana.ini:ro
deploy/monitoring/grafana/provisioning -> /etc/grafana/provisioning:ro
deploy/monitoring/grafana/dashboards -> /etc/grafana/dashboards:ro
```

Prometheus 的 `authorization.credentials` 需要和 `xfetch-social.yaml` 的 `token` 保持一致；Grafana 的 `root_url` 需要设置为 `http://<host>/monitor/` 并开启 `serve_from_sub_path`；Prometheus 数据保存在 `prometheus-data` volume，Grafana 数据保存在 `grafana-data` volume。

## 10. 日志与监控

### 日志

- 结构化 JSON 日志输出到 stdout，由 Docker 收集；
- 记录 `request_id`、HTTP 状态、耗时、错误码、并发/session 计数；
- 禁止输出 token、Cookie、代理密码和 HTML 正文。

### 指标与状态

- `GET /metrics`：Prometheus 指标，适合看聚合趋势和告警；
- `GET /status`：当前处理中的任务明细和并发/session 状态，适合排查“现在在抓什么”；
- 两个接口都需要 Bearer token；明细列表不放进 Prometheus label，避免高基数；
- Grafana 面板预置在 `deploy/monitoring/grafana/dashboards/xfetch-social.json`，展示处理中请求、并发/session、请求速率、成功/错误、P95 耗时和错误码分布。

## 11. 安全与边界

- `/v1/scrape`、`/metrics`、`/status` 校验 Bearer token；请求体限制 1MB；
- 不打印 token、Cookie、代理密码、HTML 正文；
- 默认拒绝 loopback/private/link-local/metadata 目标地址；
- Action 只支持白名单，不执行任意 JS；
- Cookie 仅存在当前浏览器 context，不落盘。

## 12. 测试

### 单元测试

```bash
make lint
make test
```

覆盖：

- Cookie header 解析、publicsuffix 域名推导、IP/localhost 处理；
- 请求参数校验；
- 风控标记识别，包含正常页面隐藏登录弹窗不误报；
- LRU session 淘汰、并发名额和空闲回收；
- Header 白名单、SSRF 地址校验；
- HTTP 鉴权、错误响应、metrics 和 status。

### 浏览器集成验证

在带 Chromium/Xvfb 的 Docker 环境中验证：

- `/healthz`、`/v1/scrape` 抓取公开页面 HTML / Markdown；
- `click`、`fill`、`press`、`wait_for_selector`、`wait_for_response`；
- `keep_session` 续操作和 `close_session`；
- 并发请求不超 `max_concurrency`；
- session 满且无空闲 session 时返回 503 `retryable`，不淘汰 active session；
- 超时预算覆盖导航 + actions + HTML 读取；
- 风控页返回 `403 blocked`。

### E2E 烟测

独立目录 `e2e/`，Go 命令程序，不进入默认 `go test ./...`：

```bash
go run ./e2e \
  --base-url http://127.0.0.1 \
  --config deploy/config/xfetch-social.yaml \
  --weibo-cookie-file /path/to/weibo_cookie.txt \
  --xiaohongshu-cookie-file /path/to/xiaohongshu_cookie.txt \
  --maimai-cookie-file /path/to/maimai_cookie.txt
```

- 通过已启动服务的 `/v1/scrape` 验证 B 站用户/综合搜索、微博用户/内容搜索、小红书搜索、脉脉 feed 搜索；
- 验证通用企业官网：example.com 的 HTTP/auto 模式、anthropic.com/pricing 的重定向与 auto 模式、apple.com.cn 的浏览器模式；
- B 站和企业官网用例不需要 Cookie；微博、小红书、脉脉用例通过可选 Cookie 文件注入，未提供时跳过；
- 只记录用例名、状态码、`used_mode` 和解析数量，不打印 token、Cookie 和 HTML 正文。

### 功能验收样本

| 场景 | 输入 | 期望 |
|---|---|---|
| 小红书用户搜索 | 搜索页 URL + 企业 Cookie + click `#user` + wait `.user-list-item` | 返回 30 条账号卡片 HTML，含昵称、用户 ID、行业标签、企业认证图标 |
| 小红书账号主页 | 主页 URL + Cookie | 返回 `basicInfo`、`desc`、`verifyInfo` 等 SSR 数据 |
| B 站账号资料 | B 站用户页或公开 card 接口 | 能拿到昵称、`official_verify.desc` |
| 微博账号页 | 微博账号页 URL + 登录态 Cookie（按需 actions） | 返回页面 HTML，能被调用方按微博页面结构解析 |
| Session 复用 | 先 `keep_session=true`，再带 `session_id` 执行 click | 第二次请求复用同一页面/Cookie 状态 |
| 失败场景 | 风控页、404、429、超时 | 返回对应错误码且不留下 session/浏览器资源 |

## 13. 迁移与回滚

1. Go 版先监听测试端口，例如 `:8081`；
2. 通过单元测试和 `go run ./e2e ...` 端到端烟测；
3. 构建新的 Docker 镜像并更新 compose 镜像 tag；
4. 旧 Python 实现已从仓库移除，线上旧镜像停止后不再保留 Python 部署；
5. 如需回滚，使用旧镜像 tag 重启容器；更早的 Python 源码可从 git 历史找回；
6. 对外 API 不变，调用方无需改地址或 token。

## 14. 已确认决策

1. 使用 `go-rod/rod`，直接通过 CDP 控制完整 Chromium。
2. 旧 Python 实现已下线并从仓库移除；如已部署旧镜像，观察期内仍可通过旧镜像 tag 回滚。
3. E2E 测试单独放在 `e2e/` 目录，使用 Go 命令程序，不进入默认 `go test ./...`。
4. 部署使用 `deploy/compose.yml` 的三个功能模块：抓取（`xfetch-social`）、文档（`docs`）、监控（`prometheus` + `grafana`）。
5. 文档分层：`README.md` 面向使用者，`docs/openapi.yaml` + Scalar 在线 API 文档面向使用者，`docs/api.md` 是 Markdown 版 API 说明，`docs/dev/` 面向开发者。
