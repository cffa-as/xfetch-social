# E2E 烟测

> 最近修改：2026-12-17

[![Go](https://img.shields.io/badge/Go-1.18%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![API](https://img.shields.io/badge/API-%2Fv1%2Fscrape-blue)](../docs/dev/architecture.md#62-post-v1scrape)

这个目录放依赖真实 Chromium、真实网络和站点 Cookie 的端到端测试，不进入默认 `go test ./...`。

## 覆盖范围

`go run ./e2e` 通过已启动服务的 `POST /v1/scrape` 执行：

| 用例 | 页面 / 场景 | 取页模式 | Cookie |
|---|---|---|---|
| `bilibili-upuser` | `search.bilibili.com/upuser?keyword=AI客服` | `browser` | 不需要 |
| `bilibili-all-auto` | `search.bilibili.com/all?keyword=AI客服`，带 `wait_ms` | `auto`（应选择浏览器） | 不需要 |
| `weibo-user` | `s.weibo.com/user?q=AI客服` | `browser` | 需要 |
| `weibo-weibo` | `s.weibo.com/weibo?q=AI客服` | `browser` | 需要 |
| `xiaohongshu-search` | 小红书搜索页，click `#user` + wait `.user-list-item` | `browser` | 需要 |
| `maimai-feed-http` | 脉脉 feed 搜索，校验 `share_data` 和 `company` 字段 | `http` | 需要 |
| `company-example-http` | `example.com` HTML | `http` | 不需要 |
| `company-example-auto` | `example.com` Markdown，默认 `fetch_mode=auto` | `auto`（应使用 HTTP） | 不需要 |
| `company-anthropic-pricing-auto` | `anthropic.com/pricing` 重定向到最终价格页 | `auto`（应使用 HTTP） | 不需要 |
| `company-apple-browser` | `www.apple.com.cn` 首页 | `browser` | 不需要 |

命令只依赖 Go 标准库，不打印 token、Cookie 和 HTML 正文。

## 运行

先启动服务：

```bash
cp deploy/config/xfetch-social.yaml.example deploy/config/xfetch-social.yaml
cp deploy/monitoring/prometheus.yml.example deploy/monitoring/prometheus.yml
# 编辑两个文件，设置同一个真实 token

docker compose -f deploy/compose.yml up -d --build
```

执行烟测：

```bash
go run ./e2e \
  --base-url http://127.0.0.1 \
  --config deploy/config/xfetch-social.yaml \
  --weibo-cookie-file /path/to/weibo_cookie.txt \
  --xiaohongshu-cookie-file /path/to/xiaohongshu_cookie.txt \
  --maimai-cookie-file /path/to/maimai_cookie.txt
```

未提供 Cookie 文件时，对应平台用例会标记 `[SKIP]`，其余用例照常执行。脉脉用例使用 `fetch_mode=http` 抓 SSR HTML，因为浏览器模式下脉脉接口/前端风控容易失败。

## 参数

| 参数 | 必填 | 说明 |
|---|---|---|
| `--base-url` | 否 | 服务地址，默认 `http://127.0.0.1:8080` |
| `--config` | 是 | 服务 YAML 配置，用于读取 Bearer token |
| `--weibo-cookie-file` | 否 | 一行微博 Cookie 文件；不传时跳过微博用例 |
| `--xiaohongshu-cookie-file` | 否 | 一行小红书 Cookie 文件；不传时跳过小红书用例 |
| `--maimai-cookie-file` | 否 | 一行脉脉 Cookie 文件；不传时跳过脉脉用例 |
| `--timeout-ms` | 否 | 传给 `/v1/scrape` 的超时时间，默认 `90000` |
| `--output-dir` | 否 | 保存返回的 HTML / Markdown 到指定目录，便于排查解析或风控问题 |

退出码：全部通过为 `0`，有用例失败为 `1`。
