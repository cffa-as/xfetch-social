# xfetch-social

xfetch 的社媒浏览器变体，面向需要完整浏览器环境和页面动作的站点 HTML 抓取。

当前主要适配小红书、B 站、微博等社媒页面。

> 不覆盖微信公众号账号搜索和认证主体获取：这些信息需要微信客户端会话，无法通过普通网页 HTML 获取。

## 特点

- Go 单二进制实现，使用 `go-rod/rod` 通过 CDP 控制 Chromium
- 对外提供 `/v2/scrape` 和 `/healthz`
- 使用完整 Chromium，通过 Xvfb 在 Linux 上运行有头模式
- 启动参数包含 `--disable-blink-features=AutomationControlled`
- 统一时区 `Asia/Shanghai`、语言 `zh-CN` 和视口
- 支持请求级 Cookie 注入，Cookie 按父域设置，适配跨子域登录态
- 支持基础风控/验证码页面识别
- 支持浏览器会话复用、简单的空闲回收和全局并发控制
- 服务保持站点无关：站点 URL、Cookie、动作和解析都由调用方配置提供

## 项目结构

```text
cmd/xfetch-social/        # 程序入口：读取 -config 并启动服务
internal/config/          # YAML 配置加载与校验
internal/browser/         # Chromium 启动、incognito context/page、响应追踪
internal/session/         # session 池、LRU 淘汰、空闲回收、并发限制、Cookie 注入
internal/action/          # Action 校验与执行
internal/blocked/         # 通用风控/登录/验证码页识别
internal/htmlmd/          # HTML -> Markdown
internal/fetch/           # 抓取用例编排
internal/transport/httpapi/ # HTTP 路由、鉴权、JSON DTO、错误映射
deploy/                   # Docker、配置模板、健康检查脚本
docs/                     # 架构文档
```

## API

### `GET /healthz`

返回服务状态、当前会话数和最大会话数。

### `POST /v2/scrape`

请求头：

```http
Authorization: Bearer <config.token>
Content-Type: application/json
```

请求体主要字段：

| 字段 | 说明 |
| --- | --- |
| `url` | 要抓取的页面地址 |
| `format` | `html` 或 `markdown`（默认 `markdown`） |
| `cookie` | 可选，Cookie 字符串；按父域注入 |
| `headers` | 可选，仅允许 `If-None-Match` / `If-Modified-Since` |
| `actions` | 可选，页面动作列表：`click` / `scroll` / `fill_page` / `enter` / `wait` |
| `keep_session` | 是否保留浏览器会话，返回 `session_id` |
| `session_id` | 复用已有会话时传入，与 `url` 互斥 |
| `close_session` | 关闭已有会话，需带 `session_id` |
| `timeout_ms` | 整个请求的总超时预算，默认 `60000`，范围 `1000`–`300000` |

>`/v2/scrape` 的对外契约保持兼容，迁移自 `xfetch-lite`。

### `GET /metrics`

需要与 `/v2/scrape` 相同的 Bearer token，返回 Prometheus 文本格式指标：

- `xfetch_inflight_requests`：当前处理中的 `/v2/scrape` 请求数
- `xfetch_sessions` / `xfetch_max_sessions`：当前会话数和上限
- `xfetch_concurrency_in_use` / `xfetch_max_concurrency`：当前并发占用和上限
- `xfetch_scrape_success_total` / `xfetch_scrape_errors_total{code=...}`：抓取成功和错误数
- `xfetch_http_requests_total{method,path,status}`：HTTP 请求数
- `xfetch_http_request_duration_seconds`：HTTP 请求耗时直方图

```bash
curl -H "Authorization: Bearer <config.token>" http://127.0.0.1/metrics
```

### `GET /status`

需要 Bearer token，返回当前正在处理的请求和会话/并发状态：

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

```bash
curl -H "Authorization: Bearer <config.token>" http://127.0.0.1/status
```

## 配置

服务启动时通过 `-config <path>` 读取 YAML 配置文件，不使用环境变量。YAML 示例见 `deploy/config/xfetch-social.yaml.example`：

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
| --- | --- | --- |
| `token` | 无 | Bearer token，必填 |
| `bind` | `:80` | HTTP 监听地址，Docker 镜像示例为 `:8080` |
| `max_sessions` | `2` | 最大保留会话数 |
| `max_concurrency` | `2` | 页面抓取并发上限 |
| `session_idle_seconds` | `300` | 会话空闲回收时间 |
| `chromium_path` | 自动查找 | 完整 Chromium 可执行文件路径 |
| `user_agent` | 桌面 Chrome UA | 默认 User-Agent |
| `timezone` | `Asia/Shanghai` | 浏览器时区 |
| `proxy.server` | 空 | 可选，出站代理地址，如 `http://host:port` 或 `socks5://host:port`；为空直连 |
| `proxy.username` | 空 | 可选，代理认证用户名 |
| `proxy.password` | 空 | 可选，代理认证密码 |
| `proxy.bypass` | 空 | 可选，Chromium 代理绕过列表 |

真实配置文件不提交到仓库。

## 本地开发

需要 Go 1.18+ 和本机 Chromium（或通过 `chromium_path` 指定）：

```bash
make lint
make test
make build
./bin/xfetch-social -config deploy/config/xfetch-social.yaml
```

测试覆盖配置、请求校验、Cookie 父域推导、风控识别、session 淘汰和 HTTP 鉴权/错误响应；浏览器抓取链路需要在带 Chromium/Xvfb 的 Docker 环境中做 smoke test。

真实站点的搜索功能端到端烟测放在独立目录 [`e2e/`](e2e/README.md)，使用 Python 3 标准库脚本调用已启动服务的 `/v2/scrape`，覆盖 B 站用户/综合搜索和微博用户/内容搜索。

## 部署

推荐使用 Docker。部署文件在 `deploy/` 目录，与 `cmd/`、`internal/` 代码目录分离：

```text
deploy/
  docker/
    Dockerfile              # xfetch-social 镜像
    docker-compose.yml      # 三个服务：xfetch-social、docs、monitoring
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

compose 包含三个服务：

| 服务 | 默认访问地址 | 说明 |
|---|---|---|
| `xfetch-social` | `http://<host>/` | 抓取服务，容器内监听 `8080`，宿主映射 `80` |
| `docs` | `http://<host>:8081/` | 用 MkDocs 构建的 README + 架构文档 |
| `monitoring` | `http://<host>:9090/` | Prometheus，抓取 `xfetch-social:8080/metrics` 并提供查询界面 |

构建并启动：

```bash
cp deploy/config/xfetch-social.yaml.example deploy/config/xfetch-social.yaml
cp deploy/monitoring/prometheus.yml.example deploy/monitoring/prometheus.yml
# 编辑两个文件，把 token 改成同一个真实值

docker compose -f deploy/docker/docker-compose.yml up -d --build
```

`xfetch-social` 容器内会启动 Xvfb 和完整 Chromium；宿主端口 80，`shm_size=512m`，`mem_limit=1200m`。Prometheus 数据保存在 `prometheus-data` volume 中；它的查询界面可用于查看 `xfetch_inflight_requests` 等指标，当前任务明细仍通过 `/status` 接口查看。

## 回滚说明

旧版 Python 实现已从仓库移除；如线上仍运行旧 Python 镜像，切换 Go 版后可在观察期内通过旧镜像 tag 回滚，旧代码可在 git 历史中查看。

## 已知边界

- 这是 HTML 抓取服务，不负责绕过登录、验证码或平台风控；需要登录态的页面由调用方按需提供合法有效的 Cookie。
- 完整 Chromium 比 headless-shell 占用更多内存，部署时需限制并发和内存。
- 微信公众号认证主体等客户端内信息无法通过本服务获取；公众号账号搜索/认证主体不在支持范围内。
