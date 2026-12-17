# E2E 搜索烟测

[![Python](https://img.shields.io/badge/Python-3-3776AB?logo=python&logoColor=white)](https://www.python.org/)
[![API](https://img.shields.io/badge/API-%2Fv1%2Fscrape-blue)](../docs/dev/architecture.md#62-post-v1scrape)

这个目录放依赖真实 Chromium、真实网络和站点 Cookie 的端到端测试，不进入默认 `go test ./...`。

## 覆盖范围

`search_smoke.py` 通过已启动服务的 `POST /v1/scrape` 执行：

| 用例 | 页面 | Cookie |
|---|---|---|
| `bilibili-upuser` | `search.bilibili.com/upuser?keyword=AI客服` | 不需要 |
| `bilibili-all` | `search.bilibili.com/all?keyword=AI客服` | 不需要 |
| `weibo-user` | `s.weibo.com/user?q=AI客服` | 需要 |
| `weibo-weibo` | `s.weibo.com/weibo?q=AI客服` | 需要 |

脚本只依赖 Python 3 标准库，不打印 token、Cookie 和 HTML 正文。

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
python3 e2e/search_smoke.py \
  --base-url http://127.0.0.1 \
  --config deploy/config/xfetch-social.yaml \
  --weibo-cookie-file /path/to/weibo_cookie.txt
```

## 参数

| 参数 | 必填 | 说明 |
|---|---|---|
| `--base-url` | 否 | 服务地址，默认 `http://127.0.0.1:8080` |
| `--config` | 是 | 服务 YAML 配置，用于读取 Bearer token |
| `--weibo-cookie-file` | 否 | 一行微博 Cookie 文件；不传时跳过微博用例，只跑 B 站 |
| `--timeout-ms` | 否 | 传给 `/v1/scrape` 的超时时间，默认 `90000` |
| `--html-dir` | 否 | 保存返回的 HTML 到指定目录，便于排查解析或风控问题 |

退出码：全部通过为 `0`，有用例失败为 `1`。
