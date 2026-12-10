#!/usr/bin/env python3
"""Task-scoped browser fingerprint profiles used by registration protocols.

A profile is created once for a registration task and is immutable. HTTP/TLS
impersonation, browser-controlled headers and Sentinel therefore describe the
same browser for the whole task.
"""

from __future__ import annotations

import hashlib
import json
import re
import secrets
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
from typing import Any, Protocol, get_args
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from curl_cffi.requests.impersonate import BrowserTypeLiteral, REAL_TARGET_MAP


class _RandomSource(Protocol):
    def choice(self, seq: Any) -> Any: ...

    def choices(self, population: Any, weights: Any, *, k: int) -> list[Any]: ...


@dataclass(frozen=True, slots=True)
class _LocaleProfile:
    languages: tuple[str, ...]
    timezone: str


@dataclass(frozen=True, slots=True)
class BrowserFingerprint:
    """Immutable browser identity shared by one complete registration flow."""

    mode: str
    profile_id: str
    browser_family: str
    browser_major: str
    browser_full_version: str
    impersonate: str
    user_agent: str
    platform: str
    vendor: str
    renderer: str
    languages: tuple[str, ...]
    accept_language: str
    locale: str
    screen_width: int
    screen_height: int
    avail_width: int
    avail_height: int
    viewport_width: int
    viewport_height: int
    outer_width: int
    outer_height: int
    color_depth: int
    pixel_depth: int
    device_pixel_ratio: float
    timezone: str
    timezone_offset: int
    do_not_track: str | None
    hardware_concurrency: int
    device_memory: int
    max_touch_points: int
    sec_ch_ua: str
    sec_ch_ua_full_version_list: str
    sec_ch_ua_mobile: str
    sec_ch_ua_platform: str
    sec_ch_ua_arch: str
    sec_ch_ua_bitness: str
    sec_ch_ua_model: str
    sec_ch_ua_platform_version: str

    def request_headers(self) -> dict[str, str]:
        """Return the browser-controlled request headers for this profile."""

        headers = {
            "user-agent": self.user_agent,
            "accept-language": self.accept_language,
        }
        if self.browser_family == "chrome":
            headers.update({
                "sec-ch-ua": self.sec_ch_ua,
                "sec-ch-ua-full-version-list": self.sec_ch_ua_full_version_list,
                "sec-ch-ua-mobile": self.sec_ch_ua_mobile,
                "sec-ch-ua-platform": self.sec_ch_ua_platform,
                "sec-ch-ua-arch": self.sec_ch_ua_arch,
                "sec-ch-ua-bitness": self.sec_ch_ua_bitness,
                "sec-ch-ua-model": self.sec_ch_ua_model,
                "sec-ch-ua-platform-version": self.sec_ch_ua_platform_version,
            })
        if self.do_not_track:
            headers["dnt"] = self.do_not_track
            headers["sec-gpc"] = "1"
        return headers

    def environment_snapshot(self) -> dict[str, Any]:
        """Return the matching browser environment consumed by the Sentinel VM."""

        navigator = {
            "userAgent": self.user_agent,
            "language": self.languages[0],
            "languages": list(self.languages),
            "platform": self.platform,
            "vendor": self.vendor,
            "hardwareConcurrency": self.hardware_concurrency,
            "webdriver": False,
            "cookieEnabled": True,
            "maxTouchPoints": self.max_touch_points,
            "doNotTrack": self.do_not_track,
            "globalPrivacyControl": bool(self.do_not_track) if self.browser_family == "chrome" else False,
            "product": "Gecko",
            "productSub": "20030107",
            "appName": "Netscape",
            "onLine": True,
            "pdfViewerEnabled": True,
            "plugins": [],
            "mimeTypes": [],
        }
        if self.browser_family == "chrome":
            navigator["deviceMemory"] = self.device_memory

        webgl_vendor = (
            "Apple Inc."
            if self.browser_family == "firefox" and self.platform == "MacIntel"
            else (
                "Google Inc. (Apple)"
                if "Apple" in self.renderer
                else ("Google Inc. (NVIDIA)" if "NVIDIA" in self.renderer else "Google Inc. (Intel)")
            )
        )

        return {
            "navigator": navigator,
            "timezone": self.timezone,
            "timezoneOffset": self.timezone_offset,
            "location": {
                "href": "https://auth.openai.com/about-you",
                "origin": "https://auth.openai.com",
                "pathname": "/about-you",
                "search": "",
            },
            "inner": {"width": self.viewport_width, "height": self.viewport_height},
            "outer": {"width": self.outer_width, "height": self.outer_height},
            "devicePixelRatio": self.device_pixel_ratio,
            "screen": {
                "width": self.screen_width,
                "height": self.screen_height,
                "availWidth": self.avail_width,
                "availHeight": self.avail_height,
                "colorDepth": self.color_depth,
                "pixelDepth": self.pixel_depth,
            },
            "webgl": {
                "vendor": webgl_vendor,
                "renderer": self.renderer,
            },
            "permissions": {},
            "clipboard": {},
            "gpu": {},
            "userAgentData": {
                "brands": [
                    {"brand": "Chromium", "version": self.browser_major},
                    {"brand": "Google Chrome", "version": self.browser_major},
                    {"brand": "Not?A_Brand", "version": "8"},
                ],
                "mobile": False,
                "platform": "Windows",
            },
            "cookieStore": {},
        }

    def to_dict(self) -> dict[str, Any]:
        result = asdict(self)
        result["languages"] = list(self.languages)
        return result


_SCREEN_PROFILES = (
    # screen width/height, available height, viewport width/height, DPR
    (1920, 1080, 1040, 1920, 947, 1.0),
    (1920, 1080, 1040, 1536, 864, 1.0),
    (2560, 1440, 1400, 1920, 1080, 1.0),
    (1536, 864, 824, 1365, 768, 1.25),
    (1366, 768, 728, 1366, 657, 1.0),
    (1440, 900, 860, 1440, 789, 1.0),
)

_HARDWARE_PROFILES = (
    (4, 8, "ANGLE (Intel, Intel(R) UHD Graphics 620 Direct3D11 vs_5_0 ps_5_0)"),
    (8, 8, "ANGLE (Intel, Intel(R) Iris(R) Xe Graphics Direct3D11 vs_5_0 ps_5_0)"),
    (12, 16, "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0)"),
    (16, 16, "ANGLE (NVIDIA, NVIDIA GeForce RTX 4060 Direct3D11 vs_5_0 ps_5_0)"),
)

# Herocore image uses curl_cffi-supported Chromium targets.
_HEROCORE_CHROME_VERSIONS: tuple[tuple[str, int, str, int], ...] = (
    ("chrome131", 131, "131.0.6778.86", 1),
    ("chrome136", 136, "136.0.7103.93", 2),
    ("chrome142", 142, "142.0.7444.60", 4),
    ("chrome145", 145, "145.0.7632.68", 5),
    ("chrome146", 146, "146.0.7699.40", 6),
)

_HEROCORE_GREASE_BRANDS: tuple[tuple[str, str, str], ...] = (
    ("Not?A_Brand", "8", "8.0.0.0"),
    ("Not_A Brand", "24", "24.0.0.0"),
    ("Not:A-Brand", "99", "99.0.0.0"),
    ("Not.A/Brand", "99", "99.0.0.0"),
    ("Not-A.Brand", "8", "8.0.0.0"),
)

_HEROCORE_BRAND_ORDERS: tuple[tuple[int, int, int], ...] = (
    (0, 1, 2),
    (0, 2, 1),
    (1, 0, 2),
    (1, 2, 0),
    (2, 0, 1),
    (2, 1, 0),
)

_HEROCORE_PLATFORMS: tuple[dict[str, Any], ...] = (
    {
        "name": "Windows",
        "weight": 3,
        "ua_platforms": (
            ("Windows NT 10.0; Win64; x64", '"10.0.0"'),
            ("Windows NT 10.0; Win64; x64", '"15.0.0"'),
            ("Windows NT 10.0; Win64; x64", '"19.0.0"'),
        ),
        "platform": "Win32",
        "ch_platform": '"Windows"',
        "arch": '"x86"',
        "bitness": '"64"',
        "screens": _SCREEN_PROFILES,
        "hardware": _HARDWARE_PROFILES,
    },
    {
        "name": "macOS",
        "weight": 1,
        "ua_platforms": (
            ("Macintosh; Intel Mac OS X 10_15_7", '"13.5.0"'),
            ("Macintosh; Intel Mac OS X 10_15_7", '"14.4.1"'),
            ("Macintosh; Intel Mac OS X 10_15_7", '"14.6.0"'),
            ("Macintosh; Intel Mac OS X 10_15_7", '"15.1.0"'),
        ),
        "platform": "MacIntel",
        "ch_platform": '"macOS"',
        "arch": '"arm"',
        "bitness": '"64"',
        "screens": (
            (2560, 1440, 1415, 1728, 1117, 2.0),
            (1440, 900, 875, 1440, 789, 2.0),
            (1512, 982, 957, 1512, 847, 2.0),
            (1728, 1117, 1092, 1728, 982, 2.0),
            (1920, 1080, 1055, 1728, 947, 2.0),
        ),
        "hardware": (
            (8, 8, "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)"),
            (10, 16, "ANGLE (Apple, ANGLE Metal Renderer: Apple M2 Pro, Unspecified Version)"),
            (12, 16, "ANGLE (Apple, ANGLE Metal Renderer: Apple M3 Pro, Unspecified Version)"),
        ),
    },
)

_COUNTRY_LOCALES: dict[str, tuple[_LocaleProfile, ...]] = {
    "US": (
        _LocaleProfile(("en-US", "en"), "America/New_York"),
        _LocaleProfile(("en-US", "en"), "America/Chicago"),
        _LocaleProfile(("en-US", "en"), "America/Los_Angeles"),
    ),
    "GB": (_LocaleProfile(("en-GB", "en"), "Europe/London"),),
    "HK": (
        _LocaleProfile(("zh-HK", "zh-TW", "zh", "en-US", "en"), "Asia/Hong_Kong"),
        _LocaleProfile(("en-HK", "en-GB", "en"), "Asia/Hong_Kong"),
    ),
    "DE": (_LocaleProfile(("de-DE", "de", "en-US", "en"), "Europe/Berlin"),),
    "FR": (_LocaleProfile(("fr-FR", "fr", "en-US", "en"), "Europe/Paris"),),
    "CA": (
        _LocaleProfile(("en-CA", "en-US", "en"), "America/Toronto"),
        _LocaleProfile(("fr-CA", "fr", "en"), "America/Toronto"),
    ),
    "AU": (_LocaleProfile(("en-AU", "en-GB", "en"), "Australia/Sydney"),),
    "JP": (_LocaleProfile(("ja-JP", "ja", "en-US", "en"), "Asia/Tokyo"),),
    "SG": (_LocaleProfile(("en-SG", "en-GB", "en"), "Asia/Singapore"),),
    "NL": (_LocaleProfile(("nl-NL", "nl", "en-US", "en"), "Europe/Amsterdam"),),
    "ES": (_LocaleProfile(("es-ES", "es", "en"), "Europe/Madrid"),),
    "IT": (_LocaleProfile(("it-IT", "it", "en"), "Europe/Rome"),),
    "PL": (_LocaleProfile(("pl-PL", "pl", "en"), "Europe/Warsaw"),),
    "SE": (_LocaleProfile(("sv-SE", "sv", "en"), "Europe/Stockholm"),),
    "NO": (_LocaleProfile(("nb-NO", "nb", "en"), "Europe/Oslo"),),
    "FI": (_LocaleProfile(("fi-FI", "fi", "en"), "Europe/Helsinki"),),
    "CH": (_LocaleProfile(("de-CH", "de", "en"), "Europe/Zurich"),),
    "AT": (_LocaleProfile(("de-AT", "de", "en"), "Europe/Vienna"),),
    "IE": (_LocaleProfile(("en-IE", "en-GB", "en"), "Europe/Dublin"),),
    "BE": (_LocaleProfile(("nl-BE", "nl", "fr", "en"), "Europe/Brussels"),),
    "DK": (_LocaleProfile(("da-DK", "da", "en"), "Europe/Copenhagen"),),
    "CZ": (_LocaleProfile(("cs-CZ", "cs", "en"), "Europe/Prague"),),
    "BR": (_LocaleProfile(("pt-BR", "pt", "en"), "America/Sao_Paulo"),),
    "MX": (_LocaleProfile(("es-MX", "es", "en-US", "en"), "America/Mexico_City"),),
    "IN": (_LocaleProfile(("en-IN", "en-GB", "en"), "Asia/Kolkata"),),
    "KR": (_LocaleProfile(("ko-KR", "ko", "en-US", "en"), "Asia/Seoul"),),
    "TW": (_LocaleProfile(("zh-TW", "zh", "en-US", "en"), "Asia/Taipei"),),
    "TH": (_LocaleProfile(("th-TH", "th", "en-US", "en"), "Asia/Bangkok"),),
    "TR": (_LocaleProfile(("tr-TR", "tr", "en-US", "en"), "Europe/Istanbul"),),
    "VN": (_LocaleProfile(("vi-VN", "vi", "en-US", "en"), "Asia/Ho_Chi_Minh"),),
    "ID": (_LocaleProfile(("id-ID", "id", "en-US", "en"), "Asia/Jakarta"),),
    "MY": (_LocaleProfile(("en-MY", "ms", "en"), "Asia/Kuala_Lumpur"),),
    "PH": (_LocaleProfile(("en-PH", "en-US", "en"), "Asia/Manila"),),
    "NZ": (_LocaleProfile(("en-NZ", "en-GB", "en"), "Pacific/Auckland"),),
    "ZA": (_LocaleProfile(("en-ZA", "en-GB", "en"), "Africa/Johannesburg"),),
    "AE": (_LocaleProfile(("en-AE", "ar", "en"), "Asia/Dubai"),),
}

_TIMEZONE_OFFSET_FALLBACKS = {
    "Asia/Tokyo": -540,
    "America/Sao_Paulo": 180,
    "Asia/Ho_Chi_Minh": -420,
}


def _transport_profile() -> tuple[str, str]:
    impersonate = str(REAL_TARGET_MAP.get("chrome") or "").strip()
    match = re.fullmatch(r"chrome(\d+)", impersonate)
    if not match:
        raise RuntimeError("curl_cffi chrome impersonation target is unavailable")
    return impersonate, match.group(1)


def _herocore_transport_profile(source: _RandomSource) -> tuple[str, str, str]:
    supported = set(get_args(BrowserTypeLiteral))
    candidates = [item for item in _HEROCORE_CHROME_VERSIONS if item[0] in supported]
    if not candidates:
        target, major = _transport_profile()
        return target, major, f"{major}.0.0.0"
    selected = source.choices(candidates, [item[3] for item in candidates], k=1)[0]
    return selected[0], str(selected[1]), selected[2]


def _herocore_brands(source: _RandomSource, major: str, full_version: str) -> tuple[str, str]:
    grease_name, grease_short, grease_full = source.choice(_HEROCORE_GREASE_BRANDS)
    brands = (
        ("Chromium", major, full_version),
        ("Google Chrome", major, full_version),
        (grease_name, grease_short, grease_full),
    )
    order = source.choice(_HEROCORE_BRAND_ORDERS)
    ordered = [brands[index] for index in order]
    sec_ch_ua = ", ".join(f'"{name}";v="{short}"' for name, short, _full in ordered)
    full_version_list = ", ".join(f'"{name}";v="{full}"' for name, _short, full in ordered)
    return sec_ch_ua, full_version_list


def _fallback_timezone_offset(timezone_name: str, at: datetime | None = None) -> int:
    """Return JavaScript ``Date.getTimezoneOffset`` semantics, including DST."""

    current = at or datetime.now(timezone.utc)
    if current.tzinfo is None:
        current = current.replace(tzinfo=timezone.utc)
    try:
        local = current.astimezone(ZoneInfo(str(timezone_name or "UTC")))
    except (ZoneInfoNotFoundError, ValueError):
        return _TIMEZONE_OFFSET_FALLBACKS.get(str(timezone_name or "UTC"), 0)
    offset = local.utcoffset()
    return -int((offset.total_seconds() if offset else 0) // 60)


def _accept_language(languages: tuple[str, ...]) -> str:
    values = [languages[0]]
    for index, language in enumerate(languages[1:], start=1):
        quality = max(0.5, 1.0 - index * 0.1)
        values.append(f"{language};q={quality:.1f}")
    return ",".join(values)


def _profile_digest(values: dict[str, Any]) -> str:
    payload = json.dumps(values, ensure_ascii=True, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()[:24]


def random_fingerprint(
    country_code: str = "",
    *,
    rng: _RandomSource | None = None,
    browser_full_version: str | None = None,
    transport_target: str | None = None,
    mode: str = "herocore",
    force_platform: str | None = None,  # <--- 鏂板鍙傛暟
) -> BrowserFingerprint:
    """Generate one coherent, transport-supported desktop Chrome profile.

    Randomness is constrained to complete templates.  Supplying ``rng`` makes
    profile selection reproducible for tests; production uses ``SystemRandom``.
    """

    source = rng or secrets.SystemRandom()
    normalized_mode = str(mode or "herocore").strip().lower()
    if normalized_mode not in {"herocore", "legacy"}:
        normalized_mode = "herocore"

    if normalized_mode == "legacy":
        impersonate, supported_major = _transport_profile()
        full_version = str(browser_full_version or f"{supported_major}.0.0.0").strip()
        major = full_version.split(".", 1)[0]
        if major != supported_major:
            raise ValueError(
                f"unsupported browser major {major}; curl_cffi transport supports {supported_major}"
            )
        platform_profile = _HEROCORE_PLATFORMS[0]
        ua_platform, platform_version = source.choice(platform_profile["ua_platforms"][:2])
        sec_ch_ua = f'"Chromium";v="{major}", "Google Chrome";v="{major}", "Not=A?Brand";v="99"'
        full_version_list = (
            f'"Chromium";v="{full_version}", '
            f'"Google Chrome";v="{full_version}", "Not=A?Brand";v="99.0.0.0"'
        )
    else:
        requested_transport = str(transport_target or "").strip().lower()
        if requested_transport:
            supported = set(get_args(BrowserTypeLiteral))
            matching = next(
                (item for item in _HEROCORE_CHROME_VERSIONS if item[0] == requested_transport),
                None,
            )
            if matching is None or requested_transport not in supported:
                raise ValueError(f"unsupported Chrome transport target {requested_transport}")
            impersonate, selected_major, selected_full_version, _weight = matching
            major = str(selected_major)
        else:
            impersonate, major, selected_full_version = _herocore_transport_profile(source)
        full_version = str(browser_full_version or selected_full_version).strip()
        requested_major = full_version.split(".", 1)[0]
        requested_target = f"chrome{requested_major}"
        if browser_full_version:
            if requested_target not in set(get_args(BrowserTypeLiteral)):
                raise ValueError(f"unsupported browser major {requested_major}")
            impersonate = requested_target
            major = requested_major
        if force_platform:
            platform_profile = next(
                (item for item in _HEROCORE_PLATFORMS if item["name"].casefold() == force_platform.casefold()),
                _HEROCORE_PLATFORMS[0],
            )
        else:
            platform_profile = source.choices(
                _HEROCORE_PLATFORMS,
                [int(item["weight"]) for item in _HEROCORE_PLATFORMS],
                k=1,
            )[0]
        ua_platform, platform_version = source.choice(platform_profile["ua_platforms"])
        sec_ch_ua, full_version_list = _herocore_brands(source, major, full_version)

    country = str(country_code or "US").strip().upper()
    locale_profile = source.choice(_COUNTRY_LOCALES.get(country) or _COUNTRY_LOCALES["US"])
    screen_width, screen_height, avail_height, viewport_width, viewport_height, dpr = source.choice(platform_profile["screens"])
    hardware_concurrency, device_memory, renderer = source.choice(platform_profile["hardware"])
    outer_width = min(screen_width, max(viewport_width, viewport_width + 16))
    outer_height = min(screen_height, max(viewport_height, viewport_height + 88))
    timezone_offset = _fallback_timezone_offset(locale_profile.timezone)
    accept_language = _accept_language(locale_profile.languages)
    ua_version = f"{major}.0.0.0" if normalized_mode == "herocore" else full_version
    user_agent = (
        f"Mozilla/5.0 ({ua_platform}) "
        "AppleWebKit/537.36 (KHTML, like Gecko) "
        f"Chrome/{ua_version} Safari/537.36"
    )
    identity_values = {
        "mode": normalized_mode,
        "browser_full_version": full_version,
        "impersonate": impersonate,
        "languages": locale_profile.languages,
        "timezone": locale_profile.timezone,
        "screen": (screen_width, screen_height, avail_height),
        "viewport": (viewport_width, viewport_height),
        "hardware": (hardware_concurrency, device_memory, renderer),
        "platform": platform_profile["name"],
        "platform_version": platform_version,
        "sec_ch_ua": sec_ch_ua,
    }

    return BrowserFingerprint(
        mode=normalized_mode,
        profile_id=_profile_digest(identity_values),
        browser_family="chrome",
        browser_major=major,
        browser_full_version=full_version,
        impersonate=impersonate,
        user_agent=user_agent,
        platform=str(platform_profile["platform"]),
        vendor="Google Inc.",
        renderer=renderer,
        languages=locale_profile.languages,
        accept_language=accept_language,
        locale=locale_profile.languages[0],
        screen_width=screen_width,
        screen_height=screen_height,
        avail_width=screen_width,
        avail_height=avail_height,
        viewport_width=min(viewport_width, screen_width),
        viewport_height=min(viewport_height, avail_height),
        outer_width=outer_width,
        outer_height=outer_height,
        color_depth=24,
        pixel_depth=24,
        device_pixel_ratio=dpr,
        timezone=locale_profile.timezone,
        timezone_offset=timezone_offset,
        do_not_track="1",
        hardware_concurrency=hardware_concurrency,
        device_memory=device_memory,
        max_touch_points=0,
        sec_ch_ua=sec_ch_ua,
        sec_ch_ua_full_version_list=full_version_list,
        sec_ch_ua_mobile="?0",
        sec_ch_ua_platform=str(platform_profile["ch_platform"]),
        sec_ch_ua_arch=str(platform_profile["arch"]),
        sec_ch_ua_bitness=str(platform_profile["bitness"]),
        sec_ch_ua_model='""',
        sec_ch_ua_platform_version=platform_version,
    )


def firefox_fingerprint(
    country_code: str = "",
    *,
    rng: _RandomSource | None = None,
    transport_target: str = "firefox147",
) -> BrowserFingerprint:
    """Generate the macOS Firefox identity observed in the working Roxy profile."""

    source = rng or secrets.SystemRandom()
    impersonate = str(transport_target or "firefox147").strip().lower()
    match = re.fullmatch(r"firefox(\d+)", impersonate)
    if not match or impersonate not in set(get_args(BrowserTypeLiteral)):
        raise ValueError(f"unsupported Firefox transport target {impersonate}")

    # Keep the browser-visible version aligned with curl_cffi's TLS template.
    major = match.group(1)
    # Firefox exposes a major/minor version in both the rv and product tokens.
    full_version = f"{major}.0"
    country = str(country_code or "US").strip().upper()
    locale_profile = source.choice(_COUNTRY_LOCALES.get(country) or _COUNTRY_LOCALES["US"])
    if country == "JP":
        locale_profile = source.choice((
            _LocaleProfile(("ja",), "Asia/Tokyo"),
            _LocaleProfile(("ja-JP", "ja"), "Asia/Tokyo"),
            _LocaleProfile(("ja", "en-US", "en"), "Asia/Tokyo"),
        ))
    screen_width, screen_height, avail_height, viewport_width, viewport_height, dpr = source.choice((
        (2560, 1440, 1392, 1347, 907, 2.0),
        (2560, 1440, 1392, 1440, 900, 2.0),
        (2560, 1440, 1392, 1512, 982, 2.0),
        (1440, 900, 875, 1363, 768, 2.0),
        (1728, 1117, 1092, 1512, 847, 2.0),
    ))
    hardware_concurrency = source.choice((8, 10, 12, 16))
    device_memory = 0
    renderer = source.choice(("Apple M1", "Apple M2", "Apple M3"))
    max_touch_points = 0
    do_not_track = source.choice((None, "1"))
    outer_width = min(screen_width, max(viewport_width, viewport_width + 16))
    outer_height = min(screen_height, max(viewport_height, viewport_height + 88))
    user_agent = (
        "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; "
        f"rv:{full_version}) Gecko/20100101 Firefox/{full_version}"
    )
    identity_values = {
        "browser_family": "firefox",
        "browser_full_version": full_version,
        "impersonate": impersonate,
        "languages": locale_profile.languages,
        "timezone": locale_profile.timezone,
        "screen": (screen_width, screen_height, avail_height),
        "viewport": (viewport_width, viewport_height),
        "hardware": (hardware_concurrency, device_memory, renderer),
        "platform": "macOS",
        "instance_nonce": secrets.token_hex(16),
    }
    return BrowserFingerprint(
        mode="herocore",
        profile_id=_profile_digest(identity_values),
        browser_family="firefox",
        browser_major=major,
        browser_full_version=full_version,
        impersonate=impersonate,
        user_agent=user_agent,
        platform="MacIntel",
        vendor="",
        renderer=renderer,
        languages=locale_profile.languages,
        accept_language=_accept_language(locale_profile.languages),
        locale=locale_profile.languages[0],
        screen_width=screen_width,
        screen_height=screen_height,
        avail_width=screen_width,
        avail_height=avail_height,
        viewport_width=min(viewport_width, screen_width),
        viewport_height=min(viewport_height, avail_height),
        outer_width=outer_width,
        outer_height=outer_height,
        color_depth=24,
        pixel_depth=24,
        device_pixel_ratio=dpr,
        timezone=locale_profile.timezone,
        timezone_offset=_fallback_timezone_offset(locale_profile.timezone),
        do_not_track=do_not_track,
        hardware_concurrency=hardware_concurrency,
        device_memory=device_memory,
        max_touch_points=max_touch_points,
        sec_ch_ua="",
        sec_ch_ua_full_version_list="",
        sec_ch_ua_mobile="",
        sec_ch_ua_platform="",
        sec_ch_ua_arch="",
        sec_ch_ua_bitness="",
        sec_ch_ua_model="",
        sec_ch_ua_platform_version="",
    )
