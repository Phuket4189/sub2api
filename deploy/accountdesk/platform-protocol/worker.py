"""Protocol-only Platform worker with an internal HTTP interface.

Login and Admin Key operations use the vendored protocol client over HTTPS.
Provider challenges and device/session handling remain provider-controlled.
This snapshot implements /login, /create-key and /cancel; the Go coordinator's
additional /verify, /receipt and /ack endpoints are not implemented here.

Boundary:
  * a fixed internal bearer token is compared in constant time;
  * the deployment exposes the worker only on its private control network;
  * credentials arrive per request; the worker stores session state in memory;
  * completed create results stay in the session for duplicate-call handling;
    cancellation or a later session sweep removes that session;
  * proxy selection comes from the caller or operator configuration.
"""
from __future__ import annotations

import asyncio
import hmac
import json
import os
import re
import secrets
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlsplit

VENDOR = Path(os.environ.get('PROTOCOL_VENDOR', '/opt/desk-protocol/protocol/vendor'))
if str(VENDOR) not in sys.path:
    sys.path.insert(0, str(VENDOR))

PLATFORM_CLIENT_ID = 'app_2SKx67EdpoN0G6j64rFvigXD'
PLATFORM_REDIRECT = 'https://platform.openai.com/auth/callback'
PLATFORM_AUDIENCE = 'https://api.openai.com/v1'
PLATFORM_SCOPE = 'openid email profile offline_access'
AUTH_BASE = 'https://auth.openai.com'
API_BASE = 'https://api.openai.com'
IMPERSONATE = 'chrome136'
TTL = 900
MAX_BODY = 16384

SID = re.compile(r'^[A-Za-z0-9_-]{16,128}$')
EMAIL = re.compile(r'^[^\s@<>]{1,128}@[^\s@<>]{1,128}\.[^\s@<>]{1,64}$')
ORG = re.compile(r'^org-[A-Za-z0-9_-]{1,120}$')
KEY_NAME = re.compile(r'^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$')
PROXY = re.compile(r'^socks5h?://[^\s:/@]{1,64}:[^\s:/@]{1,128}@[^\s:/@]{1,255}:\d{1,5}$')


def result(status, code, **fields):
    return {'status': status, 'code': code, **fields}


def mask_email(value):
    try:
        local, _, domain = str(value).partition('@')
        return (local[:2] + '***@' + domain) if domain else '***'
    except Exception:
        return '***'


def log_event(event, **fields):
    """One JSON line per operation on stderr; never contains secrets."""
    record = {'ts': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
              'event': event}
    record.update(fields)
    try:
        sys.stderr.write(json.dumps(record, ensure_ascii=False) + '\n')
        sys.stderr.flush()
    except Exception:
        pass


class Session:
    __slots__ = ('email', 'proxy', 'access_token', 'session_key', 'org', 'project',
                 'role', 'expires', 'dispatched', 'admin_key')

    def __init__(self, email, proxy, expires):
        self.email, self.proxy, self.expires = email, proxy, expires
        self.access_token = self.session_key = self.org = self.project = self.role = ''
        self.dispatched = False
        self.admin_key = None


class ProtocolFlow:
    """Wraps the vendored protocol client; every call is bounded."""

    def __init__(self, proxy):
        from account_register.protocol.register_flow import OpenAIProtocolRegisterClient
        self.proxy = proxy
        self.client = OpenAIProtocolRegisterClient(
            proxy=proxy, on_status=lambda _m: None, impersonate=IMPERSONATE)
        self.session = None

    async def open(self):
        self.session = await self.client._get_session()
        self.session.timeout = (15, 45)
        return self

    async def close(self):
        try:
            await asyncio.wait_for(self.client.close(), timeout=8)
        except Exception:
            pass

    async def sentinel(self, flow, referer):
        return await asyncio.wait_for(
            self.client._sentinel_headers(
                self.client._common_headers(referer), flow, referer), timeout=120)

    async def oauth_login(self, email, password, totp):
        import base64
        import hashlib
        from urllib.parse import parse_qs, urlencode, urlsplit as usplit

        verifier = base64.urlsafe_b64encode(secrets.token_bytes(64)).decode().rstrip('=')[:128]
        challenge = base64.urlsafe_b64encode(
            hashlib.sha256(verifier.encode()).digest()).decode().rstrip('=')
        state = secrets.token_urlsafe(24)
        params = {
            'client_id': PLATFORM_CLIENT_ID, 'response_type': 'code',
            'redirect_uri': PLATFORM_REDIRECT, 'scope': PLATFORM_SCOPE,
            'state': state, 'code_challenge': challenge,
            'code_challenge_method': 'S256', 'audience': PLATFORM_AUDIENCE,
        }
        auth_url = f'{AUTH_BASE}/oauth/authorize?{urlencode(params)}'
        await asyncio.wait_for(self.session.get(
            auth_url, headers={'accept': 'text/html',
                               'referer': 'https://platform.openai.com/'},
            allow_redirects=False), timeout=45)

        headers = await self.sentinel('authorize_continue', auth_url)
        resp = await asyncio.wait_for(self.session.post(
            f'{AUTH_BASE}/api/accounts/authorize/continue',
            json={'username': {'value': email, 'kind': 'email'}},
            headers=headers, allow_redirects=False), timeout=45)
        data = resp.json() if resp.text else {}
        if data.get('error'):
            return None, f"email:{data['error'].get('code')}"

        pw_url = f'{AUTH_BASE}/log-in/password'
        headers = await self.sentinel('username_password_login', pw_url)
        resp = await asyncio.wait_for(self.session.post(
            f'{AUTH_BASE}/api/accounts/password/verify',
            json={'password': password}, headers=headers,
            allow_redirects=False), timeout=45)
        data = resp.json() if resp.text else {}
        if data.get('error'):
            return None, f"password:{data['error'].get('code')}"

        factors = ((data.get('oai-client-auth-session') or {})
                   .get('mfa_challenge_factors') or [])
        factor = next((f for f in factors if f.get('factor_type') == 'totp'), None)
        if factor is None:
            return None, 'no_totp_factor'
        if not totp:
            return None, 'totp_required'

        mfa_url = f"{AUTH_BASE}/mfa-challenge/{factor['id']}"
        headers = await self.sentinel('mfa_issue', mfa_url)
        await asyncio.wait_for(self.session.post(
            f'{AUTH_BASE}/api/accounts/mfa/issue_challenge',
            json={'id': factor['id'], 'type': 'totp', 'force_fresh_challenge': False},
            headers=headers, allow_redirects=False), timeout=45)

        code = totp_now(totp)
        if code is None:
            return None, 'invalid_totp_seed'
        headers = await self.sentinel('mfa_verify', mfa_url)
        resp = await asyncio.wait_for(self.session.post(
            f'{AUTH_BASE}/api/accounts/mfa/verify',
            json={'id': factor['id'], 'type': 'totp', 'code': code},
            headers=headers, allow_redirects=False), timeout=45)
        data = resp.json() if resp.text else {}
        if data.get('error'):
            return None, f"totp:{data['error'].get('code')}"

        continue_url = str(data.get('continue_url') or '')
        codes = parse_qs(usplit(continue_url).query).get('code', [])
        if not codes:
            return None, 'no_authorization_code'
        returned = parse_qs(usplit(continue_url).query).get('state', [''])[0]
        if returned and returned != state:
            return None, 'state_mismatch'

        resp = await asyncio.wait_for(self.session.post(
            f'{AUTH_BASE}/oauth/token',
            data={'grant_type': 'authorization_code',
                  'client_id': PLATFORM_CLIENT_ID, 'code': codes[0],
                  'redirect_uri': PLATFORM_REDIRECT, 'code_verifier': verifier},
            headers={'accept': 'application/json',
                     'content-type': 'application/x-www-form-urlencoded'},
            allow_redirects=False), timeout=45)
        if resp.status_code != 200:
            return None, f'oauth_token_http_{resp.status_code}'
        token = str((resp.json() or {}).get('access_token') or '')
        if not token:
            return None, 'no_access_token'
        return token, None

    async def dashboard_login(self, access_token):
        resp = await asyncio.wait_for(self.session.post(
            f'{API_BASE}/v1/dashboard/onboarding/login', json={'app': 'api'},
            headers={'accept': 'application/json', 'content-type': 'application/json',
                     'authorization': f'Bearer {access_token}',
                     'referer': 'https://platform.openai.com/',
                     'origin': 'https://platform.openai.com'},
            allow_redirects=False), timeout=45)
        if resp.status_code != 200:
            return None, f'dashboard_http_{resp.status_code}'
        user = (resp.json() or {}).get('user') or {}
        key = (user.get('session') or {}).get('sensitive_id')
        if not key:
            return None, 'no_platform_session'
        orgs = ((user.get('orgs') or {}).get('data') or [])
        org = next((o for o in orgs if o.get('is_default')), orgs[0] if orgs else None)
        if not org or not ORG.fullmatch(str(org.get('id') or '')):
            return None, 'no_organization'
        projects = ((org.get('projects') or {}).get('data') or [])
        project = str((projects[0] or {}).get('id') or '') if projects else ''
        return {'session_key': key, 'org': str(org['id']),
                'role': str(org.get('role') or ''), 'project': project}, None

    async def create_admin_key(self, session_key, org, project, name):
        resp = await asyncio.wait_for(self.session.post(
            f'{API_BASE}/v1/dashboard/organizations/{org}/api_keys',
            json={'action': 'create', 'name': name,
                  'project_id': project, 'admin_key': True},
            headers={'accept': 'application/json', 'content-type': 'application/json',
                     'authorization': f'Bearer {session_key}',
                     'openai-organization': org,
                     'referer': 'https://platform.openai.com/',
                     'origin': 'https://platform.openai.com'},
            allow_redirects=False), timeout=60)
        if resp.status_code != 200:
            return None, f'create_http_{resp.status_code}'
        key = ((resp.json() or {}).get('key') or {})
        value = str(key.get('sensitive_id') or '')
        if not value.startswith('sk-admin-'):
            return None, 'unexpected_key_prefix'
        return {'admin_key': value,
                'key_id': str(key.get('tracking_id') or '')}, None


def totp_now(seed):
    """Accept a raw Base32 seed or an otpauth URI; return the current code."""
    try:
        import base64
        import hashlib
        import hmac as hm
        import struct
        from urllib.parse import parse_qs, urlsplit as usplit
        value = (seed or '').strip()
        if value.startswith('otpauth://'):
            q = parse_qs(usplit(value).query)
            if q.get('algorithm', ['SHA1']) != ['SHA1'] or q.get('digits', ['6']) != ['6']:
                return None
            value = (q.get('secret') or [''])[0]
        value = value.replace(' ', '').upper()
        if not re.fullmatch(r'[A-Z2-7]{16,128}', value):
            return None
        raw = base64.b32decode(value + '=' * ((-len(value)) % 8))
        counter = int(time.time()) // 30
        digest = hm.new(raw, struct.pack('>Q', counter), hashlib.sha1).digest()
        offset = digest[-1] & 15
        return f'{(struct.unpack(">I", digest[offset:offset+4])[0] & 0x7fffffff) % 1000000:06d}'
    except Exception:
        return None


def default_proxy():
    """Operator-fixed fallback egress; a per-request proxy always wins."""
    value = os.environ.get('PROTOCOL_DEFAULT_PROXY', '').strip()
    path = os.environ.get('PROTOCOL_DEFAULT_PROXY_FILE', '').strip()
    if path:
        value = Path(path).read_text().strip()
    return value


SESSIONS = {}
LOCK = threading.Lock()
# One operation at a time, including a child whose caller has timed out.
# A timeout says the caller stopped waiting; it does not terminate the child.
OPERATION = threading.Lock()
RUNNING_TASK = None
OPERATION_DEADLINE = 180


def run_bounded(factory, seconds):
    """Bound the caller wait, retaining the child until it really terminates.

    The caller owns OPERATION while launching and committing results. Later
    callers check RUNNING_TASK under that same lock, even after a timeout.
    """
    global RUNNING_TASK
    box = {}

    def target():
        try:
            box['value'] = asyncio.run(factory())
        except BaseException as exc:  # noqa: BLE001 - reported as a class name
            box['error'] = exc

    thread = threading.Thread(target=target, daemon=True)
    RUNNING_TASK = thread
    thread.start()
    thread.join(seconds)
    if thread.is_alive():
        return None, 'OPERATION_TIMEOUT'
    if 'error' in box:
        return None, type(box['error']).__name__
    return box.get('value'), None


def begin_operation():
    if not OPERATION.acquire(blocking=False):
        return False
    if RUNNING_TASK is not None and RUNNING_TASK.is_alive():
        OPERATION.release()
        return False
    return True


def _sweep_locked():
    """Caller owns LOCK throughout expiry and the following state decision."""
    now = time.monotonic()
    for sid in [k for k, v in SESSIONS.items() if v.expires <= now]:
        SESSIONS.pop(sid, None)


def sweep():
    with LOCK:
        _sweep_locked()


def do_login(body):
    sid, email = body.get('session_id'), body.get('email')
    if not begin_operation():
        return 409, result('failed', 'WORKER_BUSY')
    try:
        return _login(body)
    finally:
        OPERATION.release()


def _login(body):
    sid, email = body.get('session_id'), body.get('email')
    password, totp = body.get('password'), body.get('second_factor') or ''
    proxy = body.get('proxy') or default_proxy()
    if not isinstance(sid, str) or not SID.fullmatch(sid):
        return 400, result('failed', 'INVALID_SESSION')
    if not isinstance(email, str) or not EMAIL.fullmatch(email):
        return 400, result('failed', 'INVALID_EMAIL')
    if not isinstance(password, str) or not 1 <= len(password) <= 4096:
        return 400, result('failed', 'INVALID_PASSWORD')
    if not isinstance(totp, str) or len(totp) > 2048:
        return 400, result('failed', 'INVALID_FACTOR')
    if not proxy or not PROXY.fullmatch(proxy):
        return 400, result('failed', 'INVALID_PROXY')

    async def run():
        flow = ProtocolFlow(proxy)
        try:
            await flow.open()
            token, err = await flow.oauth_login(email, password, totp)
            if err:
                return None, 'LOGIN_REJECTED', err
            platform, err = await flow.dashboard_login(token)
            if err:
                return None, 'PLATFORM_SESSION_FAILED', err
            return (token, platform), None, None
        finally:
            try:
                await flow.close()
            except Exception:
                pass

    started = time.monotonic()
    outcome, failure = run_bounded(run, OPERATION_DEADLINE)
    if failure:
        log_event('login', email=mask_email(email), outcome='error',
                  detail=failure, elapsed=round(time.monotonic() - started, 1))
        return 200, result('failed', 'LOGIN_ERROR', detail=failure)
    payload, code, detail = outcome
    if code:
        log_event('login', email=mask_email(email), outcome='failed',
                  detail=f'{code}:{detail}', elapsed=round(time.monotonic() - started, 1))
        return 200, result('failed', code, detail=detail)
    token, platform = payload

    with LOCK:
        _sweep_locked()
        if len(SESSIONS) >= 64:
            return 503, result('failed', 'SESSION_CAPACITY')
        s = Session(email, proxy, time.monotonic() + TTL)
        s.access_token, s.session_key = token, platform['session_key']
        s.org, s.role, s.project = platform['org'], platform['role'], platform['project']
        SESSIONS[sid] = s
    role = 'owner' if platform['role'] == 'owner' else 'member'
    log_event('login', email=mask_email(email), outcome='authenticated',
              organization_id=s.org, role=role, elapsed=round(time.monotonic() - started, 1))
    return 200, result('authenticated', 'IDENTITY_VERIFIED', email=email,
                       organization_id=s.org, organization_role=role)


def do_create(body):
    if not begin_operation():
        return 409, result('failed', 'WORKER_BUSY')
    try:
        return _create(body)
    finally:
        OPERATION.release()


def _create(body):
    sid = body.get('session_id')
    org, name = body.get('organization_id'), body.get('name')
    if not isinstance(sid, str) or not SID.fullmatch(sid):
        return 400, result('failed', 'INVALID_SESSION')
    if not isinstance(org, str) or not ORG.fullmatch(org):
        return 400, result('failed', 'INVALID_ORGANIZATION')
    if not isinstance(name, str) or not KEY_NAME.fullmatch(name):
        return 400, result('failed', 'INVALID_KEY_NAME')
    with LOCK:
        _sweep_locked()
        s = SESSIONS.get(sid)
        if s is None:
            return 404, result('failed', 'SESSION_EXPIRED_OR_UNKNOWN')
        if s.email != body.get('email'):
            return 409, result('identity_mismatch', 'SESSION_IDENTITY_MISMATCH')
        if s.org != org:
            return 409, result('identity_mismatch', 'ORGANIZATION_MISMATCH')
        if s.dispatched:
            if s.admin_key:
                return 200, result('created', 'ADMIN_KEY_CREATED', **s.admin_key)
            return 409, result('outcome_unknown', 'CREATE_ALREADY_DISPATCHED')
        if s.role != 'owner':
            return 409, result('owner_required', 'ORGANIZATION_OWNER_REQUIRED')
        s.dispatched = True
        session_key, project, email = s.session_key, s.project, s.email

    async def run():
        flow = ProtocolFlow(s.proxy)
        try:
            await flow.open()
            return await flow.create_admin_key(session_key, org, project, name)
        finally:
            try:
                await flow.close()
            except Exception:
                pass

    started = time.monotonic()
    outcome, failure = run_bounded(run, OPERATION_DEADLINE)
    if failure:
        with LOCK:
            if sid in SESSIONS:
                SESSIONS[sid].dispatched = True
        log_event('create_key', organization_id=org, outcome='unconfirmed',
                  detail=failure, elapsed=round(time.monotonic() - started, 1))
        return 200, result('outcome_unknown', 'CREATE_UNCONFIRMED', detail=failure)
    created, err = outcome
    if err:
        with LOCK:
            if sid in SESSIONS:
                SESSIONS[sid].dispatched = True
        log_event('create_key', organization_id=org, outcome='failed', detail=err,
                  elapsed=round(time.monotonic() - started, 1))
        return 200, result('failed', 'CREATE_REJECTED', detail=err)

    payload = {'email': email, 'organization_id': org,
               'organization_role': 'owner', **created}
    with LOCK:
        if sid in SESSIONS:
            SESSIONS[sid].admin_key = payload
    log_event('create_key', organization_id=org, outcome='created',
              key_id=created.get('key_id', ''), elapsed=round(time.monotonic() - started, 1))
    return 200, result('created', 'ADMIN_KEY_CREATED', **payload)


def do_cancel(body):
    sid = body.get('session_id')
    if not isinstance(sid, str) or not SID.fullmatch(sid):
        return 400, result('failed', 'INVALID_SESSION')
    with LOCK:
        SESSIONS.pop(sid, None)
    return 200, result('failed', 'CANCELLED')


def server_handler(token):
    class Handler(BaseHTTPRequestHandler):
        protocol_version = 'HTTP/1.1'

        def log_message(self, *_):
            pass

        def log_error(self, *_):
            pass

        def reply(self, code, value):
            data = json.dumps(value, separators=(',', ':')).encode()
            self.send_response(code)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Content-Length', str(len(data)))
            self.send_header('Connection', 'close')
            self.end_headers()
            self.close_connection = True
            try:
                self.wfile.write(data)
            except (BrokenPipeError, ConnectionResetError):
                pass

        def authorized(self):
            values = self.headers.get_all('Authorization') or []
            return len(values) == 1 and hmac.compare_digest(
                values[0].encode(), ('Bearer ' + token).encode())

        def do_GET(self):
            if not self.authorized():
                return self.reply(401, result('failed', 'UNAUTHORIZED'))
            if self.path != '/healthz':
                return self.reply(404, result('failed', 'UNKNOWN_ENDPOINT'))
            self.reply(200, result('authenticated', 'READY'))

        def do_POST(self):
            if not self.authorized():
                return self.reply(401, result('failed', 'UNAUTHORIZED'))
            if self.path not in ('/login', '/create-key', '/cancel'):
                return self.reply(404, result('failed', 'UNKNOWN_ENDPOINT'))
            if self.headers.get('Transfer-Encoding') or len(
                    self.headers.get_all('Content-Length') or []) != 1:
                return self.reply(400, result('failed', 'INVALID_REQUEST'))
            try:
                length = int(self.headers['Content-Length'])
                if not 0 < length <= MAX_BODY:
                    raise ValueError
                body = json.loads(self.rfile.read(length))
                if not isinstance(body, dict):
                    raise ValueError
            except Exception:
                return self.reply(400, result('failed', 'INVALID_REQUEST'))
            handler = {'/login': do_login, '/create-key': do_create,
                       '/cancel': do_cancel}[self.path]
            try:
                code, value = handler(body)
            except Exception:
                code, value = 500, result('failed', 'WORKER_FAILED')
            self.reply(code, value)

    return Handler


def token_from_env():
    value = os.environ.get('PROTOCOL_WORKER_TOKEN', '')
    path = os.environ.get('PROTOCOL_WORKER_TOKEN_FILE', '')
    if bool(value) == bool(path):
        raise ValueError('exactly one token source required')
    if path:
        value = Path(path).read_text().strip()
    if len(value) < 32 or len(value) > 512 or any(c in value for c in ' \t\r\n'):
        raise ValueError('invalid worker token')
    return value


def ensure_home():
    """Node and curl_cffi need a writable HOME; a shared /tmp is not one.

    The image runs on a read-only root, so the directory is created inside the
    tmpfs at startup and restricted to this process. Failure here would make
    Sentinel fail later with an unrelated error, so it is checked up front.
    """
    home = os.environ.get('HOME', '')
    if not home:
        raise ValueError('HOME is not set')
    os.makedirs(home, mode=0o700, exist_ok=True)
    if not os.access(home, os.W_OK | os.X_OK):
        raise ValueError('HOME is not writable')
    return home


def main():
    token = token_from_env()
    ensure_home()
    port = int(os.environ.get('PROTOCOL_LISTEN_PORT', '8092'))
    server = ThreadingHTTPServer(('0.0.0.0', port), server_handler(token))
    server.daemon_threads = True
    try:
        server.serve_forever(poll_interval=0.5)
    finally:
        server.server_close()


if __name__ == '__main__':
    try:
        main()
    except KeyboardInterrupt:
        pass
    except Exception:
        raise SystemExit('protocol worker startup failed')
