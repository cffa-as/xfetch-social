# xfetch-social Go 版架构设计

> 状态：Draft，待 review  
> 目标：把当前 Python + Playwright 的 `xfetch-social` 重写为 Go 单二进制服务，保持现有 `/v2/scrape` 接口兼容，并保留完整 Chromium + Xvfb 的社媒抓取能力。

## 1. 背景与目标

`xfetch-social` 是 xfetch 的社媒浏览器变体，当前主要用于小红书、B 站、微信公众号等站点的 HTML 抓取。Python 版使用 FastAPI + Playwright，能工作，但部署依赖 Python venv、Playwright driver 和浏览器安装流程，服务形态不够轻。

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
- 不把 xfetch 主仓和本服务合并发布。

## 2. 选型：Go + go-rod/rod

推荐使用 `github.com/go-rod/rod`，直接通过 Chrome DevTools Protocol 控制 Chromium。

| 方案 | 结论 | 原因 |
|---|---|---|
| `go-rod/rod` | 推荐 | 单二进制，直接 CDP，不依赖 Node/Playwright driver；API 足够支撑页面导航、Cookie、点击、输入、等待和获取 HTML |
| `chromedp` | 备选 | 同样直接 CDP，但低层 API 更啰嗦，动作和会话封装代码更多 |
| `playwright-go` | 不优先 | 仍需 Playwright driver 和浏览器安装流程，没有达到“Go 单二进制”的主要收益 |
| 继续 Python | 保留回滚 | 已验证过小红书、B 站、微信文章链路，Go 版完成 parity 前继续保留 |

## 3. 仓库边界与代码结构

### 3.1 仓库边界

应用代码和部署配置分开维护：

| 仓库 | 内容 | 不包含 |
|---|---|---|
| `xfetch-social` | Go 应用源码、测试、构建脚本、接口文档 | systemd、Xvfb 配置、机器路径、环境 `.env`、服务器脚本 |
| `xfetch-social-deploy`（或现有 infra/deploy 仓） | systemd unit、Xvfb 配置、部署脚本、环境变量模板、机器路径 | 业务代码、浏览器操作逻辑 |

原因：

- 应用发布和机器部署是两种节奏，混在一起会让代码历史被环境配置污染；
- 部署仓包含内部路径、端口、机器约定，不适合和公开代码仓混在一起；
- 应用仓可以独立测试、构建、发版本；部署仓只负责“把某个版本跑起来”。

如果团队暂时不想拆仓库，至少在应用仓中不保存部署文件；部署配置通过独立目录或现有运维仓管理。

### 3.2 应用仓结构

```text
xfetch-social/
  cmd/
    xfetch-social/
      main.go                # 仅做启动 wiring：config -> service -> http server
  internal/
    config/                  # 环境变量读取、默认值、校验
    fetch/                   # 抓取用例编排：导航、会话、动作、输出
    browser/                 # Chromium 启动、incognito context、页面生命周期
    session/                 # session 池、LRU 淘汰、空闲回收、并发限制
    action/                  # Action 类型、校验、执行
    detect/                  # 风控页识别（纯函数优先）
    htmlmd/                  # HTML -> Markdown
    transport/
      httpapi/               # 路由、鉴权、JSON DTO、错误映射
  go.mod
  go.sum
  Makefile                   # build/test/lint
  README.md                  # 开发、测试、接口说明
  testdata/
  docs/
    architecture.md
```

约束：

- `cmd/xfetch-social/main.go` 不写业务逻辑，只负责组装依赖；
- `transport/httpapi` 不直接操作浏览器，只调用 `fetch` 用例；
- `fetch` 负责流程编排，不关心 HTTP 细节；
- `browser` 封装 Chromium/CDP，后续替换 rod/chromedp 时不影响 HTTP 层；
- `detect` 和 `htmlmd` 保持纯函数，方便单测；
- 只有确有多个实现时才抽接口，避免为了“架构感”堆 interface。

### 3.3 部署仓结构

```text
xfetch-social-deploy/
  systemd/
    xfetch-social.service
  xvfb/
    xvfb.conf
  env/
    xfetch-social.env.example
  scripts/
    deploy.sh
    healthcheck.sh
  README.md
```

部署仓通过版本号或二进制/镜像 tag 引用应用仓产物，例如：

```text
xfetch-social v0.1.0
  -> 部署仓固定版本
  -> systemd 启动 /opt/xfetch-social/xfetch-social
```

## 4. 运行模型

### 4.1 进程与浏览器生命周期

- 进程启动：读取配置，校验 `XFECTH_TOKEN`，启动一个 Chromium 实例。
- Linux 上通过 systemd 的 `xvfb-run` 启动 `xfetch-social`，Chromium 使用完整 Chromium 有头模式。
- 每个一次性请求使用独立 incognito context/page，请求结束关闭，避免 Cookie 互相污染。
- 每个 `keep_session=true` 请求保留独立 incognito context/page，后续通过 `session_id` 复用。
- 进程退出时先停止接收新请求，再关闭所有 session 和 Chromium。

建议启动参数：

```text
--no-sandbox
--disable-dev-shm-usage
--disable-gpu
--disable-blink-features=AutomationControlled
```

浏览器可执行文件通过 `XFECTH_CHROMIUM_PATH` 指定，默认使用部署时安装的完整 Chromium。

### 4.2 并发与会话

- `XFECTH_MAX_CONCURRENCY`：全局 semaphore，限制同时执行的页面抓取数。
- `XFECTH_MAX_SESSIONS`：最多保留的会话数。
- `XFECTH_SESSION_IDLE_SECONDS`：会话空闲回收时间，后台定时清理。
- 会话数达到上限时沿用当前策略：淘汰最久未使用的会话；如果要求显式失败，可在 review 时改为 `too_many_sessions`。
- 每个 session 有独立互斥锁，同一 session 上的续操作串行执行。

## 5. HTTP API 契约

### 5.1 `GET /healthz`

保持无鉴权，用于 systemd / 探活：

```json
{
  "ok": true,
  "sessions": 0,
  "max_sessions": 3
}
```

### 5.2 `POST /v2/scrape`

请求头：

```http
Authorization: Bearer <XFECTH_TOKEN>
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
- `close_session` 必须带 `session_id`；
- `close_session` 不能和 `actions` 同时使用；
- `url` 只允许 `http` / `https`；
- `headers` 只允许 `If-None-Match`、`If-Modified-Since`；
- `actions` 只允许白名单动作：`click`、`scroll`、`fill_page`、`enter`、`wait`。

响应继续保持当前结构：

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

错误继续使用：

```json
{
  "success": false,
  "error": {
    "code": "bad_params | blocked | retryable | session_not_found | internal_error",
    "message": "...",
    "retryable": false
  }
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
    S->>S: Bearer 鉴权 + JSON 校验
    alt 带 session_id
        S->>T: 取 session
    else 新请求
        S->>T: 获取并发名额
        S->>B: 创建 incognito context/page
    end
    S->>P: 设置 UA/时区/视口/Cookie
    P->>P: 导航 + 等待 load
    P->>P: 执行 actions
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
- 默认 UA 保持 Chrome 桌面 UA；后续如需微信文章移动端 UA，通过请求级配置扩展，不在第一版硬编码。
- Cookie 注入逻辑：解析 `name=value; ...`，按目标 URL host 推导父域（处理 `com.cn` 等二级后缀），写入浏览器 Cookie。

### 6.2 Action 映射

| Action | Go/rod 实现 |
|---|---|
| `click` | 按 selector 定位元素并点击，带超时 |
| `scroll` | 按 selector 或 delta 滚动页面 |
| `fill_page` | 定位输入框并填写 value |
| `enter` | 对当前输入框发送 Enter |
| `wait selector` | 等待 selector 可见/存在，带超时 |
| `wait response` | 监听 CDP 网络事件，匹配 URL/资源关键字并等待响应 |

`wait response` 是 Go 版与 Playwright 行为差异最大的部分，需要通过 CDP event listener 实现并做回归测试。

### 6.3 风控页识别

保留当前 Python 版的判断维度：

- HTTP 状态码非 2xx/3xx；
- 最终 URL 命中登录/错误路径；
- HTML 文本命中验证码、安全验证、访问频繁、浏览器环境异常等标记；
- 返回 `403 blocked`，`retryable=false`。

所有风控规则可集中放在 `internal/blocked`，站点特定规则通过配置或常量表维护。

## 7. 配置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `XFECTH_TOKEN` | 无 | Bearer token，必填 |
| `XFECTH_MAX_SESSIONS` | `2` | 最大会话数 |
| `XFECTH_MAX_CONCURRENCY` | `2` | 最大并发抓取数 |
| `XFECTH_SESSION_IDLE_SECONDS` | `300` | 会话空闲回收时间 |
| `XFECTH_CHROMIUM_PATH` | 自动查找 | 完整 Chromium 可执行文件路径 |
| `XFECTH_USER_AGENT` | 当前桌面 UA | 默认 User-Agent |
| `XFECTH_TIMEZONE` | `Asia/Shanghai` | 浏览器时区 |
| `XFECTH_BIND_ADDR` | `:80` | HTTP 监听地址 |

环境变量名继续保留 `XFECTH_` 前缀，兼容现有 systemd `.env`。

## 8. 安全与边界

- `/v2/scrape` 必须校验 Bearer token，使用常量时间比较。
- 不记录 token、Cookie、页面敏感内容；日志只记录 request id、状态、耗时、错误码。
- 限制请求体大小，避免异常大 JSON。
- Action 只支持白名单，不执行任意 JS。
- 不提供 SSRF 白名单扩展：`xfetch-social` 是内部抓取服务，但仍建议只在内网暴露。
- 不保存用户 Cookie 到磁盘；session 只存在进程内存。

## 9. 部署边界

部署配置不放在 `xfetch-social` 应用仓中，统一放在部署仓 `xfetch-social-deploy` 或现有 infra/deploy 仓。

应用仓只产出：

- `xfetch-social` Go 二进制；
- 版本 tag；
- 可选的容器镜像（如果团队采用容器部署）。

部署仓负责：

- systemd unit；
- `xvfb-run` 启动参数；
- `/opt/xfetch-social`、Chromium 路径、内存限制等机器配置；
- 环境变量模板和真实 `.env` 的注入方式；
- 发布、回滚、健康检查脚本。

运行形态保持不变：

```text
systemd
  -> xvfb-run
  -> /opt/xfetch-social/xfetch-social
  -> 启动完整 Chromium
  -> 监听 :80
```

## 10. 测试计划

### 单元测试

- Cookie header 解析和父域推导；
- 请求参数校验；
- 风控标记识别；
- LRU session 淘汰和空闲回收；
- Header 白名单。

### 集成测试

- `/healthz` 返回正常；
- `/v2/scrape` 抓取公开页面 HTML / Markdown；
- `click`、`fill_page`、`enter`、`wait selector`、`wait response`；
- `keep_session` 续操作和 `close_session`；
- 并发请求不超 `MAX_CONCURRENCY`；
- 风控页返回 `403 blocked`。

### 回归样本

- 小红书搜索页 + 用户 Tab；
- 小红书主页；
- B 站用户页/接口；
- 微信文章页（完整 `chksm` URL + 合适 UA）；
- 微信 `getverifyinfo` 仍应返回“需要微信客户端”，不能误判为成功。

## 11. 迁移与回滚

1. Go 版先监听测试端口，例如 `:8081`；
2. 用相同请求对比 Python 版和 Go 版的 `final_url`、`html`、`status`、`session_id`；
3. 通过 smoke test 后，把 systemd 指向 Go 二进制；
4. Python 版保留一个版本周期，作为回滚；
5. 回滚方式：systemd 执行旧 Python 单元并恢复旧端口；
6. 对外 API 不变，调用方无需改地址或 token。

## 12. 待 review 的问题

1. 选 `go-rod/rod` 是否认可？还是更偏向 `chromedp`？
2. 应用仓和部署仓拆成两个仓库是否认可？部署仓用新建 `xfetch-social-deploy` 还是挂到现有 infra 仓？
3. Session 达到 `MAX_SESSIONS` 时，是继续淘汰最久未用，还是直接返回 `too_many_sessions`？
4. 是否需要第一版就支持请求级 `user_agent`（用于微信公众号移动端页面）？
5. `wait_for response` 的匹配规则需要和现有调用方确认：按 URL 子串、method 还是状态码？
6. 是否保留 Python 版一个发布周期作为回滚？我建议保留。
