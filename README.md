# xfetch-social

xfetch 的社媒浏览器变体，面向需要完整浏览器环境、登录态 Cookie 和页面动作的站点 HTML 抓取。

当前主要适配小红书、B 站、微博等可通过公开网页/浏览器访问的社媒页面（微博通常需要登录态 Cookie）。

> 不覆盖微信公众号账号搜索和认证主体获取：这些信息需要微信客户端会话，无法通过普通网页 HTML 获取。

## 特点

- FastAPI + Playwright，对外提供 `/v2/scrape` 和 `/healthz`
- 使用完整 Chromium，通过 Xvfb 在 Linux 上运行有头模式
- 启动参数包含 `--disable-blink-features=AutomationControlled`
- 统一时区 `Asia/Shanghai`、语言 `zh-CN` 和视口
- 支持请求级 Cookie 注入，Cookie 按父域设置，适配跨子域登录态
- 支持基础风控/验证码页面识别
- 支持浏览器会话复用和简单并发控制

## API

### `GET /healthz`

返回服务状态、当前会话数和最大会话数。

### `POST /v2/scrape`

请求头：

```http
Authorization: Bearer <XFECTH_TOKEN>
Content-Type: application/json
```

请求体主要字段：

| 字段 | 说明 |
| --- | --- |
| `url` | 要抓取的页面地址 |
| `format` | `html` 或 `markdown` |
| `cookie` | 可选，Cookie 字符串；按父域注入 |
| `headers` | 可选，仅允许条件请求相关头 |
| `actions` | 可选，页面动作列表，如 click / fill_page / enter / wait |
| `keep_session` | 是否保留浏览器会话，返回 `session_id` |
| `session_id` | 复用已有会话时传入，与 `url` 互斥 |
| `close_session` | 关闭已有会话 |
| `timeout_ms` | 页面超时时间 |

>`/v2/scrape` 的对外契约保持兼容，迁移自 `xfetch-lite`。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `XFECTH_TOKEN` | 空 | Bearer token，必须设置 |
| `XFECTH_MAX_SESSIONS` | `2` | 最大保留会话数 |
| `XFECTH_MAX_CONCURRENCY` | `2` | 页面抓取并发上限 |
| `XFECTH_SESSION_IDLE_SECONDS` | `300` | 会话空闲回收时间 |
| `PLAYWRIGHT_BROWSERS_PATH` | 默认 Playwright 路径 | Chromium 安装目录 |

> 环境变量名目前保留 `XFECTH_` 前缀以兼容现有部署。

## 部署

推荐使用 Docker。部署文件在 `deploy/` 目录，与 `cmd/`、`internal/` 代码目录分离：

```text
deploy/
  docker/Dockerfile
  docker/docker-compose.yml
  docker/entrypoint.sh
  env/xfetch-social.env.example
  scripts/healthcheck.sh
```

构建并启动：

```bash
cp deploy/env/xfetch-social.env.example deploy/env/xfetch-social.env
# 编辑 deploy/env/xfetch-social.env，设置真实 XFECTH_TOKEN

docker compose -f deploy/docker/docker-compose.yml up -d --build
```

容器内会启动 Xvfb 和完整 Chromium；默认端口 80，`shm_size=512m`，`mem_limit=1200m`。

真实 `.env` 不提交到仓库。非 Docker 部署可使用 `deploy/systemd/xfetch-social.service` 作为备选。

## 已知边界

- 这是 HTML 抓取服务，不负责绕过登录、验证码或平台风控；调用方需要提供合法有效的 Cookie。
- 完整 Chromium 比 headless-shell 占用更多内存，部署时需限制并发和内存。
- 微信公众号认证主体等客户端内信息无法通过本服务获取；公众号账号搜索/认证主体不在支持范围内。
