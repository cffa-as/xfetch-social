#!/usr/bin/env python3
"""端到端搜索页 smoke test：通过 /v1/scrape 验证 B 站和微博搜索功能。

只依赖 Python 3 标准库。服务需要已经启动，并且运行环境里有完整 Chromium/Xvfb。
"""

import argparse
import json
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Optional

KEYWORD = "AI客服"


def read_token_from_config(path: Path) -> str:
    text = path.read_text(encoding="utf-8")
    match = re.search(r"^token\s*:\s*(.+?)\s*$", text, re.M)
    if not match:
        raise RuntimeError(f"token not found in config: {path}")
    token = match.group(1).strip().strip("'\"")
    if not token:
        raise RuntimeError(f"token is empty in config: {path}")
    return token


def read_cookie_file(path: Path) -> str:
    cookie = path.read_text(encoding="utf-8").strip()
    if not cookie:
        raise RuntimeError(f"cookie file is empty: {path}")
    return cookie


def scrape(base_url: str, token: str, payload: dict, timeout_s: float) -> dict:
    url = base_url.rstrip("/") + "/v1/scrape"
    req = urllib.request.Request(
        url,
        data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
        headers={
            "Authorization": f"Bearer {token}",
            "Content-Type": "application/json",
        },
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout_s) as resp:
            body = resp.read().decode("utf-8")
            data = json.loads(body)
    except urllib.error.HTTPError as exc:
        body = exc.read().decode("utf-8", "replace")
        try:
            data = json.loads(body)
            err = data.get("error") or {}
            raise RuntimeError(
                f"HTTP {exc.code}: {err.get('code', 'unknown')}: {err.get('message', body[:200])}"
            )
        except json.JSONDecodeError:
            raise RuntimeError(f"HTTP {exc.code}: {body[:200]}")
    if not isinstance(data, dict):
        raise RuntimeError("response is not a JSON object")
    if not data.get("success"):
        err = data.get("error") or {}
        raise RuntimeError(
            f"scrape failed: {err.get('code', 'unknown')}: {err.get('message', '')}"
        )
    return data


def strip_tags(text: str) -> str:
    return re.sub(r"\s+", " ", re.sub(r"<[^>]+>", "", text)).strip()


def check_basic(keyword: str, html: str, min_len: int) -> None:
    if len(html) < min_len:
        raise RuntimeError(f"html too short: {len(html)} < {min_len}")
    if keyword not in html:
        raise RuntimeError(f"keyword {keyword!r} not found in html")


def check_bili_upuser(keyword: str, html: str) -> str:
    check_basic(keyword, html, 10000)
    users = set(re.findall(r"space\.bilibili\.com/(\d+)", html))
    if len(users) < 5:
        raise RuntimeError(f"expected >=5 bilibili users, got {len(users)}")
    return f"users={len(users)}"


def check_bili_all(keyword: str, html: str) -> str:
    check_basic(keyword, html, 10000)
    videos = set(re.findall(r"www\.bilibili\.com/video/(BV[0-9A-Za-z]+)", html))
    if len(videos) < 5:
        raise RuntimeError(f"expected >=5 bilibili videos, got {len(videos)}")
    return f"videos={len(videos)}"


def check_weibo_user(keyword: str, html: str) -> str:
    check_basic(keyword, html, 10000)
    names = re.findall(r'<a[^>]+class="[^"]*\bname\b[^"]*"[^>]*>(.*?)</a>', html, re.S)
    names = [strip_tags(n) for n in names if strip_tags(n)]
    if len(names) < 5:
        raise RuntimeError(f"expected >=5 weibo users, got {len(names)}")
    return f"users={len(names)}"


def check_weibo_weibo(keyword: str, html: str) -> str:
    check_basic(keyword, html, 10000)
    cards = len(re.findall(r'class="[^"]*card-wrap', html))
    if cards < 5:
        raise RuntimeError(f"expected >=5 weibo cards, got {cards}")
    return f"cards={cards}"


def build_cases(cookie: Optional[str], timeout_ms: int):
    kw = urllib.parse.quote(KEYWORD)
    cases = [
        (
            "bilibili-upuser",
            {
                "url": f"https://search.bilibili.com/upuser?keyword={kw}",
                "format": "html",
                "timeout_ms": timeout_ms,
            },
            check_bili_upuser,
        ),
        (
            "bilibili-all",
            {
                "url": f"https://search.bilibili.com/all?keyword={kw}",
                "format": "html",
                "timeout_ms": timeout_ms,
            },
            check_bili_all,
        ),
    ]
    if cookie:
        cases.extend(
            [
                (
                    "weibo-user",
                    {
                        "url": f"https://s.weibo.com/user?q={kw}",
                        "format": "html",
                        "cookie": cookie,
                        "timeout_ms": timeout_ms,
                    },
                    check_weibo_user,
                ),
                (
                    "weibo-weibo",
                    {
                        "url": f"https://s.weibo.com/weibo?q={kw}",
                        "format": "html",
                        "cookie": cookie,
                        "timeout_ms": timeout_ms,
                    },
                    check_weibo_weibo,
                ),
            ]
        )
    return cases


def main() -> int:
    parser = argparse.ArgumentParser(description="xfetch-social 搜索页 E2E smoke test")
    parser.add_argument(
        "--base-url",
        default="http://127.0.0.1:8080",
        help="xfetch-social service address (default: http://127.0.0.1:8080)",
    )
    parser.add_argument(
        "--config",
        required=True,
        help="service YAML config; used to read Bearer token",
    )
    parser.add_argument(
        "--weibo-cookie-file",
        help="optional file containing the Weibo Cookie header; without it Weibo cases are skipped",
    )
    parser.add_argument(
        "--timeout-ms",
        type=int,
        default=90000,
        help="per-request timeout_ms passed to /v1/scrape (default: 90000)",
    )
    parser.add_argument(
        "--html-dir",
        help="optional directory to save returned HTML for debugging",
    )
    args = parser.parse_args()

    token = read_token_from_config(Path(args.config))
    cookie = read_cookie_file(Path(args.weibo_cookie_file)) if args.weibo_cookie_file else None
    if not cookie:
        print("[SKIP] weibo-user: --weibo-cookie-file not provided")
        print("[SKIP] weibo-weibo: --weibo-cookie-file not provided")

    html_dir = Path(args.html_dir) if args.html_dir else None
    if html_dir:
        html_dir.mkdir(parents=True, exist_ok=True)

    cases = build_cases(cookie, args.timeout_ms)
    passed = failed = 0
    http_timeout = max(120.0, args.timeout_ms / 1000.0 + 30.0)

    for name, payload, checker in cases:
        started = time.time()
        try:
            data = scrape(args.base_url, token, payload, http_timeout)
            html = data.get("html") or ""
            detail = checker(KEYWORD, html)
            if html_dir:
                (html_dir / f"{name}.html").write_text(html, encoding="utf-8")
            elapsed = time.time() - started
            print(f"[PASS] {name}: status={data.get('status')} html={len(html)} {detail} ({elapsed:.1f}s)")
            passed += 1
        except Exception as exc:  # noqa: BLE001 - report all E2E failures uniformly
            elapsed = time.time() - started
            print(f"[FAIL] {name}: {exc} ({elapsed:.1f}s)")
            failed += 1

    print(f"summary: passed={passed} failed={failed} skipped={2 if not cookie else 0}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
