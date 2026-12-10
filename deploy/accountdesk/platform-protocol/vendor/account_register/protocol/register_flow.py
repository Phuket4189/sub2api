from __future__ import annotations

import asyncio
import base64
import hashlib
import hmac
import json
import random
import re
import secrets
import string
import struct
import time
import uuid
from dataclasses import dataclass, field
from datetime import date, datetime, timezone
from html import unescape
from html.parser import HTMLParser
from typing import Any, Callable
from urllib.parse import parse_qs, unquote, urlencode, urljoin, urlsplit

from curl_cffi import requests

from ..browser_fingerprints import BrowserFingerprint, firefox_fingerprint, random_fingerprint

from .sentinel_email import SentinelTokenProvider

StatusCallback = Callable[[str], None]

_FIRST_NAMES = (
    "James", "John", "Robert", "Michael", "William", "David", "Richard", "Joseph",
    "Thomas", "Charles", "Christopher", "Daniel", "Matthew", "Anthony", "Mark",
    "Donald", "Steven", "Paul", "Andrew", "Joshua", "Kenneth", "Kevin", "Brian",
    "George", "Timothy", "Ronald", "Jason", "Edward", "Jeffrey", "Ryan", "Jacob",
    "Gary", "Nicholas", "Eric", "Jonathan", "Stephen", "Larry", "Justin", "Scott",
    "Brandon", "Benjamin", "Samuel", "Gregory", "Frank", "Alexander", "Raymond",
    "Patrick", "Jack", "Dennis", "Jerry", "Tyler", "Aaron", "Jose", "Adam",
    "Nathan", "Henry", "Douglas", "Zachary", "Peter", "Kyle", "Ethan", "Noah",
    "Liam", "Oliver", "Lucas", "Mason", "Logan", "Aiden", "Elijah", "Carter",
    "Mary", "Patricia", "Jennifer", "Linda", "Elizabeth", "Barbara", "Susan",
    "Jessica", "Sarah", "Karen", "Nancy", "Lisa", "Betty", "Margaret", "Sandra",
    "Ashley", "Kimberly", "Emily", "Donna", "Michelle", "Carol", "Amanda",
    "Melissa", "Deborah", "Stephanie", "Rebecca", "Laura", "Sharon", "Cynthia",
    "Kathleen",
)

_LAST_NAMES = (
    "Smith", "Johnson", "Williams", "Brown", "Jones", "Garcia", "Miller",
    "Davis", "Rodriguez", "Martinez", "Hernandez", "Lopez", "Gonzalez",
    "Wilson", "Anderson", "Thomas", "Taylor", "Moore", "Jackson", "Martin",
    "Lee", "Perez", "Thompson", "White", "Harris", "Sanchez", "Clark",
    "Ramirez", "Lewis", "Robinson", "Walker", "Young", "Allen", "King",
    "Wright", "Scott", "Torres", "Nguyen", "Hill", "Flores", "Green",
    "Adams", "Nelson", "Baker", "Hall", "Rivera", "Campbell", "Mitchell",
    "Carter", "Roberts", "Gomez", "Phillips", "Evans", "Turner", "Diaz",
    "Parker", "Cruz", "Edwards", "Collins", "Reyes", "Stewart", "Morris",
    "Morales", "Murphy", "Cook", "Rogers", "Gutierrez", "Ortiz", "Morgan",
    "Cooper", "Peterson", "Bailey", "Reed", "Kelly", "Howard", "Ramos",
    "Kim", "Cox", "Ward", "Richardson", "Watson", "Brooks", "Chavez",
    "Wood", "James", "Bennett", "Gray", "Mendoza", "Ruiz", "Hughes",
    "Price", "Alvarez", "Castillo", "Sanders", "Patel", "Myers", "Long",
    "Ross", "Foster", "Jimenez",
)


@dataclass
class ProtocolRegisterResult:
    email: str
    password: str
    twofa_secret: str = ""
    access_token: str = ""
    refresh_token: str = ""
    id_token: str = ""
    account_id: str = ""
    token_expires_at: str = ""
    plan_type: str = ""
    subscription_status: str = ""
    quota: str = ""
    raw_session: dict[str, Any] = field(default_factory=dict)
    device_id: str = ""
    user_agent: str = ""


@dataclass(frozen=True)
class EmailRegistrationStart:
    state: str
    route: str
    final_url: str
    strategy: str


class OpenAIProtocolRegisterError(RuntimeError):
    pass


class OpenAIProtocolTwofaSetupError(OpenAIProtocolRegisterError):
    """The account is registered and authenticated, but TOTP setup did not finish."""

    def __init__(self, message: str, partial_result: ProtocolRegisterResult) -> None:
        super().__init__(message)
        self.partial_result = partial_result


def _random_name() -> str:
    first = secrets.choice(_FIRST_NAMES)
    last = secrets.choice(_LAST_NAMES)
    if secrets.randbelow(100) < 35:
        return f"{first} {secrets.choice(string.ascii_uppercase)} {last}"
    return f"{first} {last}"


def _random_birthdate() -> str:
    today = date.today()
    age = secrets.randbelow(17) + 24
    month = secrets.randbelow(12) + 1
    day = secrets.randbelow(28) + 1
    year = today.year - age - ((month, day) > (today.month, today.day))
    return f"{year:04d}-{month:02d}-{day:02d}"


def _generate_totp(secret: str, interval: int = 30, digits: int = 6) -> str:
    normalized = re.sub(r"\s+", "", secret or "").upper()
    padding = "=" * (-len(normalized) % 8)
    key = base64.b32decode(normalized + padding, casefold=True)
    counter = int(time.time() // interval)
    msg = struct.pack(">Q", counter)
    digest = hmac.new(key, msg, hashlib.sha1).digest()
    offset = digest[-1] & 0x0F
    code = (struct.unpack(">I", digest[offset:offset + 4])[0] & 0x7FFFFFFF) % (10 ** digits)
    return f"{code:0{digits}d}"


def _totp_remaining(interval: int = 30) -> float:
    return interval - time.time() % interval


class _OAuthHTML(HTMLParser):
    """Read data/navigation only; scripts are parsed as JSON, never executed."""

    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.scripts: list[str] = []
        self.forms: list[dict[str, Any]] = []
        self.links: list[str] = []
        self._script: list[str] | None = None
        self._form: dict[str, Any] | None = None

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        values = dict(attrs)
        if tag == "script":
            self._script = []
        elif tag == "form":
            self._form = {"action": values.get("action") or "", "method": (values.get("method") or "get").lower(), "fields": {}}
            self.forms.append(self._form)
        elif tag in {"input", "button"} and self._form is not None:
            name = values.get("name")
            if name and values.get("value") is not None:
                self._form["fields"][name] = values["value"]
        elif tag == "meta" and str(values.get("http-equiv") or "").lower() == "refresh":
            match = re.search(r"url\s*=\s*(.+)", values.get("content") or "", re.I)
            if match:
                self.links.append(match.group(1).strip(" '\""))

    def handle_endtag(self, tag: str) -> None:
        if tag == "script" and self._script is not None:
            self.scripts.append("".join(self._script))
            self._script = None
        elif tag == "form":
            self._form = None

    def handle_data(self, data: str) -> None:
        if self._script is not None:
            self._script.append(data)


def _oauth_objects(value: Any, depth: int = 0):
    """Bounded traversal also unwraps JSON strings in streamed page data."""
    if depth > 16:
        return
    if isinstance(value, dict):
        yield value
        for child in value.values():
            yield from _oauth_objects(child, depth + 1)
    elif isinstance(value, list):
        # React Router / turbo-stream devalue tables encode object keys as
        # _<index> and values as references into the same flat array.
        if value and isinstance(value[0], dict) and any(re.fullmatch(r"_\d+", str(key)) for key in value[0]):
            budget = [10000]
            def expand(index: int, seen: set[int]):
                budget[0] -= 1
                if budget[0] < 0 or index < 0 or index >= len(value) or index in seen or len(seen) > 24:
                    return None
                node = value[index]
                seen = seen | {index}
                if isinstance(node, dict):
                    result = {}
                    for key, child in node.items():
                        key_index = re.fullmatch(r"_(\d+)", str(key))
                        actual_key = expand(int(key_index[1]), seen) if key_index else key
                        if isinstance(actual_key, str):
                            result[actual_key] = expand(child, seen) if isinstance(child, int) else child
                    return result
                if isinstance(node, list):
                    return [expand(child, seen) if isinstance(child, int) else child for child in node]
                return node
            yield from _oauth_objects(expand(0, set()), depth + 1)
        else:
            for child in value:
                yield from _oauth_objects(child, depth + 1)
    elif isinstance(value, str) and value.lstrip().startswith(("{", "[")):
        try:
            yield from _oauth_objects(json.loads(value), depth + 1)
        except (ValueError, TypeError):
            pass


def _oauth_json_values(text: str) -> list[Any]:
    """Extract JSON literals from JSON documents and enqueue(JSON) scripts."""
    result: list[Any] = []
    decoder = json.JSONDecoder()
    cursor = 0
    text = unescape(str(text or ""))[:2_000_000]
    while cursor < len(text) and len(result) < 200:
        match = re.search(r'[\[{"]', text[cursor:])
        if not match:
            break
        start = cursor + match.start()
        try:
            value, end = decoder.raw_decode(text, start)
            if isinstance(value, (dict, list, str)):
                result.append(value)
            cursor = end
        except ValueError:
            cursor = start + 1
    return result


_MICROSOFT_EMAIL_DOMAINS = {
    "outlook.com",
    "hotmail.com",
    "live.com",
    "msn.com",
    "outlook.de",
    "outlook.fr",
    "outlook.jp",
    "hotmail.co.uk",
    "hotmail.fr",
    "hotmail.de",
    "hotmail.it",
    "hotmail.es",
    "hotmail.ca",
    "live.co.uk",
    "live.fr",
    "live.de",
    "live.nl",
    "live.com.au",
    "live.ca",
    "live.jp",
}


def _email_domain(email: str) -> str:
    return str(email or "").strip().casefold().rsplit("@", 1)[-1]


def _is_microsoft_email(email: str) -> bool:
    return _email_domain(email) in _MICROSOFT_EMAIL_DOMAINS


def _normalize_registration_proxy(proxy: str) -> str:
    value = str(proxy or "").strip()
    if value.lower().startswith("socks5://"):
        return "socks5h://" + value[len("socks5://"):]
    return value


def _proxy_country(proxy: str) -> str:
    try:
        parsed = urlsplit(proxy)
        username = unquote(parsed.username or "")
        password = unquote(parsed.password or "")
    except ValueError:
        username = ""
        password = ""
    match = re.search(r"(?:^|[-_])(?:region|res|country|cc)-([a-z]{2})(?=[-_]|$)", username, re.I)
    if match:
        return match.group(1).upper()
    country_tokens = re.findall(r"(?:^|-)([a-z]{2})(?=-|$)", password, re.I)
    return country_tokens[-1].upper() if country_tokens else "US"


def _registration_fingerprint(proxy: str, impersonate: str) -> BrowserFingerprint | None:
    target = str(impersonate or "").strip().lower()
    if target.startswith("firefox"):
        return firefox_fingerprint(
            country_code=_proxy_country(proxy),
            transport_target=target,
        )
    if not target.startswith("chrome"):
        return None
    # 强制使用 Windows 平台（索引 0），确保与 Roxy 一致
    return random_fingerprint(
        country_code=_proxy_country(proxy),
        transport_target=target,
        force_platform="Windows",  # 新增参数，下面修改三中我们会加上这个参数
    )


class OpenAIProtocolRegisterClient:
    BASE_URL = "https://auth.openai.com"
    CHATGPT_URL = "https://chatgpt.com"
    PLUS_TRIAL_PROMO_CAMPAIGN_ID = "plus-1-month-free"
    PROMO_ENTRY_URL = f"{CHATGPT_URL}/?promo_campaign={PLUS_TRIAL_PROMO_CAMPAIGN_ID}#pricing"
    EMAIL_ENTRY_URL = f"{CHATGPT_URL}/log-in-or-create-account?usernameKind=email"
    _ALLOWED_REDIRECT_HOSTS = {"auth.openai.com", "chatgpt.com"}
    _MAX_REDIRECTS = 15
    _MAX_EMAIL_STATE_TRANSITIONS = 4
    _OTP_ROUTE = "/email-verification"
    _CREATE_PASSWORD_ROUTE = "/create-account/password"
    _PASSWORD_ROUTES = {"/log-in/password", "/login/password"}
    _FALLBACK_ROUTES = {"/log-in", "/log-in-or-create-account", "/create-account"}

    def __init__(
        self,
        proxy: str = "",
        on_status: StatusCallback | None = None,
        impersonate: str = "chrome146",
        fingerprint: BrowserFingerprint | None = None,
        device_id: str = "",
    ) -> None:
        self.proxy = _normalize_registration_proxy(proxy)
        self.on_status = on_status
        self.fingerprint = fingerprint or _registration_fingerprint(self.proxy, impersonate)
        self.impersonate = self.fingerprint.impersonate if self.fingerprint is not None else impersonate
        self.device_id = str(device_id or uuid.uuid4())
        self.document_navigation_id = str(uuid.uuid4())
        # Auth0 binds the OAuth state to the oai-did and this logging id.  The
        # old flow only sent login_hint, which can leave a valid OTP attached
        # to an expired/anonymous state and produces ``invalid_state`` at
        # email-otp/validate.
        self.auth_session_logging_id = str(uuid.uuid4())
        self.sentinel = SentinelTokenProvider(
            impersonate=self.impersonate,
            fingerprint=self.fingerprint,
            sid=self.device_id,
        )
        self.session: requests.AsyncSession | None = None

    def _emit(self, message: str) -> None:
        if self.on_status:
            self.on_status(message)

    async def _get_session(self) -> requests.AsyncSession:
        if self.session is None:
            kwargs: dict[str, Any] = {
                "impersonate": self.impersonate,
                "timeout": 45,
                "trust_env": False,
            }
            if self.proxy:
                kwargs["proxies"] = {"http": self.proxy, "https": self.proxy}
            self.session = requests.AsyncSession(**kwargs)
            self.sentinel._session = self.session
        return self.session

    async def close(self) -> None:
        session = self.session
        self.session = None
        if getattr(self.sentinel, "_session", None) is session:
            self.sentinel._session = None
        if session is not None:
            try:
                await session.close()
            except BaseException:
                pass
        try:
            await self.sentinel.close()
        except BaseException:
            pass

    def _common_headers(self, referer: str = "") -> dict[str, str]:
        origin = self.BASE_URL
        if referer:
            parsed = urlsplit(referer)
            if parsed.scheme in {"http", "https"} and parsed.hostname in self._ALLOWED_REDIRECT_HOSTS:
                origin = f"{parsed.scheme}://{parsed.netloc}"
        trace_id = str(secrets.randbits(63))
        parent_id = str(secrets.randbits(63))
        headers = {
            "accept": "application/json",
            "content-type": "application/json",
            "origin": origin,
            "x-access-flow-invocation-id": str(uuid.uuid4()),
            "x-openai-document-navigation-id": self.document_navigation_id,
            "x-datadog-origin": "rum",
            "x-datadog-parent-id": parent_id,
            "x-datadog-sampling-priority": "1",
            "x-datadog-trace-id": trace_id,
        }
        if self.fingerprint is not None:
            headers.update(self.fingerprint.request_headers())
        browser_user_agent = getattr(self, "browser_user_agent", "")
        if browser_user_agent:
            headers["user-agent"] = browser_user_agent
        if referer:
            headers["referer"] = referer
            if urlsplit(referer).hostname == "auth.openai.com":
                headers["oai-device-id"] = self.device_id
        return headers

    async def warm_promo_entry(self) -> None:
        s = await self._get_session()
        resp = await s.get(
            self.PROMO_ENTRY_URL,
            headers={
                "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
                "referer": f"{self.CHATGPT_URL}/",
            },
            allow_redirects=True,
        )
        if int(getattr(resp, "status_code", 0) or 0) >= 400:
            raise OpenAIProtocolRegisterError(f"Plus promo entry HTTP {resp.status_code}")
        self._sync_identity_cookies(s)

        # 新增：显式设置促销活动 Cookie，确保服务端识别
        try:
            s.cookies.set("promo_campaign", "plus-1-month-free", domain=".chatgpt.com", path="/")
        except Exception:
            pass

    async def _sentinel_headers(
        self,
        headers: dict[str, str],
        flow: str,
        referer: str,
        *,
        include_so: bool = False,
    ) -> dict[str, str]:
        reset_challenge = getattr(self.sentinel, "reset_challenge", None)
        if callable(reset_challenge):
            reset_challenge()
        token = await self.sentinel.get_token(flow, self.device_id)
        if not token:
            raise OpenAIProtocolRegisterError(f"无法生成 Sentinel token：{flow}")
        challenge = getattr(self.sentinel, "_cached_chat_req", None)
        turnstile = challenge.get("turnstile") if isinstance(challenge, dict) else None
        if isinstance(turnstile, dict) and turnstile.get("dx") and not token.get("t"):
            raise OpenAIProtocolRegisterError(f"Sentinel 缺少 turnstile token：{flow}")
        headers["openai-sentinel-token"] = json.dumps(token, separators=(",", ":"))
        if include_so:
            so_token = await self.sentinel.get_so_token(flow, self.device_id)
            if so_token:
                headers["openai-sentinel-so-token"] = json.dumps(so_token, separators=(",", ":"))
            else:
                so_info = challenge.get("so") if isinstance(challenge, dict) else None
                if isinstance(so_info, dict) and so_info.get("required"):
                    raise OpenAIProtocolRegisterError(f"Sentinel 缺少 session observer token：{flow}")
        return headers

    async def _json_response(self, resp) -> dict[str, Any]:
        text = resp.text or ""
        try:
            data = resp.json() if text else {}
        except Exception:
            data = {"text": text[:1200]}
        if not isinstance(data, dict):
            data = {"payload": data}
        data.setdefault("_status", resp.status_code)
        data.setdefault("_text", text[:1200])
        return data

    def _raise_if_error(self, label: str, data: dict[str, Any]) -> None:
        err = data.get("error")
        status = int(data.get("_status") or 0)
        if err:
            detail = err.get("code") if isinstance(err, dict) else err
            code = str(detail or "")
            code = code if re.fullmatch(r"[a-z][a-z0-9_]{1,70}", code) else "provider_error"
            raise OpenAIProtocolRegisterError(f"{label} 失败：{code} status={status}")
        if status >= 400:
            raise OpenAIProtocolRegisterError(f"{label} HTTP {status}")

    def _safe_continue_url(self, value: str) -> str:
        url = urljoin(self.BASE_URL, str(value or ""))
        host = str(urlsplit(url).hostname or "").lower()
        if host not in self._ALLOWED_REDIRECT_HOSTS:
            raise OpenAIProtocolRegisterError(f"OAuth 跳转域名异常: {host or 'unknown'}")
        return url

    def _route(self, value: str) -> str:
        path = urlsplit(self._safe_continue_url(value)).path.rstrip("/")
        return path or "/"

    async def _follow_redirect_chain(self, value: str, stage: str, referer: str = "") -> str:
        s = await self._get_session()
        current_url = self._safe_continue_url(value)
        previous_url = referer or self.EMAIL_ENTRY_URL
        for _ in range(self._MAX_REDIRECTS):
            resp = await s.get(
                current_url,
                headers={
                    "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
                    "referer": previous_url,
                },
                allow_redirects=False,
            )
            body = str(resp.text or "")[:50000].casefold()
            if "just a moment..." in body or "challenges.cloudflare.com" in body:
                raise OpenAIProtocolRegisterError(
                    "Cloudflare 验证拦截了协议登录，需要使用可交互浏览器完成验证后再获取 Session"
                )
            if "account_deactivated" in body or "account-deactivated" in body:
                raise OpenAIProtocolRegisterError(
                    "account_deactivated: 登录页面显示 Authentication Error"
                )
            if int(resp.status_code or 0) >= 400:
                raise OpenAIProtocolRegisterError(
                    f"OAuth {stage} 跳转失败 HTTP {resp.status_code}: {self._route(current_url)}"
                )
            location = str(resp.headers.get("location", "") or "").strip()
            if not location:
                self._sync_identity_cookies(s)
                return current_url
            previous_url = current_url
            current_url = self._safe_continue_url(urljoin(current_url, location))
        raise OpenAIProtocolRegisterError("OAuth 重定向次数过多")

    async def authorize_email(
        self,
        email: str,
        *,
        referer: str,
        screen_hint: str | None = None,
    ) -> dict[str, Any]:
        s = await self._get_session()
        payload: dict[str, Any] = {"username": {"value": email, "kind": "email"}}
        if screen_hint:
            payload["screen_hint"] = screen_hint
        headers = await self._sentinel_headers(
            self._common_headers(referer),
            "authorize_continue",
            referer,
        )
        resp = await s.post(
            f"{self.BASE_URL}/api/accounts/authorize/continue",
            json=payload,
            headers=headers,
            allow_redirects=False,
        )
        data = await self._json_response(resp)
        self._raise_if_error("邮箱授权", data)
        return data

    async def init_page_email(self, email: str) -> EmailRegistrationStart:
        s = await self._get_session()
        await self.warm_promo_entry()
        entry_resp = await s.get(
            self.EMAIL_ENTRY_URL,
            headers={
                "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
                "referer": self.PROMO_ENTRY_URL,
            },
            allow_redirects=True,
        )
        if int(getattr(entry_resp, "status_code", 0) or 0) >= 400:
            raise OpenAIProtocolRegisterError(f"邮箱注册入口失败 HTTP {entry_resp.status_code}")
        self._sync_identity_cookies(s)
        csrf_resp = await s.get(
            f"{self.CHATGPT_URL}/api/auth/csrf",
            headers={"accept": "application/json", "referer": self.PROMO_ENTRY_URL},
        )
        if csrf_resp.status_code != 200:
            raise OpenAIProtocolRegisterError(f"CSRF 请求失败 HTTP {csrf_resp.status_code}")
        try:
            csrf_token = str(csrf_resp.json().get("csrfToken") or "").strip()
        except Exception as exc:
            raise OpenAIProtocolRegisterError("CSRF 返回不是有效 JSON") from exc
        if not csrf_token:
            raise OpenAIProtocolRegisterError("CSRF 响应缺少 csrfToken")
        params = urlencode(
            {
                "prompt": "login",
                "ext-passkey-client-capabilities": "11111",
                "ext-oai-did": self.device_id,
                "auth_session_logging_id": self.auth_session_logging_id,
                "screen_hint": "login_or_signup",
                "login_hint": email,
            }
        )
        signin_resp = await s.post(
            f"{self.CHATGPT_URL}/api/auth/signin/openai?{params}",
            data={"callbackUrl": self.PROMO_ENTRY_URL, "csrfToken": csrf_token, "json": "true"},
            headers={
                "accept": "application/json",
                "content-type": "application/x-www-form-urlencoded",
                "origin": self.CHATGPT_URL,
                "referer": self.PROMO_ENTRY_URL,
            },
            allow_redirects=False,
        )
        if int(signin_resp.status_code or 0) >= 400:
            raise OpenAIProtocolRegisterError(f"启动邮箱 OAuth 失败 HTTP {signin_resp.status_code}")
        try:
            signin_payload = signin_resp.json()
        except Exception:
            signin_payload = {}
        location = str(signin_payload.get("url") or "") if isinstance(signin_payload, dict) else ""
        if not location:
            location = str(signin_resp.headers.get("location", "") or "")
        if not location:
            raise OpenAIProtocolRegisterError("启动邮箱 OAuth 后未返回 authorize URL")

        current_url = await self._follow_redirect_chain(location, "bootstrap", self.PROMO_ENTRY_URL)
        self._sync_identity_cookies(s)
        strategy = "login_hint"
        for _ in range(self._MAX_EMAIL_STATE_TRANSITIONS):
            split = urlsplit(self._safe_continue_url(current_url))
            route = split.path.rstrip("/") or "/"
            host = str(split.hostname or "").lower()
            if host != "auth.openai.com":
                break
            if route == self._OTP_ROUTE:
                return EmailRegistrationStart("otp_requested", route, current_url, strategy)
            if route == self._CREATE_PASSWORD_ROUTE:
                return EmailRegistrationStart("password_required", route, current_url, "password_signup")
            if route in self._PASSWORD_ROUTES:
                raise OpenAIProtocolRegisterError("该邮箱已存在账号，OAuth 已进入密码登录页")
            if route not in self._FALLBACK_ROUTES:
                break

            strategy = "authorize_continue_fallback"
            screen_hint: str | None = None
            if route == "/create-account":
                screen_hint = "signup"
            elif route == "/log-in-or-create-account":
                screen_hint = "login_or_signup"
            result = await self.authorize_email(
                email,
                referer=current_url,
                screen_hint=screen_hint,
            )
            continue_url = str(result.get("continue_url") or "").strip()
            if not continue_url:
                raise OpenAIProtocolRegisterError("authorize/continue 响应缺少 continue_url")
            current_url = await self._follow_redirect_chain(
                continue_url,
                "authorize_email",
                current_url,
            )
            self._sync_identity_cookies(s)
        else:
            raise OpenAIProtocolRegisterError("邮箱注册状态跳转次数过多")

        raise OpenAIProtocolRegisterError(
            f"OAuth 进入了未识别的邮箱注册路由：{self._route(current_url)}"
        )

    async def init_page_email_password_first(
        self, email: str, allow_existing: bool = False, standard_login_entry: bool = False,
    ) -> str:
        """Start an email/password session without replaying account credentials."""
        s = await self._get_session()
        # The promo/signup bootstrap can reject an otherwise syntactically
        # valid existing username before a password is submitted. A single
        # fresh-session fallback uses the ordinary sign-in entry instead.
        entry_url = self.EMAIL_ENTRY_URL if standard_login_entry else self.PROMO_ENTRY_URL
        if not standard_login_entry:
            await self.warm_promo_entry()
        root_resp = await s.get(
            entry_url,
            headers={
                "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
                "referer": f"{self.CHATGPT_URL}/",
            },
            allow_redirects=True,
        )
        if int(root_resp.status_code or 0) >= 400:
            cf_ray = str(root_resp.headers.get("cf-ray") or "").strip()
            server = str(root_resp.headers.get("server") or "").strip()
            raise OpenAIProtocolRegisterError(
                f"ChatGPT 注册入口失败 HTTP {root_resp.status_code}"
                f" cf-ray={cf_ray or '-'} server={server or '-'}"
            )
        self._sync_identity_cookies(s)
        csrf_resp = await s.get(
            f"{self.CHATGPT_URL}/api/auth/csrf",
            headers={"accept": "application/json", "referer": entry_url},
        )
        if int(csrf_resp.status_code or 0) != 200:
            raise OpenAIProtocolRegisterError(f"CSRF 请求失败 HTTP {csrf_resp.status_code}")
        try:
            csrf_token = str(csrf_resp.json().get("csrfToken") or "").strip()
        except Exception as exc:
            raise OpenAIProtocolRegisterError("CSRF 返回不是有效 JSON") from exc
        if not csrf_token:
            raise OpenAIProtocolRegisterError("CSRF 响应缺少 csrfToken")
        params = urlencode(
            {
                "prompt": "login",
                "ext-passkey-client-capabilities": "11111",
                "ext-oai-did": self.device_id,
                "auth_session_logging_id": self.auth_session_logging_id,
                # Supplying login_hint can route Gmail directly to Google/OTP.
                # Starting a blank signup session mirrors clicking
                # "Continue with password" after entering the email.
                # Existing-account checks must establish a login state.  Using
                # signup here can leave Auth0 on /create-account/password and
                # makes the later password/verify request an invalid auth step.
                "screen_hint": "login" if allow_existing else "signup",
            }
        )
        signin_resp = await s.post(
            f"{self.CHATGPT_URL}/api/auth/signin/openai?{params}",
            data={"callbackUrl": entry_url, "csrfToken": csrf_token, "json": "true"},
            headers={
                "accept": "application/json",
                "content-type": "application/x-www-form-urlencoded",
                "origin": self.CHATGPT_URL,
                "referer": entry_url,
            },
            allow_redirects=False,
        )
        if int(signin_resp.status_code or 0) >= 400:
            raise OpenAIProtocolRegisterError(f"启动密码优先 OAuth 失败 HTTP {signin_resp.status_code}")
        try:
            payload = signin_resp.json()
        except Exception:
            payload = {}
        location = str(payload.get("url") or "") if isinstance(payload, dict) else ""
        if not location:
            location = str(signin_resp.headers.get("location", "") or "")
        if not location:
            raise OpenAIProtocolRegisterError("密码优先 OAuth 未返回 authorize URL")
        final_url = await self._follow_redirect_chain(
            location,
            "password_first_bootstrap",
            entry_url,
        )
        self._sync_identity_cookies(s)
        current_url = final_url
        password_choice_attempted = False
        password_fallback_route = (
            '/log-in/password' if standard_login_entry and allow_existing
            else self._CREATE_PASSWORD_ROUTE
        )
        for _ in range(self._MAX_EMAIL_STATE_TRANSITIONS):
            split = urlsplit(self._safe_continue_url(current_url))
            route = split.path.rstrip("/") or "/"
            if route == self._CREATE_PASSWORD_ROUTE:
                return current_url
            if route in self._PASSWORD_ROUTES and not allow_existing:
                raise OpenAIProtocolRegisterError("该邮箱已存在密码账号，不能用于新注册")
            if route in self._PASSWORD_ROUTES:
                return current_url
            if route == self._OTP_ROUTE:
                if password_choice_attempted:
                    raise OpenAIProtocolRegisterError(
                        "点击 Continue with password 后仍未进入设置密码页；已在取码前终止"
                    )
                self._emit("协议注册：邮箱验证码页提供 Continue with password，正在切换密码注册")
                password_choice_attempted = True
                current_url = await self._follow_redirect_chain(
                    f"{self.BASE_URL}{password_fallback_route}",
                    "continue_with_password",
                    current_url,
                )
                self._sync_identity_cookies(s)
                continue
            if route not in self._FALLBACK_ROUTES:
                break
            self._emit("协议注册：当前未进入设置密码页，选择 Continue with password")
            screen_hint = (
                "login" if allow_existing
                else "signup" if route == "/create-account"
                else "login_or_signup"
            )
            result = await self.authorize_email(
                email,
                referer=current_url,
                screen_hint=screen_hint,
            )
            page = result.get("page") if isinstance(result.get("page"), dict) else {}
            page_payload = page.get("payload") if isinstance(page.get("payload"), dict) else {}
            auth_session = (
                result.get("oai-client-auth-session")
                if isinstance(result.get("oai-client-auth-session"), dict)
                else {}
            )
            verification_mode = str(
                page_payload.get("email_verification_mode")
                or auth_session.get("email_verification_mode")
                or ""
            ).strip().casefold()
            if verification_mode == "passwordless_login":
                password_fallback_route = "/log-in/password"
            continue_url = str(result.get("continue_url") or "").strip()
            if not continue_url:
                raise OpenAIProtocolRegisterError("密码注册 authorize/continue 缺少 continue_url")
            current_url = await self._follow_redirect_chain(
                continue_url,
                "password_first_authorize_email",
                current_url,
            )
            self._sync_identity_cookies(s)
        raise OpenAIProtocolRegisterError(
            f"密码注册未进入设置密码页面：{self._route(current_url)}"
        )

    def _sync_identity_cookies(self, session: requests.AsyncSession) -> None:
        """Keep oai-did and Sentinel identity aligned with the auth session."""
        cookie_device_id = ""
        for cookie in session.cookies.jar:
            if cookie.name in {"oai-did", "__Host-oai-did"}:
                cookie_device_id = str(cookie.value or "").strip()
                if cookie_device_id:
                    break
        if cookie_device_id and cookie_device_id != self.device_id:
            self.device_id = cookie_device_id
            update_sid = getattr(self.sentinel, "update_sid", None)
            if callable(update_sid):
                update_sid(self.device_id)
            else:
                self.sentinel.sid = self.device_id
        self.sentinel._device_id = self.device_id
        for domain in ("chatgpt.com", "auth.openai.com", ".openai.com"):
            try:
                session.cookies.set("oai-did", self.device_id, domain=domain, path="/")
            except (AttributeError, TypeError, ValueError):
                pass
        cookies = {c.name: c.value for c in session.cookies.jar}
        cookies["oai-did"] = self.device_id
        self.sentinel._cookies = cookies

    async def send_email_otp(self, referer: str = "") -> str:
        """Enter the password-signup OTP branch and preserve its redirect state."""
        s = await self._get_session()
        actual_referer = self._safe_continue_url(
            referer or f"{self.BASE_URL}{self._CREATE_PASSWORD_ROUTE}"
        )
        resp = await s.get(
            f"{self.BASE_URL}/api/accounts/email-otp/send",
            headers={
                "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
                "referer": actual_referer,
                "upgrade-insecure-requests": "1",
            },
            allow_redirects=False,
        )
        if int(resp.status_code or 0) not in {200, 204, 302}:
            data = await self._json_response(resp)
            self._raise_if_error("发送邮箱验证码", data)
            raise OpenAIProtocolRegisterError(f"发送邮箱验证码 HTTP {resp.status_code}")
        location = str(resp.headers.get("location", "") or "").strip()
        final_url = f"{self.BASE_URL}{self._OTP_ROUTE}"
        if location:
            final_url = await self._follow_redirect_chain(
                urljoin(f"{self.BASE_URL}/api/accounts/email-otp/send", location),
                "send_email_otp",
                actual_referer,
            )
        self._sync_identity_cookies(s)
        return final_url

    async def validate_email_otp(self, code: str) -> dict[str, Any]:
        s = await self._get_session()
        url = f"{self.BASE_URL}/api/accounts/email-otp/validate"
        referer = f"{self.BASE_URL}{self._OTP_ROUTE}"
        resp = await s.post(
            url,
            json={"code": str(code)},
            headers=self._common_headers(referer),
            allow_redirects=False,
        )
        data = await self._json_response(resp)
        self._raise_if_error("邮箱验证码验证", data)
        return data

    async def register_password_email(
        self,
        email: str,
        password: str,
        referer: str = "",
    ) -> dict[str, Any]:
        s = await self._get_session()
        actual_referer = self._safe_continue_url(
            referer or f"{self.BASE_URL}{self._CREATE_PASSWORD_ROUTE}"
        )
        headers = await self._sentinel_headers(
            self._common_headers(actual_referer),
            "username_password_create",
            actual_referer,
        )
        resp = await s.post(
            f"{self.BASE_URL}/api/accounts/user/register",
            json={"password": password, "username": email},
            headers=headers,
            allow_redirects=False,
        )
        data = await self._json_response(resp)
        self._raise_if_error("协议设置密码", data)
        return data

    async def create_account(self, name: str, birthdate: str) -> dict[str, Any]:
        s = await self._get_session()
        referer = f"{self.BASE_URL}/about-you"
        headers = await self._sentinel_headers(
            self._common_headers(referer),
            "oauth_create_account",
            referer,
            include_so=True,
        )
        resp = await s.post(
            f"{self.BASE_URL}/api/accounts/create_account",
            json={"name": name, "birthdate": birthdate},
            headers=headers,
            allow_redirects=False,
        )
        data = await self._json_response(resp)
        self._raise_if_error("创建账号资料", data)
        return data

    async def follow_continue_url(self, url: str) -> str:
        if not url:
            return ""
        safe_url = self._safe_continue_url(url)
        if urlsplit(safe_url).path.rstrip("/") == "/add-phone":
            return safe_url
        final_url = await self._follow_redirect_chain(safe_url, "continue")
        self._sync_identity_cookies(await self._get_session())
        return final_url

    @staticmethod
    def _login_page_type(data: dict[str, Any]) -> str:
        page = data.get("page") if isinstance(data.get("page"), dict) else {}
        return str(page.get("type") or data.get("page_type") or data.get("type") or "").strip()

    @classmethod
    def _find_totp_factor_id(cls, value: Any) -> str:
        if isinstance(value, dict):
            if str(value.get("factor_type") or value.get("type") or "").lower() == "totp":
                factor_id = str(value.get("id") or value.get("factor_id") or "").strip()
                if factor_id:
                    return factor_id
            for key in ("factor_id", "mfa_factor_id"):
                factor_id = str(value.get(key) or "").strip()
                if factor_id:
                    return factor_id
            for child in value.values():
                factor_id = cls._find_totp_factor_id(child)
                if factor_id:
                    return factor_id
        elif isinstance(value, list):
            for child in value:
                factor_id = cls._find_totp_factor_id(child)
                if factor_id:
                    return factor_id
        return ""

    @classmethod
    def _find_factor_id(cls, value: Any, factor_type: str) -> str:
        expected = str(factor_type or "").strip().casefold()
        if isinstance(value, dict):
            actual = str(value.get("factor_type") or value.get("type") or "").strip().casefold()
            if actual == expected:
                factor_id = str(value.get("id") or value.get("factor_id") or "").strip()
                if factor_id:
                    return factor_id
            for child in value.values():
                factor_id = cls._find_factor_id(child, expected)
                if factor_id:
                    return factor_id
        elif isinstance(value, list):
            for child in value:
                factor_id = cls._find_factor_id(child, expected)
                if factor_id:
                    return factor_id
        return ""

    async def _post_auth_json_with_retries(
        self,
        path: str,
        payload: dict[str, Any],
        referer: str,
        label: str,
        attempts: int = 3,
        sentinel_flow: str = "",
        include_so: bool = False,
    ) -> dict[str, Any]:
        errors: list[str] = []
        for attempt in range(1, attempts + 1):
            try:
                s = await self._get_session()
                headers = self._common_headers(referer)
                if sentinel_flow:
                    headers = await self._sentinel_headers(
                        headers,
                        sentinel_flow,
                        referer,
                        include_so=include_so,
                    )
                resp = await s.post(
                    f"{self.BASE_URL}{path}",
                    json=payload,
                    headers=headers,
                    allow_redirects=False,
                )
                data = await self._json_response(resp)
                self._raise_if_error(label, data)
                return data
            except OpenAIProtocolRegisterError:
                raise
            except Exception as exc:
                errors.append(type(exc).__name__)
                if attempt < attempts:
                    self._emit(f"{label}网络失败，保留会话重试 {attempt}/{attempts}")
                    await asyncio.sleep(attempt)
        raise OpenAIProtocolRegisterError(f"{label}网络失败：" + " | ".join(errors[-3:]))

    async def reset_password_with_email(self, new_password: str, mail_service: Any) -> None:
        if mail_service is None:
            raise OpenAIProtocolRegisterError("密码错误，且没有 iCloud 接码服务，无法重置密码")
        reset_url = f"{self.BASE_URL}/reset-password"
        await self.follow_continue_url(reset_url)
        baseline = await asyncio.to_thread(mail_service.get_current_code)
        submitted_at = time.time()
        self._emit("恢复已有账号：密码错误，正在发送密码重置验证码")
        send_data = await self._post_auth_json_with_retries(
            "/api/accounts/password/send-otp", {}, reset_url, "发送密码重置验证码"
        )
        continue_url = str(send_data.get("continue_url") or "").strip()
        if continue_url:
            await self.follow_continue_url(continue_url)
        elif self._login_page_type(send_data) == "email_otp_verification":
            await self.follow_continue_url(f"{self.BASE_URL}{self._OTP_ROUTE}")
        code = await asyncio.to_thread(
            mail_service.wait_for_code,
            baseline_code=baseline,
            timeout_seconds=180,
            submitted_at=submitted_at,
        )
        verify_data: dict[str, Any] = {}
        for code_attempt in range(1, 4):
            self._emit("恢复已有账号：正在验证密码重置邮件验证码")
            try:
                verify_data = await self._post_auth_json_with_retries(
                    "/api/accounts/email-otp/validate",
                    {"code": str(code).strip()},
                    f"{self.BASE_URL}{self._OTP_ROUTE}",
                    "验证密码重置验证码",
                    sentinel_flow="email_otp_validate",
                    include_so=True,
                )
                break
            except OpenAIProtocolRegisterError as exc:
                if "wrong_email_otp_code" not in str(exc).casefold() or code_attempt >= 3:
                    raise
                self._emit("恢复已有账号：验证码对应旧邮件，继续等待最新验证码")
                code = await asyncio.to_thread(
                    mail_service.wait_for_code,
                    baseline_code=str(code).strip(),
                    timeout_seconds=180,
                    submitted_at=submitted_at,
                )
        continue_url = str(verify_data.get("continue_url") or "").strip()
        if continue_url:
            await self.follow_continue_url(continue_url)
        elif self._login_page_type(verify_data) == "reset_password_new_password":
            await self.follow_continue_url(f"{self.BASE_URL}/reset-password/new-password")
        else:
            raise OpenAIProtocolRegisterError(
                f"验证密码重置验证码后未进入设置新密码页面：{self._login_page_type(verify_data) or 'unknown'}"
            )
        self._emit("恢复已有账号：正在设置新密码")
        reset_data = await self._post_auth_json_with_retries(
            "/api/accounts/password/reset",
            {"password": new_password},
            f"{self.BASE_URL}/reset-password/new-password",
            "设置新密码",
            sentinel_flow="password_reset",
        )
        continue_url = str(reset_data.get("continue_url") or "").strip()
        if continue_url:
            await self.follow_continue_url(continue_url)
        self._emit("恢复已有账号：密码已重置，准备重新登录")

    async def login_password(
        self,
        email: str,
        password: str,
        twofa_secret: str = "",
        mail_service: Any = None,
        *,
        standard_login_entry: bool = False,
    ) -> dict[str, Any]:
        self._logged_in_email = email.strip().casefold()
        self._emit("登录：输入邮箱")
        if standard_login_entry:
            current_url = await self.init_page_email_password_first(
                email, allow_existing=True, standard_login_entry=True,
            )
        else:
            current_url = await self.init_page_email_password_first(email, allow_existing=True)
        current_route = self._route(current_url)
        if current_route == self._CREATE_PASSWORD_ROUTE:
            raise OpenAIProtocolRegisterError(
                "login_route_mismatch: 登录入口误入创建账号密码页面，已在提交密码前停止"
            )
        if current_route not in self._PASSWORD_ROUTES:
            try:
                return await self.get_session_data()
            except Exception as exc:
                raise OpenAIProtocolRegisterError(
                    "login_route_mismatch: 登录入口未进入密码登录页"
                    f" ({current_route})，且当前会话尚未完成"
                ) from exc
        headers = await self._sentinel_headers(
            self._common_headers(current_url),
            "username_password_login",
            current_url,
        )
        s = await self._get_session()
        self._emit("登录：输入密码")
        resp = await s.post(
            f"{self.BASE_URL}/api/accounts/password/verify",
            json={"password": password},
            headers=headers,
            allow_redirects=False,
        )
        data = await self._json_response(resp)
        self._raise_if_error("密码登录", data)
        page_type = self._login_page_type(data)
        continue_url = str(data.get("continue_url") or "").strip()
        if page_type == "mfa_challenge":
            factor_type = "totp" if str(twofa_secret or "").strip() else "email"
            factor_id = self._find_factor_id(data, factor_type)
            if not factor_id:
                if factor_type == "email":
                    raise OpenAIProtocolRegisterError("账号已开启 2FA，但没有可用密钥或电子邮件恢复方式")
                raise OpenAIProtocolRegisterError("密码登录后未找到 TOTP factor_id")
            if factor_type == "email" and mail_service is None:
                raise OpenAIProtocolRegisterError("账号需要 2FA，虽支持电子邮件恢复，但没有可用的接码服务")
            mfa_url = continue_url or f"{self.BASE_URL}/mfa-challenge/{factor_id}"
            if continue_url:
                await self.follow_continue_url(continue_url)
            baseline = ""
            submitted_at = time.time()
            if factor_type == "email":
                baseline = await asyncio.to_thread(mail_service.get_current_code)
                self._emit("恢复已有账号：选择电子邮件进行二次验证")
            issue_data = await self._post_auth_json_with_retries(
                "/api/accounts/mfa/issue_challenge",
                {
                    "id": factor_id,
                    "type": factor_type,
                    "force_fresh_challenge": factor_type == "email",
                },
                mfa_url,
                "发起 2FA 验证",
            )
            if factor_type == "totp":
                self._emit("登录：输入 2FA 验证码")
                data = await self._verify_login_totp(twofa_secret, factor_id, mfa_url)
            else:
                code = await asyncio.to_thread(
                    mail_service.wait_for_code,
                    baseline_code=baseline,
                    timeout_seconds=180,
                    submitted_at=submitted_at,
                )
                data = await self._post_auth_json_with_retries(
                    "/api/accounts/mfa/verify",
                    {"id": factor_id, "type": factor_type, "code": str(code).strip()},
                    mfa_url,
                    "2FA 验证",
                )
            self._emit("登录：登录验证完成")
            continue_url = str(data.get("continue_url") or "").strip()
        if continue_url:
            await self.follow_continue_url(continue_url)
        return await self.get_session_data()

    async def _verify_login_totp(self, secret: str, factor_id: str, referer: str) -> dict[str, Any]:
        # Generate only for the actual clock window. A rejected code permits one
        # fresh-window retry, never a search over past/future clock offsets.
        for attempt in range(2):
            remaining = _totp_remaining()
            if remaining < 10:
                await asyncio.sleep(remaining + 0.25)
            try:
                code = _generate_totp(secret)
            except (ValueError, TypeError, base64.binascii.Error) as exc:
                raise OpenAIProtocolRegisterError("2FA 密钥格式错误，请核对 Base32 密钥") from exc
            submitted_window = int(time.time() // 30)
            try:
                return await self._post_auth_json_with_retries(
                    "/api/accounts/mfa/verify",
                    {"id": factor_id, "type": "totp", "code": code},
                    referer, "2FA 验证", attempts=1,
                )
            except OpenAIProtocolRegisterError as exc:
                if "incorrect_code" not in str(exc).casefold():
                    raise
                if attempt:
                    raise OpenAIProtocolRegisterError(
                        "2FA incorrect_code：下一时间窗口重试仍失败，请核对密钥与系统时钟同步"
                    ) from exc
                self._emit("2FA 验证码校验失败，等待下一时间窗口重试一次")
                wait = (submitted_window + 1) * 30 - time.time()
                if wait > 0:
                    await asyncio.sleep(wait + 0.25)
        raise OpenAIProtocolRegisterError("2FA 验证失败，请核对密钥与系统时钟同步")

    async def login_password_twofa(self, email: str, password: str, twofa_secret: str) -> dict[str, Any]:
        return await self.login_password(email, password, twofa_secret)

    async def replace_totp_mfa(self, access_token: str) -> str:
        token = str(access_token or "").strip()
        if not token:
            raise OpenAIProtocolRegisterError("替换 2FA 缺少 Access Token")
        s = await self._get_session()
        api_headers = {"accept": "application/json", "authorization": f"Bearer {token}"}
        info_resp = await s.get(f"{self.CHATGPT_URL}/backend-api/accounts/mfa_info", headers=api_headers)
        info = await self._json_response(info_resp)
        self._raise_if_error("读取现有 2FA", info)
        factor_ids: list[str] = []
        factors = info.get("factors") if isinstance(info.get("factors"), list) else []
        for factor in factors:
            if not isinstance(factor, dict):
                continue
            if str(factor.get("factor_type") or factor.get("type") or "").casefold() != "totp":
                continue
            factor_id = str(factor.get("id") or factor.get("factor_id") or "").strip()
            if factor_id:
                factor_ids.append(factor_id)
        if (info.get("mfa_enabled") or info.get("mfa_enabled_v2")) and not factor_ids:
            fallback_id = str(info.get("native_default_factor_id") or "").strip()
            if fallback_id:
                factor_ids.append(fallback_id)
        for factor_id in dict.fromkeys(factor_ids):
            self._emit("恢复已有账号：正在移除无法读取密钥的旧 2FA")
            resp = await s.post(
                f"{self.CHATGPT_URL}/backend-api/accounts/mfa/user/disable_in_house",
                json={"factor_id": factor_id},
                headers={**self._common_headers(f"{self.CHATGPT_URL}/#settings/Security"), **api_headers},
            )
            data = await self._json_response(resp)
            self._raise_if_error("移除旧 2FA", data)
        if not factor_ids and (info.get("mfa_enabled") or info.get("mfa_enabled_v2")):
            raise OpenAIProtocolRegisterError("账号存在未知 2FA，但服务端未返回可移除的 factor_id")
        return await self.enable_totp_mfa(token)

    async def get_session_data(self) -> dict[str, Any]:
        s = await self._get_session()
        errors: list[str] = []
        try:
            await self.warm_promo_entry()
        except Exception as exc:
            errors.append(f"promo warmup: {type(exc).__name__}")
        for attempt in range(1, 4):
            try:
                resp = await s.get(
                    f"{self.CHATGPT_URL}/api/auth/session",
                    headers={
                        "accept": "application/json",
                        "referer": self.PROMO_ENTRY_URL,
                        "connection": "close",
                    },
                )
                data = await self._json_response(resp)
                if data.get("accessToken"):
                    self._logged_in_session = data
                    return data
                errors.append(f"attempt {attempt}: path=/api/auth/session status={resp.status_code} accessToken_missing")
            except Exception as exc:
                errors.append(f"attempt {attempt}: path=/api/auth/session {type(exc).__name__}")
            if attempt < 3:
                self._emit(f"协议注册：获取 Token 失败，保留会话重试 {attempt}/3")
                await asyncio.sleep(1.5 * attempt)
        raise OpenAIProtocolRegisterError("获取 ChatGPT session/accessToken 失败：" + " | ".join(errors)[-700:])

    @staticmethod
    def _oauth_claims(token: str) -> dict[str, Any]:
        # Claims are hints for consistency checks, not signature verification.
        try:
            segment = token.split(".")[1]
            claims = json.loads(base64.urlsafe_b64decode(segment + "=" * (-len(segment) % 4)))
            return claims if isinstance(claims, dict) else {}
        except (ValueError, IndexError, TypeError):
            return {}

    @staticmethod
    def _oauth_path(url: str) -> str:
        path = urlsplit(url).path or "/"
        known = {"oauth", "authorize", "token", "choose-an-account", "workspace", "workspaces",
                 "organization", "organization-selection", "select-organization", "consent",
                 "sign-in-with-chatgpt", "codex", "api", "accounts", "session", "select",
                 "finish", "mfa-challenge", "log-in", "login", "password"}
        return "/".join(part if part in known or not part else "[id]" for part in path.split("/"))[:160]

    def _oauth_cookie_data(self) -> list[Any]:
        values: list[Any] = []
        if self.session is None:
            return values
        for cookie in self.session.cookies.jar:
            if cookie.name not in {"oai-client-auth-session", "consent_cookie", "oai-consent-cookie"}:
                continue
            raw = unquote(str(cookie.value or ""))
            values.extend(_oauth_json_values(raw))
            # A malformed header/signature must not hide a valid later segment.
            for segment in raw.split("."):
                try:
                    decoded = base64.urlsafe_b64decode(segment + "=" * (-len(segment) % 4)).decode("utf-8")
                    values.extend(_oauth_json_values(decoded))
                except (ValueError, UnicodeError):
                    continue
        return values

    def _oauth_page(self, response) -> tuple[list[dict[str, Any]], _OAuthHTML]:
        body = str(response.text or "")[:2_000_000]
        parser = _OAuthHTML()
        parser.feed(body)
        values = _oauth_json_values(body)
        for script in parser.scripts:
            values.extend(_oauth_json_values(script))
        objects: list[dict[str, Any]] = [form["fields"] for form in parser.forms]
        for value in values:
            objects.extend(_oauth_objects(value))
        return objects, parser

    @staticmethod
    def _oauth_next(response, objects: list[dict[str, Any]], parser: _OAuthHTML) -> str:
        location = str(response.headers.get("location") or "").strip()
        if location:
            return location
        for obj in objects:
            # Selection entries can each contain their own continuation. Those
            # URLs must be reached via an identity-bound selection POST.
            if any(key in obj for key in ("id", "session_id", "sessionId", "email", "user", "organization_id")):
                continue
            for key in ("continue_url", "continueUrl", "redirect_url", "redirectUrl", "callback_url"):
                value = obj.get(key)
                if isinstance(value, str) and value.strip():
                    return value.strip()
        # Only explicit automatic navigation is followed; arbitrary links and
        # scripts on a consent page are never treated as a grant of consent.
        for script in parser.scripts:
            match = re.search(
                r"(?:window\.)?location(?:\.href)?\s*=\s*(\"(?:[^\"\\]|\\.)*\")|"
                r"(?:window\.)?location\.(?:replace|assign)\(\s*(\"(?:[^\"\\]|\\.)*\")", script,
            )
            if match:
                try:
                    return str(json.loads(match.group(1) or match.group(2)))
                except ValueError:
                    pass
        for form in parser.forms:
            if form["method"] == "get" and urlsplit(form["action"]).path == "/auth/callback":
                return form["action"] + "?" + urlencode(form["fields"])
        return parser.links[0] if len(parser.links) == 1 else ""

    def _codex_session_id(self, objects: list[dict[str, Any]], parser: _OAuthHTML) -> str:
        expected_email = str(getattr(self, "_logged_in_email", "") or "").casefold()
        login = getattr(self, "_logged_in_session", {})
        known_session = str(login.get("session_id") or login.get("sessionId") or "")
        candidates: set[str] = set()
        for obj in objects + [form["fields"] for form in parser.forms]:
            user = obj.get("user") if isinstance(obj.get("user"), dict) else {}
            email = str(obj.get("email") or user.get("email") or obj.get("username") or "").strip().casefold()
            session_id = str(obj.get("session_id") or obj.get("sessionId") or "")
            if not session_id and str(obj.get("id") or "").startswith("us_"):
                session_id = str(obj["id"])
            if session_id and ((expected_email and email == expected_email) or (known_session and session_id == known_session and (not email or email == expected_email))):
                candidates.add(session_id)
        if known_session and known_session in candidates:
            return known_session
        if len(candidates) != 1:
            raise OpenAIProtocolRegisterError("Codex OAuth 账号选择缺少唯一的已登录邮箱/session 关联")
        return candidates.pop()

    def _codex_workspace_id(self, html: str = "", objects: list[dict[str, Any]] | None = None) -> str:
        if objects is None:
            objects = []
            for value in _oauth_json_values(html) + self._oauth_cookie_data():
                objects.extend(_oauth_objects(value))
        # Cookies can describe several logged-in accounts. Scope workspace
        # hints to the selected session/email before considering any ID.
        associated: list[dict[str, Any]] = []
        identity_bound = False
        email = str(getattr(self, "_logged_in_email", "") or "").casefold()
        selected_session = str(getattr(self, "_oauth_session_id", "") or "")
        for obj in objects:
            user = obj.get("user") if isinstance(obj.get("user"), dict) else {}
            candidate_email = str(obj.get("email") or user.get("email") or "").strip().casefold()
            candidate_session = str(obj.get("session_id") or obj.get("sessionId") or obj.get("id") or "")
            branch = list(_oauth_objects(obj))
            has_workspace = any(any(key in child for key in ("workspaces", "workspace_id", "workspaceId")) for child in branch)
            if has_workspace and (candidate_email or candidate_session.startswith("us_")):
                identity_bound = True
            if has_workspace and ((email and candidate_email == email) or
                    (selected_session and candidate_session == selected_session and (not candidate_email or candidate_email == email))):
                associated.extend(branch)
        if associated:
            objects = associated
        elif identity_bound:
            raise OpenAIProtocolRegisterError("Codex OAuth workspace 缺少已登录账号关联")
        candidates: set[str] = set()
        preferred = str(getattr(self, "_oauth_workspace_id", "") or "")
        current_ids: set[str] = set()
        for obj in objects:
            for key in ("selected_workspace_id", "current_workspace_id"):
                if isinstance(obj.get(key), str) and obj[key]:
                    current_ids.add(obj[key])
            for key in ("workspace_id", "workspaceId"):
                if isinstance(obj.get(key), str) and obj[key]:
                    candidates.add(obj[key])
            for item in obj.get("workspaces") or []:
                if isinstance(item, dict) and item.get("id"):
                    candidates.add(str(item["id"]))
        if preferred and preferred in candidates:
            return preferred
        if len(current_ids) == 1 and next(iter(current_ids)) in candidates:
            return next(iter(current_ids))
        if len(candidates) == 1:
            return candidates.pop()
        if len(candidates) > 1:
            raise OpenAIProtocolRegisterError("Codex OAuth workspace 选择存在多个候选，缺少当前会话关联")
        return ""

    def _codex_organization(self, objects: list[dict[str, Any]]) -> dict[str, str]:
        candidates: list[dict[str, Any]] = []
        for obj in objects:
            for key in ("organizations", "orgs"):
                candidates.extend(item for item in (obj.get(key) or []) if isinstance(item, dict))
        workspace_id = str(getattr(self, "_oauth_workspace_id", "") or "")
        linked = [item for item in candidates if workspace_id and str(item.get("workspace_id") or "") == workspace_id]
        if linked:
            candidates = linked
        elif workspace_id and any(item.get("workspace_id") for item in candidates):
            raise OpenAIProtocolRegisterError("Codex OAuth organization 与已选择 workspace 冲突")
        unique = {str(item.get("id") or item.get("organization_id") or ""): item for item in candidates}
        unique.pop("", None)
        if len(unique) != 1:
            raise OpenAIProtocolRegisterError("Codex OAuth organization 选择缺少唯一关联")
        org_id, org = next(iter(unique.items()))
        payload = {"org_id": org_id}
        projects = [item for item in (org.get("projects") or []) if isinstance(item, dict) and item.get("id")]
        defaults = [item for item in projects if item.get("is_default") is True]
        if len(defaults) == 1:
            projects = defaults
        if len(projects) == 1:
            payload["project_id"] = str(projects[0]["id"])
        elif len(projects) > 1:
            raise OpenAIProtocolRegisterError("Codex OAuth project 选择缺少唯一关联")
        return payload

    async def _codex_request(self, method: str, url: str, **kwargs):
        session = await self._get_session()
        try:
            return await getattr(session, method)(url, **kwargs)
        except Exception as exc:
            raise OpenAIProtocolRegisterError(
                f"Codex OAuth path={self._oauth_path(url)} transport_error={type(exc).__name__}"
            ) from exc

    async def _codex_action(self, kind: str, payload: dict[str, str], referer: str):
        path = f"/api/accounts/{kind}/select"
        response = await self._codex_request(
            "post", f"{self.BASE_URL}{path}", json=payload,
            headers=self._common_headers(referer), allow_redirects=False,
        )
        self._emit(f"Codex OAuth path={path} status={response.status_code}")
        if int(response.status_code or 0) >= 400:
            raise OpenAIProtocolRegisterError(f"Codex OAuth path={path} status={response.status_code}")
        return response

    async def acquire_codex_tokens(self) -> dict[str, Any]:
        """Follow authenticated OAuth documents/actions and validate the callback."""
        await self._get_session()
        verifier = base64.urlsafe_b64encode(secrets.token_bytes(64)).decode("ascii").rstrip("=")[:128]
        challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode("ascii")).digest()).decode("ascii").rstrip("=")
        state = secrets.token_urlsafe(24)
        redirect_uri = "http://localhost:1455/auth/callback"
        client_id = "app_EMoamEEZ73f0CkXaXp7hrann"
        authorize_params = {
            "client_id": client_id, "response_type": "code", "redirect_uri": redirect_uri,
            "scope": "openid email profile offline_access", "state": state,
            "code_challenge": challenge, "code_challenge_method": "S256",
            "id_token_add_organizations": "true", "codex_cli_simplified_flow": "true",
        }
        current = f"{self.BASE_URL}/oauth/authorize?{urlencode(authorize_params)}"
        referer = f"{self.CHATGPT_URL}/"
        response = None
        actions: set[tuple[str, str]] = set()
        visits: dict[str, int] = {}
        code = ""
        callback_origin = urlsplit(redirect_uri)
        self._oauth_workspace_id = ""
        self._oauth_session_id = ""
        last_status = 0
        for _ in range(40):
            split = urlsplit(current)
            if (split.scheme, split.netloc, split.path) == (callback_origin.scheme, callback_origin.netloc, callback_origin.path):
                query = parse_qs(split.query, keep_blank_values=True)
                states = query.get("state", [])
                codes = query.get("code", [])
                if split.fragment or len(states) != 1 or not hmac.compare_digest(states[0], state):
                    raise OpenAIProtocolRegisterError("Codex OAuth callback state 校验失败")
                if query.get("error") or len(codes) != 1 or not codes[0].strip():
                    raise OpenAIProtocolRegisterError("Codex OAuth callback 授权码缺失或授权失败")
                code = codes[0]
                break
            if split.scheme != "https" or split.netloc not in self._ALLOWED_REDIRECT_HOSTS or split.username or split.password:
                raise OpenAIProtocolRegisterError("Codex OAuth callback origin 或跳转 origin 校验失败")
            if response is None:
                visits[current] = visits.get(current, 0) + 1
                if visits[current] > 3:
                    raise OpenAIProtocolRegisterError(f"Codex OAuth 跳转循环 path={self._oauth_path(current)} status={last_status}")
                response = await self._codex_request(
                    "get", current, headers={"accept": "text/html,application/json", "referer": referer},
                    allow_redirects=False,
                )
            last_status = int(response.status_code or 0)
            self._emit(f"Codex OAuth path={self._oauth_path(current)} status={last_status}")
            if last_status >= 400:
                raise OpenAIProtocolRegisterError(f"Codex OAuth path={self._oauth_path(current)} status={last_status}")
            objects, parser = self._oauth_page(response)
            next_url = self._oauth_next(response, objects, parser)
            if next_url:
                referer, current = current, urljoin(current, unescape(next_url))
                response = None
                continue
            route = split.path.rstrip("/")
            page_types = {str(obj.get("type") or obj.get("page_type") or "") for obj in objects}
            has_organizations = any(isinstance(obj.get(key), list) and obj[key] for obj in objects for key in ("organizations", "orgs"))
            organization_page = ("organization_selection" in page_types or has_organizations
                                 or route in {"/organization", "/organization-selection", "/select-organization"})
            workspace_page = "workspace_selection" in page_types
            # Cookies provide identity/workspace context, never stage triggers.
            selection_objects = list(objects)
            for value in self._oauth_cookie_data():
                selection_objects.extend(_oauth_objects(value))
            kind, payload = "", {}
            if "account_selection" in page_types or (route == "/choose-an-account" and not organization_page and not workspace_page):
                self._oauth_session_id = self._codex_session_id(selection_objects, parser)
                kind, payload = "session", {"session_id": self._oauth_session_id}
            elif organization_page:
                kind, payload = "organization", self._codex_organization(objects)
            elif any(marker in route for marker in ("/workspace", "/consent", "/sign-in-with-chatgpt/")) or workspace_page:
                workspace_id = self._codex_workspace_id(objects=objects)
                if not workspace_id:
                    cookie_objects = []
                    for value in self._oauth_cookie_data():
                        cookie_objects.extend(_oauth_objects(value))
                    workspace_id = self._codex_workspace_id(objects=cookie_objects)
                if workspace_id:
                    self._oauth_workspace_id = workspace_id
                    kind, payload = "workspace", {"workspace_id": workspace_id}
            if not kind:
                raise OpenAIProtocolRegisterError(f"Codex OAuth 缺少后续跳转 path={self._oauth_path(current)} status={last_status}")
            action = (kind, json.dumps(payload, sort_keys=True))
            if action in actions:
                raise OpenAIProtocolRegisterError(f"Codex OAuth 选择循环 path={self._oauth_path(current)} status={last_status}")
            actions.add(action)
            response = await self._codex_action(kind, payload, current)
        if not code:
            raise OpenAIProtocolRegisterError(f"Codex OAuth 步数超限 path={self._oauth_path(current)} status={last_status}")
        token_response = await self._codex_request(
            "post", f"{self.BASE_URL}/oauth/token",
            data={"grant_type": "authorization_code", "client_id": client_id, "code": code,
                  "redirect_uri": redirect_uri, "code_verifier": verifier},
            headers={"accept": "application/json", "content-type": "application/x-www-form-urlencoded"},
            allow_redirects=False,
        )
        if int(token_response.status_code or 0) >= 400:
            raise OpenAIProtocolRegisterError(f"Codex OAuth path=/oauth/token status={token_response.status_code}")
        try:
            data = token_response.json()
        except Exception as exc:
            raise OpenAIProtocolRegisterError("Codex OAuth path=/oauth/token 响应格式错误") from exc
        if not isinstance(data, dict) or not data.get("access_token") or not data.get("refresh_token"):
            raise OpenAIProtocolRegisterError("Codex OAuth 未返回完整的 AT/RT")
        claims = self._oauth_claims(str(data["access_token"]))
        id_claims = self._oauth_claims(str(data.get("id_token") or ""))
        profile = claims.get("https://api.openai.com/profile") or {}
        token_email = str((profile.get("email") if isinstance(profile, dict) else "") or claims.get("email") or id_claims.get("email") or "").strip().casefold()
        expected_email = str(getattr(self, "_logged_in_email", "") or "").casefold()
        if expected_email and token_email and expected_email != token_email:
            raise OpenAIProtocolRegisterError("Codex OAuth token 邮箱与已登录账号冲突")
        auth = claims.get("https://api.openai.com/auth") or {}
        token_workspace = str(auth.get("chatgpt_account_id") or "") if isinstance(auth, dict) else ""
        if self._oauth_workspace_id and token_workspace and self._oauth_workspace_id != token_workspace:
            raise OpenAIProtocolRegisterError("Codex OAuth token workspace 与授权选择冲突")
        return data

    async def change_email(self, new_email: str, mail_service: Any, access_token: str = "") -> None:
        new_email = str(new_email or "").strip().lower()
        if not new_email or "@" not in new_email:
            raise OpenAIProtocolRegisterError("换绑缺少有效的新邮箱")
        if mail_service is None:
            raise OpenAIProtocolRegisterError("换绑缺少新邮箱验证码服务")
        referer = f"{self.CHATGPT_URL}/#settings/Account"
        headers = self._common_headers(referer)
        token = str(access_token or "").strip()
        if token:
            headers["authorization"] = f"Bearer {token}"
        s = await self._get_session()
        eligibility_resp = await s.get(f"{self.CHATGPT_URL}/backend-api/accounts/change_email/eligibility", headers=headers)
        eligibility = await self._json_response(eligibility_resp)
        self._raise_if_error("检查换绑资格", eligibility)
        if not eligibility.get("eligible"):
            raise OpenAIProtocolRegisterError("当前账号不允许换绑邮箱")
        self._emit(f"换绑：正在输入换绑邮箱 {new_email}")
        baseline = await asyncio.to_thread(mail_service.get_current_code)
        submitted_at = time.time()
        begin_resp = await s.post(
            f"{self.CHATGPT_URL}/backend-api/accounts/change_email/begin",
            json={"email": new_email}, headers=headers,
        )
        begin = await self._json_response(begin_resp)
        self._raise_if_error("发起换绑邮箱", begin)
        self._emit("换绑：已发送新邮箱验证码，等待验证码")
        code = await asyncio.to_thread(
            mail_service.wait_for_code,
            baseline_code=baseline,
            timeout_seconds=180,
            submitted_at=submitted_at,
        )
        self._emit("换绑：正在输入验证码并确认换绑")
        verify_resp = await s.post(
            f"{self.CHATGPT_URL}/backend-api/accounts/change_email/verify",
            json={"email": new_email, "code": str(code).strip()}, headers=headers,
        )
        verify = await self._json_response(verify_resp)
        self._raise_if_error("验证换绑邮箱", verify)
        self._emit("换绑：确认换绑完成")

    async def enable_totp_mfa(self, access_token: str = "") -> str:
        s = await self._get_session()
        api_headers = {"accept": "application/json"}
        token = str(access_token or "").strip()
        if token:
            api_headers["authorization"] = f"Bearer {token}"
        info_resp = await s.get(f"{self.CHATGPT_URL}/backend-api/accounts/mfa_info", headers=api_headers)
        info = await self._json_response(info_resp)
        if info.get("mfa_enabled") or info.get("mfa_enabled_v2"):
            raise OpenAIProtocolRegisterError("账号已开启 2FA，但本轮没有新 Secret")
        enroll_resp = await s.post(
            f"{self.CHATGPT_URL}/backend-api/accounts/mfa/enroll",
            json={"factor_type": "totp"},
            headers={**self._common_headers(f"{self.CHATGPT_URL}/#settings/Security"), **({"authorization": f"Bearer {token}"} if token else {})},
        )
        enroll = await self._json_response(enroll_resp)
        self._raise_if_error("2FA enroll", enroll)
        secret = str(enroll.get("secret") or "").strip().replace(" ", "")
        session_id = str(enroll.get("session_id") or "").strip()
        if not secret or not session_id:
            raise OpenAIProtocolRegisterError(f"2FA enroll 未返回 secret/session_id：{str(enroll)[:260]}")
        previous = ""
        for attempt in range(1, 4):
            while True:
                code = _generate_totp(secret)
                remain = _totp_remaining()
                if code != previous and remain >= 9:
                    break
                await asyncio.sleep(0.5 if remain >= 9 else max(1, remain + 1))
            previous = code
            verify_resp = await s.post(
                f"{self.CHATGPT_URL}/backend-api/accounts/mfa/user/activate_enrollment",
                json={"code": code, "factor_type": "totp", "session_id": session_id},
                headers={**self._common_headers(f"{self.CHATGPT_URL}/#settings/Security"), **({"authorization": f"Bearer {token}"} if token else {})},
            )
            verify = await self._json_response(verify_resp)
            if verify_resp.ok and verify.get("success"):
                # The activate response alone has occasionally been stale. A
                # second server-side read is the hard gate before exposing a
                # newly enrolled Secret to the registration task.
                try:
                    _generate_totp(secret)
                except Exception as exc:
                    raise OpenAIProtocolRegisterError("2FA Secret 格式无效") from exc
                confirm_errors: list[str] = []
                for confirm_attempt in range(1, 6):
                    try:
                        confirm_resp = await s.get(
                            f"{self.CHATGPT_URL}/backend-api/accounts/mfa_info",
                            headers=api_headers,
                            timeout=30,
                        )
                        confirm = await self._json_response(confirm_resp)
                        if confirm_resp.ok and (confirm.get("mfa_enabled") or confirm.get("mfa_enabled_v2")):
                            return secret
                        confirm_errors.append(str(confirm)[:180])
                    except Exception as exc:
                        confirm_errors.append(str(exc)[:180])
                    if confirm_attempt < 5:
                        await asyncio.sleep(confirm_attempt)
                # activate_enrollment already returned success. Preserve the
                # newly generated secret instead of losing it because the
                # read-after-write confirmation endpoint temporarily timed out.
                self._emit(
                    "协议注册：2FA 激活已成功，确认接口暂时不可用，保留本轮 Secret："
                    + " | ".join(confirm_errors[-2:])
                )
                return secret
            if attempt >= 3:
                raise OpenAIProtocolRegisterError(f"2FA activate 失败：{str(verify)[:260]}")
        return secret


def _normalize_microsoft_auth_mode(value: str) -> str:
    return "password_twofa" if str(value or "").strip().lower() in {"password_twofa", "password+2fa", "password_2fa"} else "otp_only"


async def _run_microsoft_otp_only_registration(
    email: str,
    mail_service: Any,
    on_status: StatusCallback | None,
    proxy: str,
    otp_timeout_seconds: int,
    impersonate: str,
) -> ProtocolRegisterResult:
    """Create an OTP-only Microsoft account, rebuilding the OAuth state when it expires."""
    name = _random_name()
    birthdate = _random_birthdate()
    fingerprint = _registration_fingerprint(proxy, impersonate)
    device_id = str(uuid.uuid4())
    client = OpenAIProtocolRegisterClient(
        proxy=proxy,
        on_status=on_status,
        impersonate=impersonate,
        fingerprint=fingerprint,
        device_id=device_id,
    )
    try:
        for profile_attempt in range(1, 4):
            try:
                baseline = ""
                try:
                    baseline = await asyncio.to_thread(mail_service.get_current_code)
                except Exception:
                    pass
                # Graph uses Unix timestamps.  Do not use time.monotonic() here,
                # otherwise historical mailbox messages can pass the new-mail check.
                submitted_at = time.time()
                start_result: EmailRegistrationStart | None = None
                for init_attempt in range(1, 4):
                    try:
                        start_result = await client.init_page_email(email)
                        break
                    except Exception as exc:
                        if init_attempt >= 3:
                            raise OpenAIProtocolRegisterError(f"初始化 Microsoft 邮箱会话失败：{exc}") from exc
                        if on_status:
                            on_status(f"协议注册：Microsoft 会话初始化失败，重试 {init_attempt}/3：{exc}")
                        await client.close()
                        client = OpenAIProtocolRegisterClient(
                            proxy=proxy,
                            on_status=on_status,
                            impersonate=impersonate,
                            fingerprint=fingerprint,
                            device_id=device_id,
                        )
                        await asyncio.sleep(1.5 * init_attempt)
                if start_result is None:
                    raise OpenAIProtocolRegisterError("Microsoft 邮箱 OAuth 未返回状态")
                if start_result.state != "otp_requested":
                    raise OpenAIProtocolRegisterError(
                        f"Microsoft 免密码分支未进入验证码状态：{start_result.state} ({start_result.route})"
                    )
                if on_status:
                    on_status(f"协议注册：Microsoft OAuth 路由 {start_result.route}，等待本轮新验证码")
                try:
                    code = await asyncio.to_thread(
                        mail_service.wait_for_code,
                        baseline_code=baseline,
                        timeout_seconds=otp_timeout_seconds,
                        submitted_at=submitted_at,
                    )
                except TypeError:
                    code = await asyncio.to_thread(mail_service.wait_for_code, baseline, otp_timeout_seconds)
                code = str(code or "").strip()
                if not code:
                    raise OpenAIProtocolRegisterError("邮箱 API 未返回验证码")
                if on_status:
                    on_status("协议注册：提交邮箱验证码")
                otp_result = await client.validate_email_otp(code)
                continue_url = str(otp_result.get("continue_url") or "").strip()
                if continue_url:
                    await client.follow_continue_url(continue_url)
                if on_status:
                    on_status("协议注册：邮箱验证通过，创建账号资料")
                create_result = await client.create_account(name, birthdate)
                if create_result.get("continue_url"):
                    await client.follow_continue_url(str(create_result.get("continue_url")))
                if on_status:
                    on_status("协议注册：获取 ChatGPT accessToken")
                session_data = await client.get_session_data()
                account = session_data.get("account") if isinstance(session_data.get("account"), dict) else {}
                if on_status:
                    on_status("协议注册：微软邮箱验证码登录模式，不设置密码和 2FA")
                return ProtocolRegisterResult(
                    email=email,
                    password="",
                    access_token=str(session_data.get("accessToken") or ""),
                    refresh_token=str(session_data.get("refreshToken") or session_data.get("refresh_token") or ""),
                    id_token=str(session_data.get("idToken") or session_data.get("id_token") or ""),
                    account_id=str(account.get("id") or session_data.get("account_id") or ""),
                    token_expires_at=str(session_data.get("expires") or ""),
                    plan_type=str(account.get("planType") or account.get("plan_type") or "free"),
                    raw_session=session_data,
                    device_id=client.device_id,
                    user_agent=str(getattr(client, "browser_user_agent", "") or client.sentinel.user_agent),
                )
            except Exception as exc:
                detail = str(exc).casefold()
                state_expired = "invalid_auth_step" in detail or "invalid_state" in detail
                if not state_expired or profile_attempt >= 3:
                    raise
                if on_status:
                    on_status(f"协议注册：账号资料状态失效，重建会话并重新创建资料 {profile_attempt}/3")
                await client.close()
                client = OpenAIProtocolRegisterClient(
                    proxy=proxy,
                    on_status=on_status,
                    impersonate=impersonate,
                    fingerprint=fingerprint,
                    device_id=device_id,
                )
                await asyncio.sleep(1.5 * profile_attempt)
    finally:
        try:
            await client.close()
        except Exception as close_exc:
            if on_status:
                on_status(f"协议注册：关闭会话忽略异常：{close_exc}")


async def _run_protocol_registration_async(
    email: str,
    password: str,
    mail_service: Any,
    on_status: StatusCallback | None = None,
    proxy: str = "",
    otp_timeout_seconds: int = 60,
    microsoft_auth_mode: str = "otp_only",
    impersonate: str = "chrome146",
) -> ProtocolRegisterResult:
    microsoft_otp_only = _is_microsoft_email(email) and _normalize_microsoft_auth_mode(microsoft_auth_mode) == "otp_only"
    if microsoft_otp_only:
        if on_status:
            on_status("Protocol version: provider-branch-20260725-otp-rebuild-1")
            on_status("协议注册：进入 Microsoft 邮箱验证码登录（不设密码 / 不绑 2FA）")
        return await _run_microsoft_otp_only_registration(email, mail_service, on_status, proxy, otp_timeout_seconds, impersonate)

    fingerprint = _registration_fingerprint(proxy, impersonate)
    device_id = str(uuid.uuid4())
    client = OpenAIProtocolRegisterClient(
        proxy=proxy,
        on_status=on_status,
        impersonate=impersonate,
        fingerprint=fingerprint,
        device_id=device_id,
    )
    name = _random_name()
    birthdate = _random_birthdate()
    try:
        if on_status:
            on_status("Protocol version: provider-branch-20260722-1")
            on_status("协议注册：进入密码 + 2FA")
        baseline = ""
        try:
            baseline = await asyncio.to_thread(mail_service.get_current_code)
        except Exception:
            baseline = ""
        submitted_at = time.time()
        password_registered = False
        for password_attempt in range(1, 4):
            try:
                password_url = await client.init_page_email_password_first(email)
            except Exception as exc:
                detail = str(exc).casefold()
                email_unusable = any(
                    marker in detail
                    for marker in (
                        "accounts.google.com",
                        "已存在密码账号",
                    )
                )
                if email_unusable:
                    mailbox_name = "Gmail" if _email_domain(email) == "gmail.com" else "邮箱"
                    raise OpenAIProtocolRegisterError(f"该 {mailbox_name} 已关联现有账号，无法注册：{exc}") from exc
                if password_attempt >= 3:
                    raise OpenAIProtocolRegisterError(f"初始化密码注册会话失败：{exc}") from exc
                if on_status:
                    on_status(f"协议注册：密码注册会话初始化失败，重试 {password_attempt}/3：{exc}")
                await client.close()
                client = OpenAIProtocolRegisterClient(
                    proxy=proxy,
                    on_status=on_status,
                    impersonate=impersonate,
                    fingerprint=fingerprint,
                    device_id=device_id,
                )
                await asyncio.sleep(1.5 * password_attempt)
                continue
            if client._route(password_url) == client._OTP_ROUTE:
                raise OpenAIProtocolRegisterError(
                    "Continue with password 未进入设置密码页；已在取码前终止，避免创建无密码账号"
                )
            try:
                if on_status:
                    on_status(f"协议注册：先设置密码，尝试 {password_attempt}/3")
                password_result = await client.register_password_email(
                    email,
                    password,
                    password_url,
                )
            except Exception as exc:
                detail = str(exc).casefold()
                retryable_state = "invalid_state" in detail or "invalid_auth_step" in detail
                if not retryable_state or password_attempt >= 3:
                    raise
                if on_status:
                    on_status(f"协议注册：密码状态失效，使用新设备身份重建 OAuth 会话 {password_attempt}/3")
                await client.close()
                fingerprint = _registration_fingerprint(proxy, impersonate)
                device_id = str(uuid.uuid4())
                client = OpenAIProtocolRegisterClient(
                    proxy=proxy,
                    on_status=on_status,
                    impersonate=impersonate,
                    fingerprint=fingerprint,
                    device_id=device_id,
                )
                await asyncio.sleep(1.5 * password_attempt)
                continue
            password_registered = True
            continue_url = str(password_result.get("continue_url") or "").strip()
            if not continue_url:
                raise OpenAIProtocolRegisterError("设置密码成功后响应缺少邮箱验证地址")
            password_next_url = await client.follow_continue_url(continue_url)
            if client._route(password_next_url) != client._OTP_ROUTE:
                raise OpenAIProtocolRegisterError(
                    f"设置密码后未进入邮箱验证码页：{client._route(password_next_url)}"
                )
            break
        if not password_registered:
            raise OpenAIProtocolRegisterError("密码注册未完成")

        if on_status:
            on_status("协议注册：等待邮箱验证码")
        code = ""
        otp_errors: list[str] = []
        for otp_attempt in range(1, 3):
            try:
                try:
                    code = await asyncio.to_thread(
                        mail_service.wait_for_code,
                        baseline_code=baseline,
                        timeout_seconds=otp_timeout_seconds,
                        submitted_at=submitted_at,
                    )
                except TypeError:
                    code = await asyncio.to_thread(mail_service.wait_for_code, baseline, otp_timeout_seconds)
                code = str(code or "").strip()
                if code:
                    break
                otp_errors.append("邮箱 API 未返回验证码")
            except Exception as exc:
                if "cancel" in str(exc).casefold() or "取消" in str(exc):
                    raise
                otp_errors.append(str(exc)[:240])
            if otp_attempt == 1:
                if on_status:
                    on_status("协议注册：首次等待验证码超时，重新发送验证码后再等待一次")
                try:
                    await client.send_email_otp(f"{client.BASE_URL}{client._OTP_ROUTE}")
                except Exception as resend_exc:
                    otp_errors.append(f"重新发送验证码失败：{resend_exc}")
        if not code:
            mailbox_name = "iCloud" if _email_domain(email) in {"icloud.com", "me.com", "mac.com"} else "邮箱"
            raise OpenAIProtocolRegisterError(
                f"等待 {mailbox_name} 验证码超时：" + " | ".join(otp_errors[-3:])
            )
        if on_status:
            on_status("协议注册：提交邮箱验证码")
        try:
            otp_result = await client.validate_email_otp(code)
        except Exception as exc:
            raise OpenAIProtocolRegisterError(f"提交邮箱验证码阶段失败：{exc}") from exc
        continue_url = str(otp_result.get("continue_url") or "").strip()
        post_otp_url = continue_url
        if continue_url:
            try:
                post_otp_url = await client.follow_continue_url(continue_url)
            except Exception as exc:
                raise OpenAIProtocolRegisterError(f"邮箱验证码后 OAuth 跳转失败：{exc}") from exc
        if on_status:
            on_status("协议注册：邮箱验证通过，创建账号资料")
        try:
            create_result = await client.create_account(name, birthdate)
        except Exception as exc:
            raise OpenAIProtocolRegisterError(f"创建账号资料阶段失败：{exc}") from exc
        if create_result.get("continue_url"):
            try:
                await client.follow_continue_url(str(create_result.get("continue_url")))
            except Exception as exc:
                raise OpenAIProtocolRegisterError(f"创建资料后 OAuth 跳转失败：{exc}") from exc
        if on_status:
            on_status("协议注册：获取 ChatGPT accessToken")
        session_data = await client.get_session_data()
        account = session_data.get("account") if isinstance(session_data.get("account"), dict) else {}
        partial_result = ProtocolRegisterResult(
            email=email,
            password=password if password_registered else "",
            access_token=str(session_data.get("accessToken") or ""),
            refresh_token=str(session_data.get("refreshToken") or session_data.get("refresh_token") or ""),
            id_token=str(session_data.get("idToken") or session_data.get("id_token") or ""),
            account_id=str(account.get("id") or session_data.get("account_id") or ""),
            token_expires_at=str(session_data.get("expires") or ""),
            plan_type=str(account.get("planType") or account.get("plan_type") or "free"),
            raw_session=session_data,
            device_id=client.device_id,
            user_agent=str(getattr(client, "browser_user_agent", "") or client.sentinel.user_agent),
        )
        if on_status:
            on_status("协议注册：强制开启并验证 2FA")
        try:
            twofa_secret = await client.enable_totp_mfa(partial_result.access_token)
        except Exception as exc:
            raise OpenAIProtocolTwofaSetupError(f"2FA 设置失败，可直接重试 2FA：{str(exc)[:260]}", partial_result) from exc
        return ProtocolRegisterResult(
            email=partial_result.email,
            password=partial_result.password,
            twofa_secret=twofa_secret,
            access_token=partial_result.access_token,
            refresh_token=partial_result.refresh_token,
            id_token=partial_result.id_token,
            account_id=partial_result.account_id,
            token_expires_at=partial_result.token_expires_at,
            plan_type=partial_result.plan_type,
            raw_session=session_data,
            device_id=partial_result.device_id,
            user_agent=partial_result.user_agent,
        )
    finally:
        try:
            await client.close()
        except Exception as close_exc:
            if on_status:
                on_status(f"协议注册：关闭会话忽略异常：{close_exc}")


def run_protocol_registration(
    email: str,
    password: str,
    mail_service: Any,
    on_status: StatusCallback | None = None,
    proxy: str = "",
    otp_timeout_seconds: int = 60,
    microsoft_auth_mode: str = "otp_only",
    impersonate: str = "firefox147",
) -> ProtocolRegisterResult:
    return asyncio.run(
        _run_protocol_registration_async(
            email=email,
            password=password,
            mail_service=mail_service,
            on_status=on_status,
            proxy=proxy,
            otp_timeout_seconds=otp_timeout_seconds,
            microsoft_auth_mode=microsoft_auth_mode,
            impersonate=impersonate,
        )
    )


async def _recover_protocol_session_async(
    email: str,
    password: str,
    twofa_secret: str,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
    acquire_sub2api: bool = False,
) -> dict[str, Any]:
    if not email or not password or not twofa_secret:
        raise OpenAIProtocolRegisterError("获取 AT 需要邮箱、密码和 2FA 密钥")
    client = OpenAIProtocolRegisterClient(proxy=proxy, on_status=on_status, impersonate=impersonate)
    try:
        if on_status:
            on_status("正在使用密码和 2FA 登录获取 AT")
        session_data = await client.login_password_twofa(email, password, twofa_secret)
        try:
            if not acquire_sub2api:
                return session_data
            if on_status:
                on_status("登录成功，正在获取 Sub2API OAuth 凭证")
            oauth_tokens = await client.acquire_codex_tokens()
            oauth_access_token = str(oauth_tokens.get("access_token") or "")
            try:
                segment = oauth_access_token.split(".")[1]
                claims = json.loads(
                    base64.urlsafe_b64decode(segment + "=" * (-len(segment) % 4)).decode("utf-8")
                )
                profile = claims.get("https://api.openai.com/profile") if isinstance(claims, dict) else {}
                token_email = str(
                    (profile.get("email") if isinstance(profile, dict) else "") or claims.get("email") or ""
                ).strip()
            except Exception:
                token_email = ""
            if token_email and token_email.casefold() != email.strip().casefold():
                raise OpenAIProtocolRegisterError(
                    f"Sub2API OAuth 账号不匹配：期望 {email}，实际 {token_email}"
                )
            session_data.update({
                "accessToken": str(oauth_access_token or session_data.get("accessToken") or ""),
                "refreshToken": str(oauth_tokens.get("refresh_token") or ""),
                "idToken": str(oauth_tokens.get("id_token") or session_data.get("idToken") or ""),
            })
        except Exception as exc:
            if on_status:
                on_status(f"Session 获取成功，未取得 Sub2API RT：{str(exc)[:160]}")
        return session_data
    finally:
        await client.close()


def recover_protocol_session(
    email: str,
    password: str,
    twofa_secret: str,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
    acquire_sub2api: bool = False,
) -> dict[str, Any]:
    return asyncio.run(
        _recover_protocol_session_async(
            email=email,
            password=password,
            twofa_secret=twofa_secret,
            proxy=proxy,
            on_status=on_status,
            impersonate=impersonate,
            acquire_sub2api=acquire_sub2api,
        )
    )


async def _rebind_protocol_account_async(
    old_email: str,
    new_email: str,
    password: str,
    twofa_secret: str,
    mail_service: Any,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
) -> dict[str, Any]:
    client = OpenAIProtocolRegisterClient(proxy=proxy, on_status=on_status, impersonate=impersonate)
    try:
        if on_status:
            on_status("换绑：正在使用原邮箱、密码和 2FA 登录")
        try:
            session_data = await client.login_password(old_email, password, twofa_secret)
        except Exception as exc:
            if not proxy or "invalid_username_or_password" not in str(exc).casefold():
                raise
            if on_status:
                on_status("换绑：代理返回密码错误，正在直连复核")
            await client.close()
            proxy = ""
            for direct_attempt in range(1, 4):
                client = OpenAIProtocolRegisterClient(
                    proxy=proxy,
                    on_status=on_status,
                    impersonate=impersonate,
                )
                try:
                    session_data = await client.login_password(old_email, password, twofa_secret)
                    break
                except Exception as direct_exc:
                    if (
                        "invalid_username_or_password" not in str(direct_exc).casefold()
                        or direct_attempt >= 3
                    ):
                        raise
                    await client.close()
                    if on_status:
                        on_status(f"换绑：直连认证不稳定，重建 Session {direct_attempt + 1}/3")
        access_token = str(session_data.get("accessToken") or session_data.get("access_token") or "").strip()
        if not access_token:
            session_data = await client.get_session_data()
            access_token = str(session_data.get("accessToken") or session_data.get("access_token") or "").strip()
        if not access_token:
            raise OpenAIProtocolRegisterError("原账号登录成功但没有返回 Access Token")
        if on_status:
            on_status("换绑：正在提交新邮箱并等待验证码")
        await client.change_email(new_email, mail_service, access_token)
    finally:
        await client.close()
    if on_status:
        on_status("换绑：正在使用新邮箱重新登录获取 Session")
    result = await _recover_protocol_session_async(
        new_email, password, twofa_secret, proxy=proxy,
        on_status=on_status, impersonate=impersonate,
    )
    if on_status:
        on_status("换绑：获取新 Session")
    return result


def rebind_protocol_account(
    old_email: str,
    new_email: str,
    password: str,
    twofa_secret: str,
    mail_service: Any,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
) -> dict[str, Any]:
    return asyncio.run(_rebind_protocol_account_async(
        old_email, new_email, password, twofa_secret, mail_service,
        proxy=proxy, on_status=on_status, impersonate=impersonate,
    ))


def _result_from_session(
    email: str,
    password: str,
    twofa_secret: str,
    session_data: dict[str, Any],
) -> ProtocolRegisterResult:
    account = session_data.get("account") if isinstance(session_data.get("account"), dict) else {}
    return ProtocolRegisterResult(
        email=email,
        password=password,
        twofa_secret=twofa_secret,
        access_token=str(session_data.get("accessToken") or ""),
        refresh_token=str(session_data.get("refreshToken") or session_data.get("refresh_token") or ""),
        id_token=str(session_data.get("idToken") or session_data.get("id_token") or ""),
        account_id=str(account.get("id") or session_data.get("account_id") or ""),
        token_expires_at=str(session_data.get("expires") or ""),
        plan_type=str(account.get("planType") or account.get("plan_type") or "free"),
        raw_session=session_data,
    )


async def _recover_existing_password_account_async(
    email: str,
    password: str,
    twofa_secret: str = "",
    mail_service: Any = None,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
) -> ProtocolRegisterResult:
    if not email or not password:
        raise OpenAIProtocolRegisterError("恢复已有账号需要邮箱和密码")
    client = OpenAIProtocolRegisterClient(proxy=proxy, on_status=on_status, impersonate=impersonate)
    try:
        if on_status:
            on_status("恢复已有账号：正在使用邮箱和密码单独登录")
        try:
            session_data = await client.login_password(email, password, twofa_secret, mail_service)
        except Exception as exc:
            if "invalid_username_or_password" not in str(exc).casefold():
                raise
            reset_errors: list[str] = []
            reset_completed = False
            for reset_attempt in range(1, 4):
                try:
                    await client.reset_password_with_email(password, mail_service)
                    reset_completed = True
                    break
                except Exception as reset_exc:
                    detail = str(reset_exc)
                    reset_errors.append(detail[:300])
                    retryable = "invalid_state" in detail.casefold() or "wrong_email_otp_code" in detail.casefold()
                    if not retryable or reset_attempt >= 3:
                        raise OpenAIProtocolRegisterError(
                            "密码重置失败：" + " | ".join(reset_errors[-3:])
                        ) from reset_exc
                    if on_status:
                        on_status(f"恢复已有账号：密码重置会话失效，重建登录会话重试 {reset_attempt}/3")
                    await client.close()
                    client = OpenAIProtocolRegisterClient(
                        proxy=proxy,
                        on_status=on_status,
                        impersonate=impersonate,
                    )
                    try:
                        await client.login_password(email, password, "", mail_service)
                    except Exception as login_retry_exc:
                        if "invalid_username_or_password" not in str(login_retry_exc).casefold():
                            raise
            if not reset_completed:
                raise OpenAIProtocolRegisterError("密码重置未完成")
            await client.close()
            client = OpenAIProtocolRegisterClient(
                proxy=proxy,
                on_status=on_status,
                impersonate=impersonate,
            )
            session_data = await client.login_password(email, password, "", mail_service)
        result = _result_from_session(email, password, twofa_secret, session_data)
        if not result.access_token:
            raise OpenAIProtocolRegisterError("已有账号登录成功，但 Session 未返回 Access Token")
        if not result.twofa_secret:
            if on_status:
                on_status("恢复已有账号：登录成功，正在替换并保存 2FA")
            try:
                result.twofa_secret = await client.replace_totp_mfa(result.access_token)
            except Exception as exc:
                raise OpenAIProtocolTwofaSetupError(
                    f"已有账号登录成功，但 2FA 设置失败：{str(exc)[:260]}",
                    result,
                ) from exc
        return result
    finally:
        try:
            await client.close()
        except Exception:
            pass


def recover_existing_password_account(
    email: str,
    password: str,
    twofa_secret: str = "",
    mail_service: Any = None,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
) -> ProtocolRegisterResult:
    return asyncio.run(
        _recover_existing_password_account_async(
            email=email,
            password=password,
            twofa_secret=twofa_secret,
            mail_service=mail_service,
            proxy=proxy,
            on_status=on_status,
            impersonate=impersonate,
        )
    )

async def _retry_protocol_twofa_async(
    access_token: str,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "firefox147",
) -> str:
    token = str(access_token or "").strip()
    if not token:
        raise OpenAIProtocolRegisterError("2FA 重试缺少 Access Token")
    client = OpenAIProtocolRegisterClient(proxy=proxy, on_status=on_status, impersonate=impersonate)
    try:
        if on_status:
            on_status("协议注册：正在重新设置 2FA")
        return await client.enable_totp_mfa(token)
    finally:
        try:
            await client.close()
        except Exception:
            pass


def retry_protocol_twofa(
    access_token: str,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "chrome142",
) -> str:
    return asyncio.run(
        _retry_protocol_twofa_async(
            access_token=access_token,
            proxy=proxy,
            on_status=on_status,
            impersonate=impersonate,
        )
    )


async def _replace_protocol_twofa_async(
    access_token: str,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "chrome142",
) -> str:
    token = str(access_token or "").strip()
    if not token:
        raise OpenAIProtocolRegisterError("替换 2FA 缺少 Access Token")
    client = OpenAIProtocolRegisterClient(proxy=proxy, on_status=on_status, impersonate=impersonate)
    try:
        if on_status:
            on_status("正在通过 Access Token 绑定/替换 2FA")
        return await client.replace_totp_mfa(token)
    finally:
        try:
            await client.close()
        except Exception:
            pass


def replace_protocol_twofa(
    access_token: str,
    proxy: str = "",
    on_status: StatusCallback | None = None,
    impersonate: str = "chrome142",
) -> str:
    return asyncio.run(
        _replace_protocol_twofa_async(
            access_token=access_token,
            proxy=proxy,
            on_status=on_status,
            impersonate=impersonate,
        )
    )
