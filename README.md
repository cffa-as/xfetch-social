# xfetch-social

[![API 文档](https://img.shields.io/badge/API-接口文档-0A66C2)](docs/api.md)
[![Docker](https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white)](deploy/compose.yml)
[![Prometheus](https://img.shields.io/badge/Monitoring-Prometheus-E6522C?logo=prometheus&logoColor=white)](#监控)
[![Go](https://img.shields.io/badge/Go-1.18%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)

`xfetch-social` 是 xfetch 的社媒浏览器变体：调用方通过 HTTP 提交抓取请求，服务端用完整 Chromium 打开页面、按需注入 Cookie、执行页面动作，再返回 HTML 或 Markdown。当前主要适配小红书、B 站、微博等社媒页面。

- 使用者文档：本 README + [API 文档](docs/api.md)
- 开发者文档：`docs/dev/`（架构、测试、本地开发）
- 最近修改：2026-12-17

> **不在范围**
>
> 微信公众号账号搜索和认证主体获取需要微信客户端会话，普通网页 HTML 无法拿到，不属于本服务能力。

## 服务组成

仓库按三个功能模块部署：抓取、文档、监控。所有对外访问统一走 `gateway`（nginx）的 80 端口：

| 模块 | 容器服务 | 实现 | 默认地址 |
|---|---|---|---|
| 抓取 | `xfetch-social` | Go + Chromium + Xvfb | `http://<host>/` |
| 文档 | `docs` | OpenAPI + Scalar API Reference + nginx | `http://<host>/docs/` |
| 监控 | `grafana` | Grafana 面板 | `http://<host>/monitor/` |
| 监控 | `prometheus` | Prometheus 指标后端 | 仅 Compose 内部网络 `prometheus:9090` |
| 入口 | `gateway` | nginx 反向代理 | `http://<host>/` |

```mermaid
flowchart LR
    Caller[调用方] -->|POST /v1/scrape| XF[xfetch-social]
    XF --> Chromium[Chromium<br/>incognito context]
    Chromium --> Site[目标站点]
    Prom[prometheus] -->|内部抓取指标| XF
    Grafana[grafana] --> Prom
    Ops[运维] -->|/monitor/| Gateway[gateway<br/>nginx]
    Gateway --> Grafana
    Gateway --> Docs[docs<br/>Scalar]
    Gateway --> XF
    Docs --> Reader[浏览器]
```

## 核心能力

- **完整浏览器环境**：Go 单二进制 + `go-rod/rod` 通过 CDP 控制完整 Chromium；Linux 上用 Xvfb 运行有头模式。
- **三态取页模式**：`fetch_mode` 默认 `auto`，先尝试免浏览器 HTTP 拉取，遇空壳、拦截或网络层失败时自动升级 Chromium；也可显式指定 `browser` 或 `http`。
- **页面动作**：支持 `click`、`fill`、`press`、`scroll`、`wait_for_selector`、`wait_for_response`，支持动作级 `timeout_ms`。
- **请求级 Cookie**：按可注册父域注入，适配跨子域登录态；Cookie 只存在当前浏览器 context。
- **会话复用**：通过 `keep_session` / `session_id` / `close_session` 在多个请求之间复用同一页面。
- **风控页识别**：识别常见登录墙、验证码和访问频繁提示，返回 `403 blocked`。
- **代理支持**：YAML 配置出站代理，支持用户名密码认证和绕过列表。
- **可观测**：结构化 JSON 日志、Grafana 监控面板和内部 Prometheus 指标。
- **站点无关**：站点 URL、Cookie、动作和解析都由调用方提供，服务内不写站点分支。

## 快速开始

### Docker Compose（推荐）

前置条件：Docker 和 Docker Compose。

```bash
# 1. 准备配置文件
cp deploy/config/xfetch-social.yaml.example deploy/config/xfetch-social.yaml
cp deploy/monitoring/prometheus.yml.example deploy/monitoring/prometheus.yml
cp deploy/monitoring/grafana.ini.example deploy/monitoring/grafana.ini

# 2. 编辑配置
#    xfetch-social.yaml -> token
#    prometheus.yml -> authorization.credentials（与 token 一致）
#    grafana.ini -> admin_password

# 3. 构建并启动
docker compose -f deploy/compose.yml up -d --build
```

启动后访问：

- API 服务：`http://<host>/`
- 在线 API 文档（Scalar）：`http://<host>/docs/`
- 监控面板（Grafana）：`http://<host>/monitor/`

> **提示**
>
> `deploy/config/xfetch-social.yaml`、`deploy/monitoring/prometheus.yml`、`deploy/monitoring/grafana.ini` 已加入 `.gitignore` / `.dockerignore`，真实 token、代理密码和管理员密码不会提交到仓库，也不会进入镜像构建上下文。

### 第一个请求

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

## API 摘要

完整字段、动作语义、响应结构和错误码见 [docs/api.md](docs/api.md) 和 [docs/openapi.yaml](docs/openapi.yaml)；Docker 部署后可在 `http://<host>/docs/` 查看 Scalar 交互式 API 文档。

| 方法 | 路径 | 鉴权 | 用途 |
|---|---|---|---|
| `POST` | `/v1/scrape` | 是 | 页面抓取与会话操作 |

请求头需要：

```http
Authorization: Bearer <config.token>
```

`POST /v1/scrape` 主要字段：

| 字段 | 说明 |
|---|---|
| `url` | 目标页面，与 `session_id` 互斥 |
| `format` | `html`、`markdown` 或 `raw`（默认 `markdown`；`raw` 原样返回响应体到 `body` 字段） |
| `cookie` | 可选，Cookie 请求头字符串 |
| `headers` | 可选，受控的通用请求头；禁止 `Cookie`、`Host`、传输层头、代理转发头，详见 API 文档 |
| `actions` | 可选，页面动作列表 |
| `keep_session` | 保留 session，响应返回 `session_id` |
| `session_id` | 复用已有 session |
| `close_session` | 关闭 session，需带 `session_id` |
| `timeout_ms` | 整个请求的总超时预算，默认 `60000`，范围 `1000`–`300000` |
| `wait_ms` | 导航和页面动作完成后、读取内容前额外等待，默认 `0`，范围 `0`–`30000` |
| `fetch_mode` | 取页模式，`auto`（默认）、`browser`、`http`。`auto` 先 HTTP，失败或空壳时升级浏览器；`http` 不启动 Chromium，不支持 actions/wait_ms/session |

## 配置

服务通过启动参数 `-config <path>` 读取 YAML 配置，不使用环境变量。模板见 [`deploy/config/xfetch-social.yaml.example`](deploy/config/xfetch-social.yaml.example)。

```yaml
token: change-me
bind: ":8080"
max_sessions: 2
max_concurrency: 2
session_idle_seconds: 300
chromium_path: /usr/bin/chromium
user_agent: "Mozilla/5.0 ... Chrome/131.0.0.0 Safari/537.36"
timezone: "Asia/Shanghai"

# 可选：出站代理；server 为空表示直连
proxy:
  server: ""
  username: ""
  password: ""
  bypass: ""
```

基础配置：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `token` | 无 | Bearer token，必填 |
| `bind` | `:80` | HTTP 监听地址；Docker 内示例为 `:8080` |
| `max_sessions` | `2` | 最大保留会话数 |
| `max_concurrency` | `2` | 最大并发抓取数 |
| `session_idle_seconds` | `300` | 会话空闲回收时间 |
| `chromium_path` | 自动查找 | 完整 Chromium 可执行文件路径 |
| `user_agent` | 桌面 Chrome UA | 默认 User-Agent |
| `timezone` | `Asia/Shanghai` | 浏览器时区 |

代理配置：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `proxy.server` | 空 | 出站代理地址，如 `http://host:port` 或 `socks5://host:port` |
| `proxy.username` | 空 | 代理认证用户名 |
| `proxy.password` | 空 | 代理认证密码 |
| `proxy.bypass` | 空 | Chromium 代理绕过列表 |

## 监控

监控是独立前端页面，不属于使用者 API 文档：

- **Grafana 面板**：`http://<host>/monitor/`
- `grafana` 已预置 Prometheus 数据源和 `xfetch-social 监控` 面板，登录账号密码来自 `deploy/monitoring/grafana.ini`
- 面板包含：处理中请求、并发占用、当前 session、5 分钟错误数、HTTP 请求速率、抓取成功/错误速率、P95 耗时、session/并发趋势、错误码分布
- `prometheus` 在 Compose 内部网络带 Bearer token 抓取指标，不对外暴露
- 内部监控接口不面向使用者提供文档

面板每 5 秒刷新，Prometheus 每 15 秒抓取一次。

## 部署文件

```text
deploy/
  compose.yml               # xfetch-social、docs、prometheus、grafana、gateway
  gateway/                  # nginx 反向代理，统一暴露 80 端口
  xfetch/                   # xfetch-social 镜像和启动脚本
  docs/                     # Scalar 静态 API 文档前端
  monitoring/               # Prometheus 配置、Grafana provisioning 和 dashboard
  config/                   # xfetch-social YAML 模板
  scripts/                  # 健康检查脚本
```

| 服务 | 端口映射 | 关键配置 |
|---|---|---|
| `gateway` | `80:80` | nginx 统一入口：`/` → xfetch-social，`/docs/` → docs，`/monitor/` → grafana |
| `xfetch-social` | 仅内部 `8080` | 挂载 `deploy/config/xfetch-social.yaml` 到 `/app/config.yaml`；`shm_size=512m`、`mem_limit=1g` |
| `docs` | 仅内部 `80` | 构建 Scalar API Reference，渲染 `docs/openapi.yaml` |
| `prometheus` | 仅内部 `9090` | 挂载 `deploy/monitoring/prometheus.yml`；数据保存在 `prometheus-data` volume |
| `grafana` | 仅内部 `3000` | 挂载 `deploy/monitoring/grafana.ini`、数据源/面板 provisioning 和 dashboard；数据保存在 `grafana-data` volume |

## 文档导航

| 文档 | 面向 | 内容 |
|---|---|---|
| [docs/openapi.yaml](docs/openapi.yaml) | 使用者 | OpenAPI 3.1 契约，在线 API 文档的数据源 |
| [docs/api.md](docs/api.md) | 使用者 | Markdown 版 API 参考：请求、响应、动作、session、错误码 |
| [docs/dev/architecture.md](docs/dev/architecture.md) | 开发者 | 架构设计、运行模型、内部流程、部署与回滚 |
| [docs/dev/development.md](docs/dev/development.md) | 开发者 | 本地开发、单元测试、E2E 测试 |
| [e2e/README.md](e2e/README.md) | 开发者 | Go 版适配平台、企业官网与取页模式 E2E 烟测 |

## 边界与回滚

- 不负责绕过登录、验证码或平台风控；需要登录态的页面由调用方按需提供合法 Cookie。
- 只提取主 frame，不合并 iframe 内容；新 Tab/弹窗不自动切换。
- 完整 Chromium 比 headless-shell 占更多内存，部署时需限制并发和内存。
- 旧 Python 实现已从仓库移除；如线上仍运行旧 Python 镜像，切换 Go 版后可在观察期内通过旧镜像 tag 回滚，旧代码可在 git 历史中查看。
