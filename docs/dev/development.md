# 本地开发与测试

> 最近修改：2026-12-17

[![Go](https://img.shields.io/badge/Go-1.18%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![E2E](https://img.shields.io/badge/E2E-Go-00ADD8?logo=go&logoColor=white)](../../e2e/README.md)

本文面向修改代码的开发者。接口使用说明见 [API 文档](../api.md)，架构设计见 [架构文档](architecture.md)。

## 环境

- Go 1.18+
- 本机 Chromium，或通过 `chromium_path` 指定完整 Chromium
- Linux 下需要 Xvfb 运行有头模式；也可以直接使用 `deploy/compose.yml` 构建 Docker 镜像
- E2E 命令使用 Go，不需要 Python 环境

## 代码结构

```text
cmd/xfetch-social/        # 程序入口
internal/
  config/                 # YAML 配置加载与校验
  browser/                # Chromium 启动、incognito context/page、响应追踪
  session/                # session 池、并发限制、Cookie 注入
  action/                 # Action 校验与执行
  blocked/                # 通用风控页识别
  htmlmd/                 # HTML -> Markdown
  fetch/                  # 抓取用例编排
  httpapi/                # HTTP 路由、鉴权、metrics、status
deploy/                   # Docker Compose、Dockerfile、配置模板
docs/                     # 文档
e2e/                      # Go 版 E2E 烟测命令
```

## 常用命令

```bash
make lint     # go vet ./...
make test     # go test ./...
make build    # 生成 bin/xfetch-social
./bin/xfetch-social -config deploy/config/xfetch-social.yaml
```

## 单元测试

当前单元测试覆盖：

- 配置加载、默认值和代理配置校验；
- 请求参数校验、Header 白名单、SSRF 地址校验；
- Cookie header 解析、publicsuffix 父域推导、IP/localhost 处理；
- 风控标记识别，包括正常页面隐藏登录弹窗不误报；
- LRU session 淘汰、并发名额和空闲回收；
- HTTP 鉴权、错误响应、metrics 和 status；
- HTML → Markdown 转换。

## 浏览器联调

需要真实浏览器时，建议在带 Chromium/Xvfb 的 Docker 环境中进行，重点检查：

- `/healthz`、`/v1/scrape` 抓取公开页面 HTML / Markdown；
- `click`、`fill`、`press`、`wait_for_selector`、`wait_for_response`；
- `keep_session` 续操作和 `close_session`；
- 并发请求不超 `max_concurrency`；
- session 满且无空闲 session 时返回 `503 retryable`，不淘汰 active session；
- 超时预算覆盖导航 + actions + HTML 读取；
- 风控页返回 `403 blocked`。

## E2E 烟测

E2E 依赖真实网络和站点 Cookie，独立放在 `e2e/`，不会进入默认 `go test ./...`：

```bash
go run ./e2e \
  --base-url http://127.0.0.1 \
  --config deploy/config/xfetch-social.yaml \
  --weibo-cookie-file /path/to/weibo_cookie.txt \
  --xiaohongshu-cookie-file /path/to/xiaohongshu_cookie.txt \
  --maimai-cookie-file /path/to/maimai_cookie.txt
```

参数和用例说明见 [`e2e/README.md`](../../e2e/README.md)。

## 文档与监控服务

- `deploy/docs/Dockerfile` 用 Node 安装固定版本的 `@scalar/api-reference`，nginx 静态提供 Scalar API Reference，数据源是 `docs/openapi.yaml`；
- `deploy/gateway/nginx.conf` 统一暴露 80 端口：`/` 转发 xfetch-social，`/docs/` 转发 docs，`/monitor/` 转发 grafana；
- 在线 API 文档面向使用者；`README.md` 是使用者入口；`docs/dev/` 是开发者文档，不进入 `docs` 容器；
- `deploy/monitoring/` 同时维护 Prometheus 抓取模板和 Grafana provisioning / dashboard JSON；
- 修改接口时同步更新 `docs/openapi.yaml`、`docs/api.md` 和 README；
- 修改监控指标时同步更新 `docs/api.md` 和 Grafana dashboard。

## 修改约定

- 服务保持站点无关，不在 Go 代码里增加站点分支或站点选择器；
- 真实配置、token、Cookie、代理密码不提交到仓库；
- 修改接口时同步更新 `docs/api.md` 和 README；
- 修改部署配置时同步更新 `deploy/compose.yml`、README 和架构文档。
