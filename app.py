import asyncio
import os
import re
import secrets
import time
from contextlib import asynccontextmanager
from typing import Any, Literal, Optional
from urllib.parse import urlparse

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from markdownify import markdownify as html_to_markdown
from playwright.async_api import Browser, BrowserContext, Page, async_playwright
from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

TOKEN = os.getenv("XFECTH_TOKEN", "")
MAX_SESSIONS = int(os.getenv("XFECTH_MAX_SESSIONS", "2"))
MAX_CONCURRENCY = int(os.getenv("XFECTH_MAX_CONCURRENCY", "2"))
SESSION_IDLE_SECONDS = int(os.getenv("XFECTH_SESSION_IDLE_SECONDS", "300"))
ALLOWED_HEADER_KEYS = {"if-none-match", "if-modified-since"}

USER_AGENT = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
    "AppleWebKit/537.36 (KHTML, like Gecko) "
    "Chrome/131.0.0.0 Safari/537.36"
)


class Action(BaseModel):
    model_config = ConfigDict(extra="forbid")

    type: Literal["click", "scroll", "fill_page", "enter", "wait"]
    selector: Optional[str] = None
    value: Optional[str] = None
    key: Optional[str] = None
    delta: Optional[int] = None
    wait_for: Optional[Literal["response", "selector"]] = None

    @model_validator(mode="after")
    def validate_action(self) -> "Action":
        if self.type == "click" and not self.selector:
            raise ValueError("click requires selector")
        if self.type == "scroll" and not self.selector and not self.delta:
            raise ValueError("scroll requires selector or delta")
        if self.type == "fill_page" and (not self.selector or self.value is None):
            raise ValueError("fill_page requires selector and value")
        if self.type == "wait":
            if self.wait_for == "response" and not self.value:
                raise ValueError("wait response requires value")
            if self.wait_for == "selector" and not self.selector:
                raise ValueError("wait selector requires selector")
            if not self.wait_for:
                raise ValueError("wait requires wait_for")
        return self


class ScrapeRequest(BaseModel):
    model_config = ConfigDict(extra="forbid")

    url: Optional[str] = None
    format: Literal["html", "markdown"] = "markdown"
    headers: dict[str, str] = Field(default_factory=dict)
    cookie: Optional[str] = None
    keep_session: bool = False
    session_id: Optional[str] = None
    actions: list[Action] = Field(default_factory=list)
    close_session: bool = False
    timeout_ms: int = Field(default=60000, ge=1000, le=300000)

    @field_validator("headers")
    @classmethod
    def validate_headers(cls, headers: dict[str, str]) -> dict[str, str]:
        normalized: dict[str, str] = {}
        for key, value in headers.items():
            lower = key.lower()
            if lower not in ALLOWED_HEADER_KEYS:
                raise ValueError(
                    "only If-None-Match and If-Modified-Since headers are allowed"
                )
            normalized[key] = value
        return normalized

    @model_validator(mode="after")
    def validate_request(self) -> "ScrapeRequest":
        if self.url and self.session_id:
            raise ValueError("url and session_id are mutually exclusive")
        if self.close_session and not self.session_id:
            raise ValueError("close_session requires session_id")
        if not self.url and not self.session_id:
            raise ValueError("url or session_id is required")
        if self.close_session and self.actions:
            raise ValueError("close_session cannot be combined with actions")
        if self.url:
            parsed = urlparse(self.url)
            if parsed.scheme not in ("http", "https") or not parsed.hostname:
                raise ValueError("url must be http or https")
        return self


class SessionState:
    def __init__(self, context: BrowserContext, page: Page):
        self.context = context
        self.page = page
        self.lock = asyncio.Lock()
        self.last_used = time.monotonic()
        self.last_status = 0
        self.last_headers: dict[str, str] = {}
        self.last_url = page.url

    def touch(self) -> None:
        self.last_used = time.monotonic()


_browser: Optional[Browser] = None
_playwright = None
_sessions: dict[str, SessionState] = {}
_sessions_lock = asyncio.Lock()
_browser_sem = asyncio.Semaphore(MAX_CONCURRENCY)
_cleanup_task: Optional[asyncio.Task] = None


async def _cleanup_idle_sessions() -> None:
    while True:
        await asyncio.sleep(15)
        cutoff = time.monotonic() - SESSION_IDLE_SECONDS
        async with _sessions_lock:
            expired = [
                sid for sid, state in _sessions.items() if state.last_used < cutoff
            ]
            for sid in expired:
                state = _sessions.pop(sid)
                try:
                    await state.context.close()
                except Exception:
                    pass


@asynccontextmanager
async def lifespan(_: FastAPI):
    global _browser, _playwright, _cleanup_task
    _playwright = await async_playwright().start()
    _browser = await _playwright.chromium.launch(
        headless=False,
        channel="chromium",
        args=[
            "--no-sandbox",
            "--disable-dev-shm-usage",
            "--disable-gpu",
            "--disable-blink-features=AutomationControlled",
        ],
    )
    _cleanup_task = asyncio.create_task(_cleanup_idle_sessions())
    try:
        yield
    finally:
        if _cleanup_task:
            _cleanup_task.cancel()
        async with _sessions_lock:
            for state in list(_sessions.values()):
                try:
                    await state.context.close()
                except Exception:
                    pass
            _sessions.clear()
        if _browser:
            await _browser.close()
        if _playwright:
            await _playwright.stop()


app = FastAPI(title="xfetch-social", version="0.1.0", lifespan=lifespan)


def _error(
    http_status: int,
    code: str,
    message: str,
    *,
    retryable: bool = False,
    retry_after_s: int = 0,
    target_status: Optional[int] = None,
    session_id: Optional[str] = None,
) -> JSONResponse:
    body: dict[str, Any] = {
        "success": False,
        "error": {
            "code": code,
            "message": message,
            "retryable": retryable,
        },
    }
    if retry_after_s:
        body["error"]["retry_after_s"] = retry_after_s
    if target_status is not None:
        body["status"] = target_status
    if session_id:
        body["session_id"] = session_id
    return JSONResponse(status_code=http_status, content=body)


def _auth_error() -> JSONResponse:
    return _error(401, "unauthorized", "missing or invalid Authorization bearer token")


def _is_authorized(request: Request) -> bool:
    if not TOKEN:
        return False
    expected = f"Bearer {TOKEN}"
    actual = request.headers.get("authorization", "")
    return secrets.compare_digest(actual, expected)


SECOND_LEVEL_SUFFIXES = {
    "com.cn", "net.cn", "org.cn", "gov.cn", "edu.cn", "ac.cn",
    "com.hk", "com.tw", "com.mo", "co.jp", "co.uk", "com.au", "com.sg",
}


def _cookie_domain(hostname: str) -> Optional[str]:
    host = hostname.lower().strip(".")
    if host == "localhost" or re.fullmatch(r"\d+(?:\.\d+){3}", host):
        return None
    parts = host.split(".")
    if len(parts) <= 2:
        return "." + host
    if ".".join(parts[-2:]) in SECOND_LEVEL_SUFFIXES:
        return "." + ".".join(parts[-3:])
    return "." + ".".join(parts[-2:])


def _parse_cookie_header(cookie: str, url: str) -> list[dict[str, Any]]:
    parsed = urlparse(url)
    if not parsed.scheme or not parsed.netloc:
        return []
    domain = _cookie_domain(parsed.hostname or "")
    result: list[dict[str, Any]] = []
    for part in cookie.split(";"):
        if "=" not in part:
            continue
        name, value = part.split("=", 1)
        name = name.strip()
        value = value.strip()
        if not name:
            continue
        if domain:
            result.append(
                {
                    "name": name,
                    "value": value,
                    "domain": domain,
                    "path": "/",
                    "secure": parsed.scheme == "https",
                }
            )
        else:
            result.append(
                {
                    "name": name,
                    "value": value,
                    "url": f"{parsed.scheme}://{parsed.netloc}",
                }
            )
    return result


def _header_get(headers: dict[str, str], name: str) -> str:
    target = name.lower()
    for key, value in headers.items():
        if key.lower() == target:
            return value
    return ""


def _slim_headers(headers: dict[str, str]) -> dict[str, str]:
    return {
        "etag": _header_get(headers, "etag"),
        "last_modified": _header_get(headers, "last-modified"),
        "content_type": _header_get(headers, "content-type"),
    }


def _retry_after(headers: dict[str, str]) -> int:
    value = _header_get(headers, "retry-after").strip()
    try:
        return max(0, int(value))
    except (TypeError, ValueError):
        return 0


def _looks_blocked(status: int, final_url: str, html: str) -> bool:
    if status in (401, 403):
        return True
    lower_url = final_url.lower()
    if "/website-login/error" in lower_url or "error_code=300012" in lower_url or "error_code=300015" in lower_url:
        return True
    if "captcha" in lower_url or "login" in lower_url:
        # Only treat likely login/captcha redirects as blocked, not every URL with
        # "login" in a query string.
        host = urlparse(final_url).hostname or ""
        if any(part in host for part in ("passport", "login", "signin", "captcha")):
            return True
    # Ignore inline scripts/styles: many normal sites contain words like
    # "captcha" in bundled JavaScript.
    body = re.sub(r"(?is)<script.*?</script>|<style.*?</style>", " ", html).lower()
    return any(
        marker in body
        for marker in (
            "captcha",
            "安全验证",
            "请完成安全验证",
            "请完成验证",
            "人机验证",
            "verify you are human",
            "robot check",
            "访问过于频繁",
            "安全限制",
            "当前网络存在风险",
            "浏览器运行环境异常",
            "请切换可靠网络",
        )
    )


def _map_page_error(
    status: int, final_url: str, headers: dict[str, str], html: str
) -> JSONResponse:
    if status in (401, 403) or _looks_blocked(status, final_url, html):
        return _error(
            403,
            "blocked",
            "target page is blocked, login-required, or captcha",
            retryable=False,
            target_status=status,
        )
    if status == 429:
        return _error(
            429,
            "rate_limited",
            "target site rate limited the request",
            retryable=True,
            retry_after_s=_retry_after(headers),
            target_status=status,
        )
    if status in (404, 410):
        return _error(
            404,
            "not_found",
            "target page not found",
            retryable=False,
            target_status=status,
        )
    if status >= 500 or status == 408:
        return _error(
            502,
            "retryable",
            "target page returned a retryable error",
            retryable=True,
            target_status=status,
        )
    return _error(
        502,
        "retryable",
        f"target page returned HTTP {status}",
        retryable=True,
        target_status=status,
    )


async def _create_context(
    url: str, headers: dict[str, str], cookie: Optional[str]
) -> tuple[BrowserContext, Page]:
    assert _browser is not None
    context = await _browser.new_context(
        viewport={"width": 1365, "height": 900},
        locale="zh-CN",
        timezone_id="Asia/Shanghai",
        extra_http_headers=headers or None,
    )
    if cookie:
        cookies = _parse_cookie_header(cookie, url)
        if cookies:
            await context.add_cookies(cookies)
    page = await context.new_page()
    return context, page


def _attach_response_tracking(state: SessionState) -> None:
    def on_response(response) -> None:
        try:
            if response.request.resource_type == "document":
                state.last_status = response.status
                state.last_headers = dict(response.headers)
                state.last_url = response.url
        except Exception:
            pass

    state.page.on("response", on_response)


async def _run_actions(page: Page, actions: list[Action], timeout_ms: int) -> None:
    for action in actions:
        if action.type == "click":
            assert action.selector
            await page.click(action.selector, timeout=timeout_ms)
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=min(timeout_ms, 10000))
            except Exception:
                pass
        elif action.type == "scroll":
            if action.selector:
                await page.locator(action.selector).scroll_into_view_if_needed(
                    timeout=timeout_ms
                )
            else:
                await page.mouse.wheel(0, action.delta or 800)
        elif action.type == "fill_page":
            assert action.selector is not None
            await page.fill(action.selector, action.value or "", timeout=timeout_ms)
        elif action.type == "enter":
            await page.keyboard.press(action.key or "Enter")
            try:
                await page.wait_for_load_state("domcontentloaded", timeout=min(timeout_ms, 10000))
            except Exception:
                pass
        elif action.type == "wait":
            if action.wait_for == "response":
                assert action.value
                await page.wait_for_response(
                    lambda response: action.value in response.url, timeout=timeout_ms
                )
            else:
                assert action.selector
                await page.wait_for_selector(action.selector, timeout=timeout_ms)
        await page.wait_for_timeout(200)


async def _page_content(page: Page, timeout_ms: int) -> str:
    last_error: Optional[Exception] = None
    for _ in range(8):
        try:
            return await page.content()
        except Exception as exc:
            last_error = exc
            await page.wait_for_timeout(300)
    try:
        return await page.evaluate(
            "document.documentElement ? document.documentElement.outerHTML : ''"
        )
    except Exception:
        if last_error is not None:
            raise last_error
        return ""


async def _read_page(
    state: SessionState,
    fmt: str,
    status: int,
    headers: dict[str, str],
    timeout_ms: int,
) -> dict[str, Any]:
    final_url = state.page.url
    if status == 304:
        return {
            "success": True,
            "status": 304,
            "final_url": final_url,
            "headers": _slim_headers(headers),
            "html": None,
            "markdown": None,
            "not_modified": True,
            "session_id": None,
        }

    html = await _page_content(state.page, timeout_ms)
    markdown = None
    if fmt == "markdown":
        markdown = html_to_markdown(html)
    return {
        "success": True,
        "status": status,
        "final_url": final_url,
        "headers": _slim_headers(headers),
        "html": html if fmt == "html" else None,
        "markdown": markdown if fmt == "markdown" else None,
        "not_modified": False,
        "session_id": None,
    }


async def _fetch_new(req: ScrapeRequest) -> JSONResponse:
    await _browser_sem.acquire()
    try:
        return await _fetch_new_impl(req)
    finally:
        _browser_sem.release()


async def _fetch_new_impl(
    req: ScrapeRequest,
) -> JSONResponse:
    assert req.url
    context = None
    try:
        context, page = await _create_context(req.url, req.headers, req.cookie)
        state = SessionState(context, page)
        _attach_response_tracking(state)
        try:
            response = await page.goto(
                req.url,
                wait_until="domcontentloaded",
                timeout=req.timeout_ms,
            )
        except Exception as exc:
            message = str(exc)
            if req.headers and (
                "ERR_ABORTED" in message
                or "ERR_HTTP_RESPONSE_CODE_FAILURE" in message
            ):
                try:
                    check = await context.request.get(
                        req.url, headers=req.headers, timeout=req.timeout_ms
                    )
                    if check.status == 304:
                        await context.close()
                        context = None
                        return JSONResponse(
                            status_code=200,
                            content={
                                "success": True,
                                "status": 304,
                                "final_url": req.url,
                                "headers": _slim_headers(dict(check.headers)),
                                "html": None,
                                "markdown": None,
                                "not_modified": True,
                                "session_id": None,
                            },
                        )
                except Exception:
                    pass
            if "Timeout" in message or "timeout" in message:
                return _error(
                    504,
                    "retryable",
                    "navigation timed out",
                    retryable=True,
                )
            return _error(
                502,
                "retryable",
                f"navigation failed: {message[:200]}",
                retryable=True,
            )

        try:
            await page.wait_for_load_state("load", timeout=min(req.timeout_ms, 10000))
        except Exception:
            pass

        status = response.status if response else state.last_status or 200
        headers = dict(response.headers) if response else state.last_headers
        final_url = page.url

        if status == 304:
            await context.close()
            context = None
            return JSONResponse(
                status_code=200,
                content={
                    "success": True,
                    "status": 304,
                    "final_url": final_url,
                    "headers": _slim_headers(headers),
                    "html": None,
                    "markdown": None,
                    "not_modified": True,
                    "session_id": None,
                },
            )

        if req.actions:
            await _run_actions(page, req.actions, req.timeout_ms)
            status = state.last_status or status
            headers = state.last_headers or headers
            final_url = page.url

        html = await _page_content(page, req.timeout_ms)
        if status not in (200, 201, 202, 203, 204, 206) and not (300 <= status < 400):
            await context.close()
            context = None
            return _map_page_error(status, final_url, headers, html)

        if _looks_blocked(status, final_url, html):
            await context.close()
            context = None
            return _error(
                403,
                "blocked",
                "target page is blocked, login-required, or captcha",
                retryable=False,
                target_status=status,
            )

        markdown = html_to_markdown(html) if req.format == "markdown" else None
        session_id = None
        if req.keep_session:
            session_id = "sess_" + secrets.token_urlsafe(24)
            state.last_status = status
            state.last_headers = headers
            state.last_url = final_url
            async with _sessions_lock:
                while len(_sessions) >= MAX_SESSIONS:
                    oldest_id = min(
                        _sessions, key=lambda sid: _sessions[sid].last_used
                    )
                    old = _sessions.pop(oldest_id)
                    try:
                        await old.context.close()
                    except Exception:
                        pass
                _sessions[session_id] = state
            context = None  # owned by session state

        return JSONResponse(
            status_code=200,
            content={
                "success": True,
                "status": status,
                "final_url": final_url,
                "headers": _slim_headers(headers),
                "html": html if req.format == "html" else None,
                "markdown": markdown,
                "not_modified": False,
                "session_id": session_id,
            },
        )
    except Exception as exc:
        return _error(500, "internal_error", str(exc)[:300])
    finally:
        if context is not None:
            try:
                await context.close()
            except Exception:
                pass


async def _continue_session(req: ScrapeRequest) -> JSONResponse:
    assert req.session_id
    async with _sessions_lock:
        state = _sessions.get(req.session_id)
    if state is None:
        return _error(
            404,
            "session_not_found",
            "browser session not found or already expired",
            session_id=req.session_id,
        )

    async with state.lock:
        state.touch()
        if req.close_session:
            async with _sessions_lock:
                _sessions.pop(req.session_id, None)
            try:
                await state.context.close()
            except Exception:
                pass
            return JSONResponse(
                status_code=200,
                content={
                    "success": True,
                    "closed": True,
                    "session_id": req.session_id,
                },
            )

        try:
            if req.actions:
                await _run_actions(state.page, req.actions, req.timeout_ms)
            status = state.last_status or 200
            headers = state.last_headers
            final_url = state.page.url
            body = await _read_page(state, req.format, status, headers, req.timeout_ms)
            body["session_id"] = req.session_id
            if body.get("not_modified"):
                return JSONResponse(status_code=200, content=body)
            if status not in (200, 201, 202, 203, 204, 206) and not (300 <= status < 400):
                return _map_page_error(status, final_url, headers, body.get("html") or "")
            if _looks_blocked(status, final_url, body.get("html") or ""):
                return _error(
                    403,
                    "blocked",
                    "target page is blocked, login-required, or captcha",
                    retryable=False,
                    target_status=status,
                    session_id=req.session_id,
                )
            return JSONResponse(status_code=200, content=body)
        except Exception as exc:
            message = str(exc)
            if "Timeout" in message or "timeout" in message:
                return _error(
                    504,
                    "retryable",
                    "action or page read timed out",
                    retryable=True,
                    session_id=req.session_id,
                )
            return _error(
                500,
                "internal_error",
                message[:300],
                session_id=req.session_id,
            )


@app.get("/healthz")
async def healthz() -> dict[str, Any]:
    return {
        "ok": True,
        "sessions": len(_sessions),
        "max_sessions": MAX_SESSIONS,
    }


@app.post("/v2/scrape")
async def scrape(req: ScrapeRequest, request: Request) -> JSONResponse:
    if not _is_authorized(request):
        return _auth_error()
    if req.session_id:
        return await _continue_session(req)
    return await _fetch_new(req)


@app.exception_handler(RequestValidationError)
async def validation_exception(_: Request, exc: RequestValidationError) -> JSONResponse:
    return _error(400, "bad_params", str(exc)[:500])


@app.exception_handler(Exception)
async def unhandled_exception(_: Request, exc: Exception) -> JSONResponse:
    return _error(500, "internal_error", str(exc)[:300])
