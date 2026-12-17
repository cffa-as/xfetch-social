#!/usr/bin/env python3
"""端到端烟测：通过 /v1/scrape 验证适配平台、通用企业官网和三种取页模式。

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
from typing import Callable, Optional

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


def require(cond: bool, message: str) -> None:
    if not cond:
        raise RuntimeError(message)


def check_status(data: dict, expected: int = 200) -> None:
    require(data.get("status") == expected, f"expected status {expected}, got {data.get('status')}")


def check_mode(data: dict, expected: str) -> None:
    got = data.get("used_mode")
    require(got == expected, f"expected used_mode={expected!r}, got {got!r}")


def html_of(data: dict) -> str:
    return data.get("html") or ""


def markdown_of(data: dict) -> str:
    return data.get("markdown") or ""


def check_basic(keyword: str, html: str, min_len: int) -> None:
    require(len(html) >= min_len, f"html too short: {len(html)} < {min_len}")
    require(keyword in html, f"keyword {keyword!r} not found in html")


# 适配平台检查


def check_bili_upuser(keyword: str, data: dict) -> str:
    check_status(data)
    check_mode(data, "browser")
    html = html_of(data)
    check_basic(keyword, html, 10000)
    users = set(re.findall(r"space\.bilibili\.com/(\d+)", html))
    require(len(users) >= 5, f"expected >=5 bilibili users, got {len(users)}")
    return f"users={len(users)}"


def check_bili_all(keyword: str, data: dict) -> str:
    check_status(data)
    check_mode(data, "browser")
    html = html_of(data)
    check_basic(keyword, html, 10000)
    videos = set(re.findall(r"www\.bilibili\.com/video/(BV[0-9A-Za-z]+)", html))
    require(len(videos) >= 5, f"expected >=5 bilibili videos, got {len(videos)}")
    return f"videos={len(videos)}"


def check_weibo_user(keyword: str, data: dict) -> str:
    check_status(data)
    check_mode(data, "browser")
    html = html_of(data)
    check_basic(keyword, html, 10000)
    names = re.findall(r'<a[^>]+class="[^"]*\bname\b[^"]*"[^>]*>(.*?)</a>', html, re.S)
    names = [strip_tags(n) for n in names if strip_tags(n)]
    require(len(names) >= 5, f"expected >=5 weibo users, got {len(names)}")
    return f"users={len(names)}"


def check_weibo_weibo(keyword: str, data: dict) -> str:
    check_status(data)
    check_mode(data, "browser")
    html = html_of(data)
    check_basic(keyword, html, 10000)
    cards = len(re.findall(r'class="[^"]*card-wrap', html))
    require(cards >= 5, f"expected >=5 weibo cards, got {cards}")
    return f"cards={cards}"


def check_xiaohongshu_search(keyword: str, data: dict) -> str:
    check_status(data)
    check_mode(data, "browser")
    html = html_of(data)
    check_basic(keyword, html, 10000)
    users = set(re.findall(r"xiaohongshu\.com/user/profile/([0-9a-zA-Z]+)", html))
    require(len(users) >= 3, f"expected >=3 xiaohongshu users, got {len(users)}")
    return f"users={len(users)}"


# 通用企业官网检查


def check_example_html(data: dict) -> str:
    check_status(data)
    check_mode(data, "http")
    html = html_of(data)
    check_basic("Example Domain", html, 300)
    return f"html={len(html)}"


def check_example_markdown(data: dict) -> str:
    check_status(data)
    check_mode(data, "http")
    md = markdown_of(data)
    require("Example Domain" in md, "Example Domain not found in markdown")
    require(len(md) >= 100, f"markdown too short: {len(md)}")
    return f"markdown={len(md)}"


def check_anthropic_pricing(data: dict) -> str:
    check_status(data)
    check_mode(data, "http")
    html = html_of(data)
    require(len(html) >= 10000, f"html too short: {len(html)}")
    require("Claude" in html or "Anthropic" in html, "Claude/Anthropic not found in html")
    final_url = data.get("final_url") or ""
    require(final_url.endswith("/pricing") or "/pricing?" in final_url, f"unexpected final_url: {final_url}")
    return f"html={len(html)} final_url={final_url}"


def check_apple_browser(data: dict) -> str:
    check_status(data)
    check_mode(data, "browser")
    html = html_of(data)
    require(len(html) >= 50000, f"html too short: {len(html)}")
    require("Apple" in html or "苹果" in html, "Apple/苹果 not found in html")
    return f"html={len(html)}"


Checker = Callable[[str, dict], str]


def build_cases(
    weibo_cookie: Optional[str],
    xiaohongshu_cookie: Optional[str],
    timeout_ms: int,
) -> tuple[list[tuple[str, dict, Checker]], list[str]]:
    kw = urllib.parse.quote(KEYWORD)
    cases: list[tuple[str, dict, Checker]] = [
        (
            "bilibili-upuser",
            {
                "url": f"https://search.bilibili.com/upuser?keyword={kw}",
                "format": "html",
                "mode": "browser",
                "timeout_ms": timeout_ms,
            },
            check_bili_upuser,
        ),
        (
            "bilibili-all-auto",
            {
                "url": f"https://search.bilibili.com/all?keyword={kw}",
                "format": "html",
                "mode": "auto",
                "wait_ms": 1000,
                "timeout_ms": timeout_ms,
            },
            check_bili_all,
        ),
    ]
    skipped: list[str] = []

    if weibo_cookie:
        cases.extend(
            [
                (
                    "weibo-user",
                    {
                        "url": f"https://s.weibo.com/user?q={kw}",
                        "format": "html",
                        "mode": "browser",
                        "cookie": weibo_cookie,
                        "timeout_ms": timeout_ms,
                    },
                    check_weibo_user,
                ),
                (
                    "weibo-weibo",
                    {
                        "url": f"https://s.weibo.com/weibo?q={kw}",
                        "format": "html",
                        "mode": "browser",
                        "cookie": weibo_cookie,
                        "timeout_ms": timeout_ms,
                    },
                    check_weibo_weibo,
                ),
            ]
        )
    else:
        skipped.extend(["weibo-user", "weibo-weibo"])

    if xiaohongshu_cookie:
        cases.append(
            (
                "xiaohongshu-search",
                {
                    "url": f"https://www.xiaohongshu.com/search_result?keyword={kw}",
                    "format": "html",
                    "mode": "browser",
                    "cookie": xiaohongshu_cookie,
                    "actions": [
                        {"type": "click", "selector": "#user"},
                        {"type": "wait", "wait_for": "selector", "selector": ".user-list-item"},
                    ],
                    "timeout_ms": timeout_ms,
                },
                check_xiaohongshu_search,
            )
        )
    else:
        skipped.append("xiaohongshu-search")

    cases.extend(
        [
            (
                "company-example-http",
                {
                    "url": "https://example.com",
                    "format": "html",
                    "mode": "http",
                    "timeout_ms": timeout_ms,
                },
                lambda keyword, data: check_example_html(data),
            ),
            (
                "company-example-auto",
                {
                    "url": "https://example.com",
                    "format": "markdown",
                    "timeout_ms": timeout_ms,
                },
                lambda keyword, data: check_example_markdown(data),
            ),
            (
                "company-anthropic-pricing-auto",
                {
                    "url": "https://anthropic.com/pricing",
                    "format": "html",
                    "mode": "auto",
                    "timeout_ms": timeout_ms,
                },
                lambda keyword, data: check_anthropic_pricing(data),
            ),
            (
                "company-apple-browser",
                {
                    "url": "https://www.apple.com.cn/",
                    "format": "html",
                    "mode": "browser",
                    "timeout_ms": timeout_ms,
                },
                lambda keyword, data: check_apple_browser(data),
            ),
        ]
    )
    return cases, skipped


def main() -> int:
    parser = argparse.ArgumentParser(description="xfetch-social 端到端烟测")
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
        "--xiaohongshu-cookie-file",
        help="optional file containing the Xiaohongshu Cookie header; without it Xiaohongshu case is skipped",
    )
    parser.add_argument(
        "--timeout-ms",
        type=int,
        default=90000,
        help="per-request timeout_ms passed to /v1/scrape (default: 90000)",
    )
    parser.add_argument(
        "--output-dir",
        help="optional directory to save returned HTML/Markdown for debugging",
    )
    args = parser.parse_args()

    token = read_token_from_config(Path(args.config))
    weibo_cookie = (
        read_cookie_file(Path(args.weibo_cookie_file)) if args.weibo_cookie_file else None
    )
    xiaohongshu_cookie = (
        read_cookie_file(Path(args.xiaohongshu_cookie_file))
        if args.xiaohongshu_cookie_file
        else None
    )

    output_dir = Path(args.output_dir) if args.output_dir else None
    if output_dir:
        output_dir.mkdir(parents=True, exist_ok=True)

    cases, skipped = build_cases(weibo_cookie, xiaohongshu_cookie, args.timeout_ms)
    for name in skipped:
        reason = "--weibo-cookie-file" if name.startswith("weibo-") else "--xiaohongshu-cookie-file"
        print(f"[SKIP] {name}: {reason} not provided")

    passed = failed = 0
    http_timeout = max(120.0, args.timeout_ms / 1000.0 + 30.0)

    for name, payload, checker in cases:
        started = time.time()
        try:
            data = scrape(args.base_url, token, payload, http_timeout)
            detail = checker(KEYWORD, data)
            if output_dir:
                html = html_of(data)
                markdown = markdown_of(data)
                if html:
                    (output_dir / f"{name}.html").write_text(html, encoding="utf-8")
                if markdown:
                    (output_dir / f"{name}.md").write_text(markdown, encoding="utf-8")
            elapsed = time.time() - started
            print(
                f"[PASS] {name}: status={data.get('status')} mode={data.get('used_mode')} "
                f"{detail} ({elapsed:.1f}s)"
            )
            passed += 1
        except Exception as exc:  # noqa: BLE001 - report all E2E failures uniformly
            elapsed = time.time() - started
            print(f"[FAIL] {name}: {exc} ({elapsed:.1f}s)")
            failed += 1

    print(f"summary: passed={passed} failed={failed} skipped={len(skipped)}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
