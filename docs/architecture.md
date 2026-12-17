# xfetch-social Go 版架构设计

> 状态：Draft，待 review  
> 目标：把当前 Python + Playwright 的 `xfetch-social` 重写为 Go 单二进制服务，保持现有 `/v2/scrape` 接口兼容，并保留完整 Chromium + Xvfb 的社媒抓取能力。

## 1. 背景与目标

`xfetch-social` 是 xfetch 的社媒浏览器变体，当前主要用于小红书、B 站、微博等社媒站点的 HTML 抓取。Python 版使用 FastAPI + Playwright，能工作，但部署依赖 Python venv、Playwright driver 和浏览器安装流程，服务形态不够轻。

Go 版目标：

- 单二进制部署，进程模型简单；
- 保留现有 API 契约和客户端调用方式；
- 保留完整 Chromium + Xvfb + 反自动化启动参数；
- 支持会话保持、Action 执行、Cookie 注入、风控页识别；
- 保持低并发、可控内存、可观测、可回滚。

非目标：

- 不做账号注册、登录、验证码绕过；
- 不承诺突破平台风控；
- 不在 Go 版中引入新的站点头或自动登录逻辑；
- 不支持微信公众号账号搜索和认证主体获取（需要微信客户端会话，不属于浏览器网页抓取能力）；
- 不把 xfetch 主仓和本服务合并发布。

## 2. 选型：Go + go-rod/rod

已确定使用 `github.com/go-rod/rod`，直接通过 Chrome DevTools Protocol 控制 Chromium。

| 方案 | 结论 | 原因 |
|---|---|---|
| `go-rod/rod` | **已选** | API 抽象比 chromedp 高，支持导航、Cookie、点击、输入、等待、CDP 事件监听；单二进制，不依赖 Node/Playwright driver |
| `chromedp` | 未选 | 同样直接 CDP，但动作、会话和等待封装需要更多样板代码 |
| `playwright-go` | 未选 | 仍需 Playwright driver 和浏览器安装流程，没有达到“Go 单二进制”的主要收益 |
| 原 Python 版 | 已下线 | 源码已从仓库移除；如线上仍运行旧镜像，观察期内可通过旧镜像 tag 回滚，旧代码保留在 git 历史 |

## 3. 仓库边界与代码结构

### 3.1 仓库边界

部署配置和应用代码放在同一个仓库，但使用独立目录，不混入代码目录：

| 目录 | 内容 |
|---|---|
| `cmd/`、`internal/` | Go 应用源码和测试 |
| `deploy/` | Docker、Xvfb 启动方式、配置模板、部署和健康检查脚本 |
| `docs/` | 架构和接口文档 |

原则：

- `deploy/` 不进入 `internal/` 或 `cmd/`；
- 代码仓不保存真实配置文件、token、cookie；
- 部署目录内的文件只负责“怎么跑起来”，不包含浏览器操作逻辑；
- 同一版本 tag 同时固定代码和部署文件，避免版本错配。

### 3.2 应用仓结构

```text
xfetch-social/
  cmd/
    xfetch-social/
      main.go                # Go 程序入口：解析 -config、加载 YAML、组装依赖、启动 HTTP server
  internal/
    config/                  # YAML 配置读取、默认值、校验
    fetch/                   # 抓取用例编排：导航、会话、动作、输出
    browser/                 # Chromium 启动、incognito context、页面生命周期
    session/                 # session 池、LRU 淘汰、空闲回收、并发限制
    action/                  # Action 类型、校验、执行
    blocked/                 # 风控页识别（纯函数优先）
    htmlmd/                  # HTML -> Markdown（封装 github.com/JohannesKaufmann/html-to-markdown v1.6.0）
    httpapi/                 # 路由、鉴权、JSON DTO、错误映射
  deploy/                    # 部署文件，与代码目录分离
  docs/
    architecture.md
  go.mod
  go.sum
  Makefile                   # build/test/lint
  README.md                  # 开发、测试、接口说明
  testdata/
```

约束：

- `cmd/xfetch-social/main.go` 不写业务逻辑，只负责组装依赖；
- `httpapi` 不直接操作浏览器，只调用 `fetch` 用例；
- `fetch` 负责流程编排，不关心 HTTP 细节；
- `browser` 封装 Chromium/CDP，后续替换 rod/chromedp 时不影响 HTTP 层；
- `blocked` 和 `htmlmd` 保持纯函数，方便单测；
- 只有确有多个实现时才抽接口，避免为了“架构感”堆 interface。

`cmd/xfetch-social/main.go` 是 Go 的约定程序入口：仓库可以有多个可执行程序时，每个程序放在 `cmd/<name>/` 下。这个文件只做启动 wiring（读参数、加载配置、创建 browser/session/fetch/httpapi 并启动），不写业务逻辑，方便测试和后续加子命令。

### 3.3 可维护性原则：站点无关

`xfetch-social` 是一个**通用浏览器抓取服务**，不是社媒站点适配器集合。站点差异放在调用方或 xSite/worker 的站点配置里，服务内部不写站点分支。

| 归属 | 内容 |
|---|---|
| `xfetch-social` 服务 | 浏览器启动、cookie 注入、页面导航、动作执行、超时、session、通用错误映射、HTML/Markdown 输出 |
| 调用方 / xSite source / worker 配置 | 站点 URL 模板、查询词、Cookie、页面动作 `actions`、字段解析、站点专属验收 |

具体约束：

- 不在服务里写 `if site == "xiaohongshu"`、站点专用选择器或站点专用字段解析；
- 站点差异通过请求参数表达：`url`、`cookie`、`headers`、`actions`、`timeout_ms`；
- 新增站点优先验证能否只用现有参数组合完成；确实缺少通用能力时，再向 `/v2/scrape` 增加通用能力，不增加站点参数；
- `blocked` 只保留通用 HTTP 状态和通用验证文案，站点专属的验证页/选择器由调用方决定是否重试或解析；
- 站点配方（URL、Cookie、动作、解析）有独立配置和回归样例，变更不需要改服务代码或重新发版；
- 对外契约保持 `/v2/scrape` 稳定，只做向后兼容的字段扩展；
- 代码层保持简单依赖方向：`httpapi -> fetch -> browser/action/session`，不要让底层知道 HTTP 或站点概念。

这样可维护性的核心是：**服务保持小而稳定，站点变化留在配置层**。不要为了“支持更多站点”不断往服务里加站点分支和解析代码。

### 3.4 部署目录结构

```text
deploy/
  compose.yml               # 三个服务：xfetch-social、docs、monitoring
  xfetch/
    Dockerfile              # xfetch-social 镜像
    entrypoint.sh
  docs/
    Dockerfile              # MkDocs 构建 + nginx 静态文档
    mkdocs.yml
  monitoring/
    prometheus.yml.example  # Prometheus 抓取配置模板
  config/
    xfetch-social.yaml.example
  scripts/
    healthcheck.sh
```

部署目录负责：

- 三个 Docker 服务的镜像、compose 和配置：`xfetch-social`（抓取）、`docs`（文档）、`monitoring`（Prometheus）；
- `xvfb-run` 启动参数；
- 容器内路径、Chromium 路径、配置挂载、内存限制等部署配置；
- 配置模板和真实配置文件的注入方式；
- 发布、回滚、健康检查脚本。

## 4. 运行模型

### 4.1 进程与浏览器生命周期

- 进程启动：读取 YAML 配置，校验 `token`，启动一个 Chromium 实例。
- Docker 中通过 `entrypoint.sh` 的 `xvfb-run` 启动 `xfetch-social`，Chromium 使用完整 Chromium 有头模式。
- 每个一次性请求使用独立 incognito context/page，请求结束关闭，避免 Cookie 互相污染。
- 每个 `keep_session=true` 请求保留独立 incognito context/page，后续通过 `session_id` 复用。
- 异常路径也必须关闭 context/page，不能泄漏浏览器资源。
- 进程退出：先停止接收新请求，等待在途请求短暂 drain，再关闭所有 session 和 Chromium。

建议启动参数：

```text
--no-sandbox
--disable-dev-shm-usage
--disable-gpu
--disable-blink-features=AutomationControlled
```

浏览器可执行文件通过 `chromium_path` 配置指定，默认使用部署时安装的完整 Chromium。

配置 `proxy.server` 后 Chromium 通过 `--proxy-server` 使用代理；配置代理认证时通过 CDP Fetch 鉴权事件提供用户名密码；条件请求 HTTP 回退也使用同一代理配置。

### 4.2 浏览器异常与健康检查

- 进程启动时 Chromium 启动失败：直接退出，由 Docker `restart: unless-stopped` 重启。
- 运行期 Chromium 崩溃：当前在途请求失败；如果浏览器实例无法恢复，进程退出，由 Docker 拉起，不在进程内做复杂 watchdog。
- `/healthz` 保持简单，只返回服务存活和 session 计数（Docker HEALTHCHECK 调用容器内 `:8080`）：

```json
{
  "ok": true,
  "sessions": 0,
  "max_sessions": 2
}
```

### 4.3 并发与会话

- `max_concurrency`：全局 semaphore，限制同时执行的页面抓取数；续用 `session_id` 的请求也占用名额。
- `max_sessions`：最多保留的会话数。
- `session_idle_seconds`：会话空闲回收时间，后台定时清理。
- session 记录只需要保存 context/page、`last_used` 和互斥锁，不引入正式状态机。
- 达到 `max_sessions` 时优先淘汰最久未使用的空闲 session；如果所有 session 都在执行中，返回 `503 retryable`，不关闭 active session。
- 同一 session 上的续操作串行执行；`close_session` 等待该 session 当前操作结束。

## 5. HTTP API 契约

### 5.1 `GET /healthz`

保持无鉴权，用于 Docker HEALTHCHECK / 探活：

```json
{
  "ok": true,
  "sessions": 0,
  "max_sessions": 2
}
```

### 5.2 `POST /v2/scrape`

请求头：

```http
Authorization: Bearer <config.token>
Content-Type: application/json
```

请求体：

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
    {"type": "wait", "wait_for": "selector", "selector": ".user-list-item"}
  ],
  "keep_session": false,
  "session_id": null,
  "close_session": false,
  "timeout_ms": 60000
}
```

约束：

- `url` 与 `session_id` 互斥；
- `close_session` 必须带 `session_id`，不能和 `actions`、`keep_session` 同时使用；
- `url` 只允许 `http` / `https`；
- `headers` 只允许 `If-None-Match`、`If-Modified-Since`；
- `actions` 只允许白名单动作：`click`、`scroll`、`fill_page`、`enter`、`wait`；
- `timeout_ms` 是**整个请求的总超时预算**，从请求开始计时，导航、Action、读取 HTML 都共享剩余时间。

响应：

```json
{
  "success": true,
  "status": 200,
  "final_url": "https://...",
  "headers": {"etag": "...", "last_modified": "...", "content_type": "..."},
  "html": "...",
  "markdown": null,
  "not_modified": false,
  "session_id": null
}
```

字段语义：

- `format=html`：`html` 有值，`markdown=null`；
- `format=markdown`：`markdown` 有值，`html=null`；
- `not_modified=true`：`html=null`，`markdown=null`；
- `close_session=true` 的响应固定为：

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
| `blocked` | 403 | 目标页面被风控、验证码或登录墙拦截 |
| `not_found` | 404 | 目标页面 404/410 |
| `rate_limited` | 429 | 目标站点限流 |
| `session_not_found` | 404 | session 已过期或不存在 |
| `retryable` | 502/504 | 网络超时、目标 5xx、导航失败 |
| `internal_error` | 500 | 服务内部错误 |

说明：

- `target_status` 只在目标页错误时出现；
- `retry_after_s` 只在目标站点返回 `Retry-After` 时出现；
- 风控页识别必须忽略 `<script>`/`<style>` 内容，避免正常页面的隐藏登录弹窗或前端 bundle 误判。

### 5.3 `GET /metrics`

需要 Bearer token，返回 Prometheus 文本格式指标：

- `xfetch_inflight_requests`（当前处理中的 `/v2/scrape` 请求数）
- `xfetch_sessions` / `xfetch_max_sessions`
- `xfetch_concurrency_in_use` / `xfetch_max_concurrency`
- `xfetch_scrape_success_total` / `xfetch_scrape_errors_total{code=...}`
- `xfetch_http_requests_total{method,path,status}`
- `xfetch_http_request_duration_seconds` 直方图

日志和指标都不记录 token、Cookie、代理密码和 HTML 正文。

### 5.4 `GET /status`

需要 Bearer token，返回当前正在处理的 scrape 请求列表和会话/并发统计。请求只暴露 `request_id`、类型、目标 host、session_id 和耗时，不返回完整 URL、Cookie 或页面内容；任务结束后自动从列表移除。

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

## 6. 请求执行流程

```mermaid
sequenceDiagram
    participant C as Client
    participant S as HTTP Server
    participant T as Session Manager
    participant B as Browser Manager
    participant P as Page/Action Runner
    C->>S: POST /v2/scrape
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

### 6.1 页面参数

- 视口：`1365x900`
- 语言：`zh-CN`
- 时区：`Asia/Shanghai`
- 默认 UA 由 YAML `user_agent` 配置；不在服务里按站点切换 UA。
- 页面参数通过 per-context / per-page 的 CDP emulate 设置，不影响其他 session。

### 6.2 Cookie 注入

- 使用 `golang.org/x/net/publicsuffix` 推导可注册域，不硬编码二级后缀表。
- 目标 host 为 IP 或 `localhost` 时，不设置 `domain`，按 URL 注入。
- 目标为域名时按目标 scheme 设置 `secure`，`path=/`。
- 明确使用 domain cookie 或 host-only cookie 的策略，默认按父域注入以适配 `xiaohongshu.com` 的跨子域登录态。
- Cookie 只在目标请求的浏览器 context 内存在，不落盘、不打印日志。

### 6.3 导航与响应追踪

- 导航：`page.goto` 等待 `domcontentloaded`，受剩余总超时约束；随后尝试等待 `load`，最多 `min(剩余时间, 10s)`，等待失败不直接报错。
- 响应追踪：监听 CDP 的 document 响应事件，并且只取**主 frame**，避免 iframe 的响应覆盖 `status` / `final_url` / `headers`。
- Action 触发页面跳转后，用最新主 frame 的响应更新 `status`、`final_url`、`headers`。
- 304：返回 `not_modified=true`，不返回 HTML/Markdown。
- 每次抓取结束前读取主 frame 的 `documentElement.outerHTML`；读取失败短暂重试，最后回退到页面 HTML。

### 6.4 页面内容与格式

- `format=html` 返回主 frame 当前 DOM 的序列化 HTML；
- `format=markdown` 使用 Go 库 `github.com/JohannesKaufmann/html-to-markdown`（v1.6.0，CommonMark 规则）转换，封装在 `internal/htmlmd`；保持链接、图片和代码块，并用样例做 Python `markdownify` 兼容回归；
- 对 JSON API 场景，HTML 可能是 Chromium 的 `<pre>` 包装；当前版本不新增 raw 格式，调用方按 HTML 解析，后续如有需要再加 `format=raw/text`。

### 6.5 页面边界行为

- 只提取主 frame，不合并 iframe 内容；
- 新 Tab/弹窗默认不切换，避免读到错误页面；
- `beforeunload` 弹窗自动接受，下载默认取消；
- 超时或取消时关闭本请求创建的 page/context。

### 6.6 Action 映射与语义

| Action | Go/rod 实现 |
|---|---|
| `click` | 按 selector 定位元素并点击；点击后尝试等待 `domcontentloaded`，最多 `min(剩余时间, 10s)`，忽略等待错误；随后固定等待 200ms |
| `scroll` | 有 selector 时滚动到元素可见；否则 `mouse.wheel(0, delta)`，`delta` 默认 `800` |
| `fill_page` | 定位输入框并填写 value |
| `enter` | 发送 `key`，默认 `Enter`；随后尝试等待 `domcontentloaded`，最多 `min(剩余时间, 10s)`；再等 200ms |
| `wait selector` | 等待 selector 可见，带剩余超时 |
| `wait response` | 监听 CDP 网络事件，等待响应 URL **包含** `action.value` 子串，带剩余超时；不是正则匹配，不按 method/status 过滤 |

每个 Action 执行完成后固定等待 200ms，保持与当前 Python 版一致。

### 6.7 风控页识别

保留通用判断维度，不写站点专用规则：

- HTTP 状态码 401/403；
- 最终 URL 命中登录/验证码 host；
- HTML 去除 `<script>`/`<style>` 后，命中验证码、安全验证、访问频繁、浏览器环境异常、请切换可靠网络等通用标记；
- 返回 `403 blocked`，`retryable=false`。

所有通用规则集中在 `internal/blocked`。如果某个站点没有命中通用标记，调用方根据返回的 `status` / `html` 自行判断；不向服务增加站点专用规则。

## 7. 配置

服务通过启动参数 `-config <path>` 读取 YAML 配置文件，不使用环境变量。YAML 示例见 `deploy/config/xfetch-social.yaml.example`。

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
| `bind` | `:80` | HTTP 监听地址；Docker 镜像示例为 `:8080` |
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

- 启动时一次性读取，校验必填字段和取值范围，校验失败直接退出；
- 配置结构体只存在于 `internal/config`，其他包接收结构化配置，不自己读文件；
- 配置文件挂载进容器，不通过环境变量传 token 或其他配置；
- 真实配置文件不提交到仓库。

## 8. 安全与边界

- `/v2/scrape` 校验 Bearer token，请求体限制 1MB；
- 不打印 token、Cookie、代理密码、HTML 正文；
- 默认拒绝 loopback/private/link-local/metadata 地址；
- Action 只支持白名单，不执行任意 JS。

## 9. 日志

- 结构化 JSON 日志输出到 stdout，由 Docker 日志收集；
- 只记录 `request_id`、HTTP 状态、耗时、错误码、并发/session 计数；
- 禁止输出 Cookie、token 和 HTML 正文。

## 10. 部署

推荐 Docker 部署。部署文件放在同一仓库的 `deploy/` 目录，与代码目录分离：

```text
deploy/
  compose.yml
  xfetch/Dockerfile
  xfetch/entrypoint.sh
  docs/Dockerfile
  docs/mkdocs.yml
  monitoring/prometheus.yml.example
  config/xfetch-social.yaml.example
  scripts/healthcheck.sh
```

镜像内固定 Go 二进制、完整 Chromium、Xvfb 和字体，启动入口：

```text
tini -> xvfb-run -> /app/xfetch-social -config /app/config.yaml
```

compose 配置包含：

- `ports: "80:8080"`（容器内非 root 用户监听 8080）
- `shm_size: 512m`
- `mem_limit: 1200m`
- 挂载 `deploy/config/xfetch-social.yaml:/app/config.yaml:ro`
- `restart: unless-stopped`
- Docker HEALTHCHECK 调用容器内 `127.0.0.1:8080/healthz`
- `docs`：MkDocs 构建 README 和架构文档，nginx 暴露 `8081:80`
- `monitoring`：Prometheus 单容器，挂载 `deploy/monitoring/prometheus.yml`，带 Bearer token 抓取 `xfetch-social:8080/metrics`，暴露 `9090:9090`

应用仓构建 `xfetch-social` 二进制，镜像 tag 对应应用版本；真实配置文件不提交到仓库，`prometheus.yml` 中的 token 与 `xfetch-social.yaml` 保持一致。

## 11. 测试计划

### 单元测试

- Cookie header 解析、publicsuffix 域名推导、IP/localhost 处理；
- 请求参数校验；
- 风控标记识别，包含正常页面隐藏登录弹窗不误报；
- LRU session 淘汰和空闲回收；
- Header 白名单、SSRF 地址校验。

### 集成测试

- `/healthz` 返回正常；
- `/v2/scrape` 抓取公开页面 HTML / Markdown；
- `click`、`fill_page`、`enter`、`wait selector`、`wait response`；
- `keep_session` 续操作和 `close_session`；
- 并发请求不超 `max_concurrency`；
- session 满且无空闲 session 时返回 503 `retryable`，不淘汰 active session；
- 超时预算覆盖导航 + actions + HTML 读取；
- 风控页返回 `403 blocked`。

### E2E 搜索烟测

- 独立目录 `e2e/`，Python 3 标准库脚本，不进入默认 `go test ./...`；
- 通过已启动服务的 `/v2/scrape` 验证 B 站用户/综合搜索、微博用户/内容搜索；
- B 站不需要 Cookie；微博用例通过 `--weibo-cookie-file` 注入 Cookie，未提供时跳过；
- 只记录用例名、状态码和解析数量，不打印 token、Cookie 和 HTML 正文。

### 功能验收样本

| 场景 | 输入 | 期望 |
|---|---|---|
| 小红书用户搜索 | 搜索页 URL + 企业 Cookie + click `#user` + wait `.user-list-item` | 返回 30 条账号卡片 HTML，含昵称、用户 ID、行业标签、企业认证图标 |
| 小红书账号主页 | 主页 URL + Cookie | 返回 `basicInfo`、`desc`、`verifyInfo` 等 SSR 数据 |
| B 站账号资料 | B 站用户页或公开 card 接口 | 能拿到昵称、`official_verify.desc` |
| 微博账号页 | 微博账号页 URL + 登录态 Cookie（按需 actions） | 返回页面 HTML，能被调用方按微博页面结构解析 |
| Session 复用 | 先 `keep_session=true`，再带 `session_id` 执行 click | 第二次请求复用同一页面/Cookie 状态 |
| 失败场景 | 风控页、404、429、超时 | 返回对应错误码且不留下 session/浏览器资源 |

- Python 版与 Go 版同请求对比 `final_url`、`html`、`status`、错误码。

## 12. 迁移与回滚

1. Go 版先监听测试端口，例如 `:8081`；
2. 通过单元测试和 `e2e/search_smoke.py` 搜索烟测；
3. 构建新的 Docker 镜像并更新 compose 镜像 tag；
4. 旧 Python 实现已从仓库移除，线上旧镜像停止后不再保留 Python 部署；
5. 如切换后需要回滚，使用旧镜像 tag 重启容器；更早的 Python 源码可从 git 历史找回；
6. 对外 API 不变，调用方无需改地址或 token。

## 13. 已确认决策

1. 使用 `go-rod/rod`，直接通过 CDP 控制完整 Chromium。
2. 旧 Python 实现已下线并从仓库移除；如已部署旧镜像，观察期内仍可通过旧镜像 tag 回滚。
3. E2E 测试单独放在 `e2e/` 目录，使用 Python 3 标准库脚本，不进入默认 `go test ./...`。
