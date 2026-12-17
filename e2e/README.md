# E2E 搜索烟测

这个目录放依赖真实 Chromium、真实网络和站点 Cookie 的端到端测试，不进入默认 `go test ./...`。

## 搜索烟测

`search_smoke.py` 通过已启动服务的 `POST /v2/scrape` 验证：

- B 站用户搜索：`search.bilibili.com/upuser?keyword=AI客服`
- B 站综合搜索：`search.bilibili.com/all?keyword=AI客服`
- 微博用户搜索：`s.weibo.com/user?q=AI客服`
- 微博内容搜索：`s.weibo.com/weibo?q=AI客服`

脚本只依赖 Python 3 标准库，不会打印 token、Cookie 和 HTML 正文。

## 运行

先启动服务，例如 Docker 部署：

```bash
cp deploy/config/xfetch-social.yaml.example deploy/config/xfetch-social.yaml
# 编辑 deploy/config/xfetch-social.yaml，设置真实 token
docker compose -f deploy/docker/docker-compose.yml up -d --build
```

然后运行：

```bash
python3 e2e/search_smoke.py \
  --base-url http://127.0.0.1 \
  --config deploy/config/xfetch-social.yaml \
  --weibo-cookie-file /path/to/weibo_cookie.txt
```

说明：

- `--config` 用于读取 Bearer token，必填；
- `--weibo-cookie-file` 是包含一行微博 Cookie 头字符串的文件，可选；不传时跳过微博用例，只跑 B 站；
- `--html-dir /tmp/xfetch-e2e-html` 可保存每次返回的 HTML，便于排查解析或风控问题；
- 本地测试也可以把 `--base-url` 改成 `http://127.0.0.1:8081`。

退出码：全部通过为 `0`，有用例失败为 `1`。
