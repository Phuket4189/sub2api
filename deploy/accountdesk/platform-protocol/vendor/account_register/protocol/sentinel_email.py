"""Sentinel token provider used by the ChatGPT email/phone protocols.

The provider keeps one registration identity (session, device id, SDK sid and
browser environment) for the whole task.  A protected request obtains one
Sentinel challenge and derives both headers from that challenge:

* ``openai-sentinel-token``: ``p/t/c/id/flow``
* ``openai-sentinel-so-token``: ``so/c/id/flow``

Turnstile and session-observer programs are executed by the bundled SDK in the
Node VM.  No browser runtime is required.
"""

from __future__ import annotations

import asyncio
import base64
import json
import os
import random
import shutil
import sys
import re
import subprocess
import time
import uuid
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Optional

from curl_cffi import requests

from ..browser_fingerprints import BrowserFingerprint


ROOT_DIR = Path(__file__).resolve().parents[1]
VM_RUNNER = ROOT_DIR / "vm_runner.cjs"
SDK_PATH = ROOT_DIR / "sentinel_sdk.js"
SENTINEL_HOST = os.environ.get("OPENAI_SENTINEL_HOST", "https://chatgpt.com").rstrip("/")
SENTINEL_VERSION = os.environ.get("OPENAI_SENTINEL_VERSION", "20260810913b").strip() or "20260810913b"
DEFAULT_SDK_URL = f"{SENTINEL_HOST}/sentinel/{SENTINEL_VERSION}/sdk.js"
DEFAULT_FRAME_URL = f"{SENTINEL_HOST}/backend-api/sentinel/frame.html?sv={SENTINEL_VERSION}"
DEFAULT_BACKEND_URL = f"{SENTINEL_HOST}/backend-api/sentinel/req"


def _resolve_node_binary() -> str:
    configured = str(os.environ.get("OPENAI_SENTINEL_NODE") or "").strip().strip('"')
    if configured:
        resolved = shutil.which(configured)
        if resolved:
            return resolved
        raise FileNotFoundError(
            f"OPENAI_SENTINEL_NODE does not point to an executable: {configured}"
        )
    candidates: list[Path] = []
    if sys.platform == "win32":
        candidates.extend([
            ROOT_DIR / "runtime" / "node16" / "node.exe",
            ROOT_DIR / "runtime" / "node16" / "bin" / "node.exe",
            Path(os.environ.get("ProgramFiles", r"C:\Program Files")) / "nodejs" / "node.exe",
        ])
        program_files_x86 = os.environ.get("ProgramFiles(x86)")
        if program_files_x86:
            candidates.append(Path(program_files_x86) / "nodejs" / "node.exe")
    elif sys.platform.startswith("linux"):
        candidates.append(ROOT_DIR / "runtime" / "node16" / "bin" / "node")
    for candidate in candidates:
        resolved = shutil.which(str(candidate))
        if resolved:
            return resolved
    resolved = shutil.which("node")
    if resolved:
        return resolved
    raise FileNotFoundError("No compatible Node.js executable found; set OPENAI_SENTINEL_NODE")
DEFAULT_FIREFOX_USER_AGENT = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:144.0) "
    "Gecko/20100101 Firefox/144.0"
)
DEFAULT_CHROME_USER_AGENT = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
    "AppleWebKit/537.36 (KHTML, like Gecko) "
    "Chrome/142.0.0.0 Safari/537.36"
)

DOCUMENT_KEYS = [
    "location",
    "referrer",
    "cookie",
    "title",
    "URL",
    "domain",
    "body",
    "head",
    "documentElement",
    "scripts",
    "images",
    "forms",
    "links",
    "readyState",
    "visibilityState",
    "characterSet",
    "contentType",
    "activeElement",
    "styleSheets",
    "fonts",
]
WINDOW_KEYS = [
    "location",
    "navigator",
    "history",
    "screen",
    "document",
    "window",
    "self",
    "top",
    "parent",
    "performance",
    "crypto",
    "fetch",
    "XMLHttpRequest",
    "WebSocket",
    "localStorage",
    "sessionStorage",
    "indexedDB",
    "requestAnimationFrame",
    "requestIdleCallback",
    "innerWidth",
    "innerHeight",
    "devicePixelRatio",
]
NAVIGATOR_KEYS = [
    "userAgent",
    "language",
    "languages",
    "platform",
    "vendor",
    "product",
    "productSub",
    "appName",
    "appVersion",
    "hardwareConcurrency",
    "deviceMemory",
    "maxTouchPoints",
    "cookieEnabled",
    "onLine",
    "doNotTrack",
    "connection",
    "plugins",
    "mimeTypes",
    "pdfViewerEnabled",
]
SCRIPT_SRCS = [
    DEFAULT_SDK_URL,
    "https://cdn.oaistatic.com/assets/manifest.js",
    "https://cdn.oaistatic.com/assets/vendor.js",
    "https://cdn.oaistatic.com/assets/main.js",
]


def fnv1a_32(value: str) -> str:
    """Return the SDK-compatible 32-bit FNV/murmur-mixed digest."""

    result = 2166136261
    for char in value:
        result ^= ord(char)
        result = (result * 16777619) & 0xFFFFFFFF
    result ^= result >> 16
    result = (result * 2246822507) & 0xFFFFFFFF
    result ^= result >> 13
    result = (result * 3266489909) & 0xFFFFFFFF
    result ^= result >> 16
    return f"{result:08x}"


def _default_user_agent(impersonate: str) -> str:
    profile = str(impersonate or "").lower()
    if profile.startswith("safari"):
        match = re.search(r"safari(\d+)", profile)
        digits = match.group(1) if match else "2601"
        version = f"{digits[:2]}.{int(digits[2:])}" if len(digits) > 2 else f"{digits}.0"
        return (
            "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) "
            f"AppleWebKit/605.1.15 (KHTML, like Gecko) Version/{version} Safari/605.1.15"
        )
    if profile.startswith("firefox"):
        match = re.search(r"firefox(\d+)", profile)
        major = match.group(1) if match else "147"
        return (
            "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; "
            f"rv:{major}.0) Gecko/20100101 Firefox/{major}.0"
        )
    if profile.startswith("chrome"):
        match = re.search(r"chrome(\d+)", profile)
        major = match.group(1) if match else "146"
        return (
            "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
            "AppleWebKit/537.36 (KHTML, like Gecko) "
            f"Chrome/{major}.0.0.0 Safari/537.36"
        )
    return (
        "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
        "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
    )

def _js_date_string() -> str:
    now = datetime.now(timezone.utc)
    return now.strftime("%a %b %d %Y %H:%M:%S GMT+0000 (Coordinated Universal Time)")


def _fake_navigator_value(
    prop: str,
    user_agent: str,
    languages: list[str],
    hardware_concurrency: int,
    navigator_snapshot: Optional[dict[str, Any]] = None,
) -> str:
    firefox = "Firefox/" in user_agent
    safari = "Safari/" in user_agent and "Chrome/" not in user_agent
    navigator = navigator_snapshot or {}
    do_not_track = navigator.get("doNotTrack")
    values = {
        "userAgent": user_agent,
        "language": languages[0],
        "languages": ",".join(languages),
        "platform": str(navigator.get("platform") or ("MacIntel" if safari else "Win32")),
        "vendor": str(navigator.get("vendor") or ("" if firefox else ("Apple Computer, Inc." if safari else "Google Inc."))),
        "product": "Gecko",
        "productSub": "20100101" if firefox else "20030107",
        "appName": "Netscape",
        "appVersion": user_agent.removeprefix("Mozilla/"),
        "hardwareConcurrency": str(hardware_concurrency),
        "deviceMemory": (
            "undefined"
            if firefox or "deviceMemory" not in navigator
            else str(navigator["deviceMemory"])
        ),
        "maxTouchPoints": str(navigator.get("maxTouchPoints") or 0),
        "cookieEnabled": "true",
        "onLine": "true",
        "doNotTrack": "null" if do_not_track is None else str(do_not_track),
        "pdfViewerEnabled": "true",
    }
    return values.get(prop, "undefined")


def gather_fingerprint_data(
    sid: str,
    *,
    user_agent: str = DEFAULT_FIREFOX_USER_AGENT,
    screen_width: int = 1920,
    screen_height: int = 1080,
    languages: Optional[list[str]] = None,
    hardware_concurrency: int = 8,
    navigator_snapshot: Optional[dict[str, Any]] = None,
) -> list[Any]:
    """Build the 25-element fingerprint array used by Sentinel PoW."""

    language_list = list(languages or ["en-US", "en"])
    perf_now = round(random.uniform(10_000, 60_000), 1)
    time_origin = round(time.time() * 1000 - perf_now, 1)
    nav_prop = random.choice(NAVIGATOR_KEYS)
    nav_value = _fake_navigator_value(
        nav_prop,
        user_agent,
        language_list,
        hardware_concurrency,
        navigator_snapshot,
    )
    return [
        int(screen_width) + int(screen_height),
        _js_date_string(),
        4294705152,
        0,
        user_agent,
        random.choice(SCRIPT_SRCS),
        None,
        language_list[0],
        ",".join(language_list),
        0,
        f"{nav_prop}\u2212{nav_value}",
        random.choice(DOCUMENT_KEYS),
        random.choice(WINDOW_KEYS),
        perf_now,
        sid,
        "",
        int(hardware_concurrency),
        time_origin,
        0,
        0,
        0,
        0,
        0,
        0,
        0,
    ]


def encode_data(data: Any) -> str:
    raw = json.dumps(data, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    return base64.b64encode(raw).decode("ascii")


def solve_pow(
    seed: str,
    difficulty: str,
    data: list[Any],
    *,
    max_attempts: int = 500_000,
    timeout_seconds: float = 8.0,
) -> Optional[str]:
    """Solve the SDK PoW and return the encoded answer with ``~S``."""

    started = time.perf_counter()
    target = str(difficulty or "0")
    for attempt in range(max_attempts):
        elapsed = time.perf_counter() - started
        if elapsed > timeout_seconds:
            return None
        data[3] = attempt
        data[9] = round(elapsed * 1000)
        encoded = encode_data(data)
        if fnv1a_32(str(seed) + encoded)[: len(target)] <= target:
            return encoded + "~S"
    return None


def generate_requirements_token(
    sid: str,
    *,
    user_agent: str = DEFAULT_FIREFOX_USER_AGENT,
    environment_snapshot: Optional[dict[str, Any]] = None,
    fingerprint_data: Optional[list[Any]] = None,
) -> str:
    environment = environment_snapshot or build_environment_snapshot(user_agent)
    navigator = environment.get("navigator") or {}
    screen = environment.get("screen") or {}
    data = list(fingerprint_data) if fingerprint_data is not None else gather_fingerprint_data(
        sid,
        user_agent=user_agent,
        screen_width=int(screen.get("width") or 1920),
        screen_height=int(screen.get("height") or 1080),
        languages=list(navigator.get("languages") or ["en-US", "en"]),
        hardware_concurrency=int(navigator.get("hardwareConcurrency") or 8),
        navigator_snapshot=navigator,
    )
    answer = solve_pow(str(random.random()), "0", data)
    if not answer:
        raise RuntimeError("sentinel_requirements_pow_failed")
    return "gAAAAAC" + answer


def generate_enforcement_token(
    chat_req: dict[str, Any],
    sid: str,
    *,
    user_agent: str = DEFAULT_FIREFOX_USER_AGENT,
    environment_snapshot: Optional[dict[str, Any]] = None,
    fingerprint_data: Optional[list[Any]] = None,
) -> Optional[str]:
    pow_info = chat_req.get("proofofwork") if isinstance(chat_req, dict) else None
    if not isinstance(pow_info, dict) or not pow_info.get("required"):
        return None
    seed = str(pow_info.get("seed") or "")
    difficulty = str(pow_info.get("difficulty") or "0")
    if not seed:
        return None
    environment = environment_snapshot or build_environment_snapshot(user_agent)
    navigator = environment.get("navigator") or {}
    screen = environment.get("screen") or {}
    data = list(fingerprint_data) if fingerprint_data is not None else gather_fingerprint_data(
        sid,
        user_agent=user_agent,
        screen_width=int(screen.get("width") or 1920),
        screen_height=int(screen.get("height") or 1080),
        languages=list(navigator.get("languages") or ["en-US", "en"]),
        hardware_concurrency=int(navigator.get("hardwareConcurrency") or 8),
        navigator_snapshot=navigator,
    )
    answer = solve_pow(seed, difficulty, data)
    return "gAAAAAB" + answer if answer else None


def build_environment_snapshot(user_agent: str) -> dict[str, Any]:
    firefox = "Firefox/" in user_agent
    safari = "Safari/" in user_agent and "Chrome/" not in user_agent
    return {
        "navigator": {
            "userAgent": user_agent,
            "language": "en-US",
            "languages": ["en-US", "en"],
            "platform": "MacIntel" if safari else "Win32",
            "vendor": "" if firefox else ("Apple Computer, Inc." if safari else "Google Inc."),
            "hardwareConcurrency": 8,
            "deviceMemory": 8,
            "webdriver": False,
            "cookieEnabled": True,
            "maxTouchPoints": 0,
            "doNotTrack": None,
        },
        "timezone": "UTC",
        "timezoneOffset": 0,
        "location": {
            "href": "https://auth.openai.com/about-you",
            "origin": "https://auth.openai.com",
            "pathname": "/about-you",
            "search": "",
        },
        "inner": {"width": 1920, "height": 1040},
        "outer": {"width": 1920, "height": 1080},
        "devicePixelRatio": 1,
        "screen": {
            "width": 1920,
            "height": 1080,
            "availWidth": 1920,
            "availHeight": 1040,
            "colorDepth": 24,
            "pixelDepth": 24,
        },
    }


def _valid_vm_token(value: Any, minimum_length: int) -> bool:
    if not isinstance(value, str) or len(value) < minimum_length:
        return False
    try:
        decoded = base64.b64decode(value + "=" * ((4 - len(value) % 4) % 4), validate=False)
    except (ValueError, TypeError):
        return False
    if not decoded:
        return False
    printable = sum(32 <= byte < 127 or byte in {9, 10, 13} for byte in decoded) / len(decoded)
    if printable > 0.9 and re.search(rb"(?:syntax|reference|type)?error|exception", decoded, re.I):
        return False
    return True


def run_sentinel_vm_bundle(
    chat_req: dict[str, Any],
    key: str,
    device_id: str,
    user_agent: str,
    *,
    flow_started_at_ms: int = 0,
    environment_snapshot: Optional[dict[str, Any]] = None,
) -> dict[str, Any]:
    """Execute collector, turnstile and SO snapshot in one Node process."""

    empty = {"t": "", "so": "", "collector_ran": False}
    if not VM_RUNNER.is_file() or not SDK_PATH.is_file():
        return {**empty, "error": "sentinel_vm_assets_missing"}
    turnstile = chat_req.get("turnstile") if isinstance(chat_req, dict) else None
    so_info = chat_req.get("so") if isinstance(chat_req, dict) else None
    has_turnstile = isinstance(turnstile, dict) and bool(turnstile.get("dx"))
    has_so = isinstance(so_info, dict) and bool(so_info.get("snapshot_dx"))
    if not has_turnstile and not has_so:
        return empty

    payload = {
        "mode": "token_bundle",
        "sentinel_resp": chat_req,
        "key": key,
        "oai_did": device_id,
        "sdk_path": str(SDK_PATH),
        "vm_timeout_ms": 8000,
        "environment_snapshot": environment_snapshot or build_environment_snapshot(user_agent),
        "flow_start_ts_ms": int(flow_started_at_ms or time.time() * 1000),
        # The protocol has no DOM events of its own.  Restore the task-scoped
        # observer state after collector initialization and before snapshot.
        "restore_so_state_after_collector": True,
    }
    try:
        process = subprocess.run(
            [_resolve_node_binary(), str(VM_RUNNER)],
            input=json.dumps(payload, ensure_ascii=False),
            text=True,
            capture_output=True,
            encoding="utf-8",
            errors="replace",
            timeout=45,
            check=False,
            cwd=str(ROOT_DIR),
            # The packaged app is windowless; the console Node executable
            # must also opt out of creating its own console on Windows.
            creationflags=subprocess.CREATE_NO_WINDOW if sys.platform == "win32" else 0,
        )
        output = json.loads(process.stdout) if process.stdout else {}
    except (OSError, subprocess.SubprocessError, ValueError, json.JSONDecodeError) as error:
        return {**empty, "error": error.__class__.__name__}
    if process.returncode != 0 or not isinstance(output, dict) or not output.get("ok"):
        error_name = str(output.get("error") or "sentinel_vm_failed").split(":", 1)[0]
        return {**empty, "error": error_name[:80]}
    result = output.get("result") if isinstance(output.get("result"), dict) else {}
    t_value = str(result.get("t") or "")
    so_value = str(result.get("so") or "")
    if has_turnstile and not _valid_vm_token(t_value, 200):
        t_value = ""
    if has_so and not _valid_vm_token(so_value, 100):
        so_value = ""
    return {
        "t": t_value,
        "so": so_value,
        "collector_ran": bool(result.get("collector_ran")),
    }


class SentinelTokenProvider:
    """Task-scoped async Sentinel provider for the 111 protocol adapters."""

    BACKEND_URL = f"{SENTINEL_HOST}/backend-api/sentinel/"
    FRAME_REFERER = DEFAULT_FRAME_URL

    def __init__(
        self,
        impersonate: str = "firefox144",
        cookies: Optional[dict[str, str]] = None,
        *,
        user_agent: str = "",
        environment_snapshot: Optional[dict[str, Any]] = None,
        fingerprint: BrowserFingerprint | None = None,
        sid: str = "",
    ) -> None:
        self.fingerprint = fingerprint
        self._stable_fingerprint_enabled = bool(
            fingerprint is not None and str(getattr(fingerprint, "mode", "herocore")) == "herocore"
        )
        self.impersonate = fingerprint.impersonate if fingerprint is not None else impersonate
        self.user_agent = fingerprint.user_agent if fingerprint is not None else (user_agent or _default_user_agent(impersonate))
        self.environment_snapshot = (
            fingerprint.environment_snapshot()
            if fingerprint is not None
            else (environment_snapshot or build_environment_snapshot(self.user_agent))
        )
        self._session: Optional[requests.AsyncSession] = None
        self.sid = str(sid or uuid.uuid4())
        navigator = self.environment_snapshot.get("navigator") or {}
        screen = self.environment_snapshot.get("screen") or {}
        # herocore 规则：会话创建时一次性选定 navigator/document/window、
        # performance.timeOrigin 等随机画像字段。后续不同 Sentinel flow 只允许
        # PoW attempt 与本次计算耗时变化，避免同一 device_id 在注册各阶段漂移。
        self._fingerprint_data = gather_fingerprint_data(
            self.sid,
            user_agent=self.user_agent,
            screen_width=int(screen.get("width") or 1920),
            screen_height=int(screen.get("height") or 1080),
            languages=list(navigator.get("languages") or ["en-US", "en"]),
            hardware_concurrency=int(navigator.get("hardwareConcurrency") or 8),
            navigator_snapshot=navigator,
        )
        self._cookies = dict(cookies or {})
        self._cached_proof: Optional[str] = None
        self._cached_chat_req: Optional[dict[str, Any]] = None
        self._cached_vm_bundle: Optional[dict[str, Any]] = None
        self._cached_flow = ""
        self._cached_device_id = ""
        self._last_fetch_time = 0.0
        self._flow_started_at_ms = int(time.time() * 1000)
        self._challenge_lock = asyncio.Lock()
        self._vm_bundle_lock = asyncio.Lock()

    async def _get_session(self) -> requests.AsyncSession:
        if self._session is None:
            self._session = requests.AsyncSession(impersonate=self.impersonate, timeout=60)
        return self._session

    async def _post_proof(self, proof: str, flow: str) -> dict[str, Any]:
        session = await self._get_session()
        body = json.dumps(
            {"p": proof, "id": self._cached_device_id, "flow": flow},
            separators=(",", ":"),
        )
        profile_headers = self.fingerprint.request_headers() if self.fingerprint is not None else {}
        headers = {
            "Accept": "application/json",
            "Accept-Language": profile_headers.get(
                "accept-language",
                "en-US,en;q=0.5" if "Firefox/" in self.user_agent else "en-US,en;q=0.9",
            ),
            "Content-Type": "text/plain;charset=UTF-8",
            "Origin": SENTINEL_HOST,
            "Referer": self.FRAME_REFERER,
            "User-Agent": self.user_agent,
        }
        for key in (
            "sec-ch-ua",
            "sec-ch-ua-mobile",
            "sec-ch-ua-platform",
            "sec-ch-ua-arch",
            "sec-ch-ua-bitness",
            "sec-ch-ua-model",
            "sec-ch-ua-platform-version",
            "sec-ch-ua-full-version-list",
        ):
            if profile_headers.get(key):
                headers[key] = profile_headers[key]
        last_error = "sentinel_req_failed"
        for _attempt in range(3):
            try:
                response = await session.post(
                    DEFAULT_BACKEND_URL,
                    data=body,
                    headers=headers,
                    cookies=self._cookies,
                )
                data = response.json() if getattr(response, "text", "") else {}
                if (
                    int(getattr(response, "status_code", 0) or 0) == 200
                    and isinstance(data, dict)
                    and str(data.get("token") or "").strip()
                ):
                    return data
                last_error = f"sentinel_req_http_{int(getattr(response, 'status_code', 0) or 0)}"
            except (OSError, ValueError, TypeError, AttributeError) as error:
                last_error = error.__class__.__name__
        return {"error": last_error, "p": proof}

    async def _init(self, flow: str, device_id: str) -> None:
        self._cached_flow = str(flow)
        self._cached_device_id = str(device_id)
        proof = await asyncio.to_thread(
            generate_requirements_token,
            self.sid,
            user_agent=self.user_agent,
            environment_snapshot=self.environment_snapshot,
            fingerprint_data=self._fingerprint_data if self._stable_fingerprint_enabled else None,
        )
        challenge = await self._post_proof(proof, flow)
        self._cached_proof = proof
        self._cached_chat_req = challenge
        self._cached_vm_bundle = None
        self._last_fetch_time = time.time()

    def _challenge_current(self, flow: str, device_id: str) -> bool:
        return bool(
            self._cached_chat_req
            and self._cached_proof
            and self._cached_flow == str(flow)
            and self._cached_device_id == str(device_id)
            and time.time() - self._last_fetch_time <= 540
        )

    async def _ensure_challenge(self, flow: str, device_id: str) -> Optional[dict[str, Any]]:
        if not self._challenge_current(flow, device_id):
            async with self._challenge_lock:
                if not self._challenge_current(flow, device_id):
                    await self._init(flow, device_id)
        challenge = self._cached_chat_req
        if not isinstance(challenge, dict) or challenge.get("error"):
            return None
        return challenge

    async def _ensure_vm_bundle(self, challenge: dict[str, Any]) -> dict[str, Any]:
        if self._cached_vm_bundle is None:
            async with self._vm_bundle_lock:
                if self._cached_vm_bundle is None:
                    self._cached_vm_bundle = await asyncio.to_thread(
                        run_sentinel_vm_bundle,
                        challenge,
                        str(self._cached_proof or ""),
                        self._cached_device_id,
                        self.user_agent,
                        flow_started_at_ms=self._flow_started_at_ms,
                        environment_snapshot=self.environment_snapshot,
                    )
        return self._cached_vm_bundle

    async def get_token(self, flow: str, device_id: str) -> Optional[dict[str, Any]]:
        challenge = await self._ensure_challenge(flow, device_id)
        if challenge is None:
            return None
        p_token = await asyncio.to_thread(
            generate_enforcement_token,
            challenge,
            self.sid,
            user_agent=self.user_agent,
            environment_snapshot=self.environment_snapshot,
            fingerprint_data=self._fingerprint_data if self._stable_fingerprint_enabled else None,
        )
        pow_info = challenge.get("proofofwork") if isinstance(challenge.get("proofofwork"), dict) else {}
        if pow_info.get("required") and not p_token:
            return None
        bundle = await self._ensure_vm_bundle(challenge)
        turnstile = challenge.get("turnstile") if isinstance(challenge.get("turnstile"), dict) else {}
        t_token = str(bundle.get("t") or "")
        if turnstile.get("dx") and not t_token:
            return None
        return {
            "p": p_token or str(self._cached_proof or ""),
            "t": t_token,
            "c": str(challenge.get("token") or ""),
            "id": str(device_id),
            "flow": str(flow),
        }

    async def get_so_token(self, flow: str, device_id: str) -> Optional[dict[str, Any]]:
        challenge = await self._ensure_challenge(flow, device_id)
        if challenge is None:
            return None
        so_info = challenge.get("so") if isinstance(challenge.get("so"), dict) else {}
        if not so_info.get("required"):
            return None
        bundle = await self._ensure_vm_bundle(challenge)
        so_value = str(bundle.get("so") or "")
        if so_info.get("collector_dx") and not bundle.get("collector_ran"):
            return None
        if not so_value:
            return None
        return {
            "so": so_value,
            "c": str(challenge.get("token") or ""),
            "id": str(device_id),
            "flow": str(flow),
        }

    def reset_challenge(self) -> None:
        """Drop one-use challenge state while preserving task identity and SDK sid."""

        self._cached_proof = None
        self._cached_chat_req = None
        self._cached_vm_bundle = None
        self._cached_flow = ""
        self._cached_device_id = ""
        self._last_fetch_time = 0.0

    def update_sid(self, sid: str) -> None:
        """更新 SDK sid，并只在身份边界真正变化时重建整套稳定画像。"""

        next_sid = str(sid or "").strip()
        if not next_sid or next_sid == self.sid:
            return
        self.sid = next_sid
        self._fingerprint_data = list(self._fingerprint_data)
        self._fingerprint_data[14] = next_sid
        self.reset_challenge()

    async def close(self) -> None:
        if self._session is not None:
            await self._session.close()
            self._session = None
