"""Offline Chrome exercise. Arguments: isolated Vite dist directory, Chrome executable.

Requires Playwright, Python 3.9+ and free IPv4/IPv6 loopback port 1455. The mock
desk uses the production origin string, but all of its documents and APIs are
fulfilled in-process. Only localhost HTTP is allowed onto the network.
"""
import http.client
import json
import mimetypes
from pathlib import Path
import subprocess
import sys
import tempfile
from urllib.parse import urlencode, urlsplit

from playwright.sync_api import sync_playwright

SITE = 'https://test.phuketcore.com'
LOCAL = 'http://localhost:1455/auth/callback'
STATE = 'a' * 64
LINK = 'https://auth.openai.com/oauth/authorize?' + urlencode({
    'state': STATE, 'client_id': 'app_EMoamEEZ73f0CkXaXp7hrann', 'response_type': 'code',
    'redirect_uri': LOCAL, 'code_challenge_method': 'S256', 'code_challenge': 'z' * 43,
    'scope': 'openid profile email offline_access', 'codex_cli_simplified_flow': 'true', 'id_token_add_organizations': 'true'})
USER = {'id': 81, 'username': 'fixture', 'email': 'user@example.invalid', 'role': 'admin', 'status': 'active', 'concurrency': 1}
CSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
dist = Path(sys.argv[1]).resolve()
actions, external = [], []


def mock(route):
    req = route.request
    u = urlsplit(req.url)
    p = u.path
    if u.netloc == 'localhost:1455' and u.scheme == 'http':
        route.continue_(); return
    if u.scheme + '://' + u.netloc != SITE:
        external.append(u.hostname); route.abort(); return
    if p == '/admin/account-desk':
        route.fulfill(path=dist / 'desk.html', headers={'Content-Type': 'text/html', 'Content-Security-Policy': CSP, 'Referrer-Policy': 'no-referrer'}); return
    prefix = '/_account-desk/' + dist.name + '/'
    if p.startswith(prefix):
        asset = (dist / p[len(prefix):]).resolve()
        assert asset.is_relative_to(dist) and asset.is_file()
        route.fulfill(path=asset, content_type=mimetypes.guess_type(asset.name)[0]); return
    if not p.startswith('/api/'):
        route.fulfill(status=204); return
    data = {}
    if req.method == 'POST':
        actions.append(p)
        if p.endswith('/oauth/start'):
            assert req.post_data_json == {'name': 'Fixture'}
            data = {'session_id': 'one-session', 'auth_url': LINK}
        elif p.endswith('/oauth/finish'):
            assert req.post_data_json == {'session_id': 'one-session', 'code': 'offline-fixture', 'state': STATE}
            data = {'name': 'Fixture', 'id': 7, 'status': 'staged', 'checked_at': None, 'published_account_id': None}
        else:
            raise AssertionError('unexpected mutation: ' + p)
    elif p.endswith('/auth/me'): data = USER
    elif p.endswith('/account-desk') or p.endswith('/intake'): data = {'items': [], 'total': 0}
    elif p.endswith('/compliance/status'): data = {'required': False, 'acknowledged': True}
    elif p.endswith('/settings/public'): data = {'site_name': 'Sub2API', 'risk_control_enabled': False}
    route.fulfill(json={'code': 0, 'data': data})


def invalid_request(path, host='localhost:1455'):
    c = http.client.HTTPConnection('127.0.0.1', 1455, timeout=2)
    try:
        c.request('GET', path, headers={'Host': host})
        r = c.getresponse(); assert r.status == 400 and not r.read()
        assert not r.getheader('Access-Control-Allow-Origin')
    finally:
        c.close()


with tempfile.TemporaryDirectory() as folder, sync_playwright() as pw:
    browser = pw.chromium.launch(headless=True, executable_path=sys.argv[2], args=['--no-proxy-server'])
    try:
        ctx = browser.new_context(service_workers='block')
        ctx.route('**/*', mock)
        ctx.add_init_script("if (location.origin === %s) { localStorage.setItem('auth_user',JSON.stringify(%s)); localStorage.setItem('auth_token','fixture'); localStorage.setItem('sub2api_locale','en'); localStorage.setItem('admin_guide_81_admin_v4_interactive','true') }" % (json.dumps(SITE), json.dumps(USER)))
        page = ctx.new_page(); page.set_default_timeout(10000); page.goto(SITE + '/admin/account-desk')
        page.get_by_role('button', name='Authorize account', exact=True).click()
        page.locator('#desk-name').fill('Fixture')
        page.get_by_role('button', name='Get authorization link', exact=True).click()
        with page.expect_download() as dl:
            page.get_by_role('button', name='Download session receiver').click()
        local = Path(folder) / 'receiver.py'; dl.value.save_as(local)
        proc = subprocess.Popen([sys.executable, '-I', str(local)], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            assert proc.stdout.readline().startswith('Ready.'), 'port 1455 or IPv6 unavailable'
            invalid_request('/desk-bridge', 'invalid.test:1455')
            invalid_request('/auth/callback?state=other&code=offline-fixture')
            invalid_request('/auth/callback?state=' + STATE + '&code=offline-fixture&access_token=bogus')
            invalid_request('/auth/callback?state=' + STATE + '&code=one&code=two')
            with ctx.expect_page() as bridge_event:
                page.get_by_role('button', name='Connect receiver').click()
            bridge = bridge_event.value
            link = page.get_by_role('link', name='Open OpenAI authorization')
            link.wait_for(); assert link.get_attribute('href') == LINK
            assert bridge.evaluate('window.opener === null')
            # A fresh top-level window stands in for the final redirect only. No provider visit.
            callback = ctx.new_page()
            with bridge.expect_event('close', timeout=5000):
                callback.goto(LOCAL + '?state=' + STATE + '&code=offline-fixture')
            page.get_by_text('Authorization saved to the desk.', exact=True).wait_for()
            assert callback.url == LOCAL and page.url == SITE + '/admin/account-desk'
            assert bridge.is_closed(), 'bridge stayed open'
            assert not external, 'blocked hostnames: ' + repr(external)
            assert [p.rsplit('/', 1)[-1] for p in actions] == ['start', 'finish']
            assert page.evaluate("!JSON.stringify([localStorage,sessionStorage]).includes('offline-fixture')")
            stdout, stderr = proc.communicate(timeout=4)
            assert proc.returncode == 0 and not stdout and not stderr
            print('PASS: real loopback + detached popup + callback + one finish; four invalid requests rejected, zero provider requests and zero publish calls.')
        finally:
            if proc.poll() is None:
                proc.terminate(); proc.wait(timeout=4)
    finally:
        browser.close()
