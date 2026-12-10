#!/usr/bin/env python3
"""Account Desk: one official OAuth loopback redirect. Python 3.8+; no dependencies."""
import base64
import contextlib
import json
import re
import secrets
import selectors
import socket
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlsplit

CONFIG = '__DESK_CONFIG__'  # populated by the desk before download; never contains a grant
DESK = 'https://test.phuketcore.com'
LOCAL = 'http://localhost:1455'
CALLBACK = LOCAL + '/auth/callback'
AUTHORIZE = 'https://auth.openai.com/oauth/authorize'


def configuration():
    cfg = json.loads(base64.b64decode(CONFIG, validate=True))
    u = urlsplit(cfg['href'])
    q = parse_qs(u.query, keep_blank_values=True, strict_parsing=True, max_num_fields=16)
    required = {'client_id': 'app_EMoamEEZ73f0CkXaXp7hrann', 'response_type': 'code',
                'redirect_uri': CALLBACK, 'code_challenge_method': 'S256', 'scope': 'openid profile email offline_access',
                'state': cfg['state']}
    if (u.scheme + '://' + u.netloc + u.path != AUTHORIZE or u.fragment or cfg['origin'] != DESK
            or not 0 < cfg['expires'] / 1000 - time.time() <= 600
            or not all(q.get(k) == [v] for k, v in required.items())
            or not all(re.fullmatch('[0-9a-f]{64}', cfg[k]) for k in ('state', 'witness', 'channel'))
            or len(q.get('code_challenge', [])) != 1 or not re.fullmatch('[A-Za-z0-9_-]{43}', q['code_challenge'][0])
            or any(k not in required and k not in ('code_challenge', 'id_token_add_organizations', 'codex_cli_simplified_flow') for k in q)
            or any(q[k] != ['true'] for k in ('id_token_add_organizations', 'codex_cli_simplified_flow') if k in q)):
        raise ValueError('invalid or expired configuration')
    return cfg


BRIDGE = '''
let parentWindow, channel;
const deadline = setTimeout(stop, Math.max(0, expiry - Date.now()));
function stop() {
  clearTimeout(deadline); removeEventListener('message', receive);
  if (channel) { channel.close(); channel = null; }
  parentWindow = null;
  document.querySelector('p').textContent = 'Receiver disconnected. You can close this window.';
  window.close();
}
function receive(e) {
  if (window.top !== window || e.origin !== desk || !e.source || !e.data) return;
  if (e.data.type === 'desk.stop' && e.source === parentWindow) { stop(); return; }
  if (Date.now() >= expiry) { stop(); return; }
  if (e.data.type === 'desk.identify' && !channel) {
    parentWindow = e.source;
    parentWindow.postMessage({type:'desk.identify', witness}, desk);
  } else if (e.source === parentWindow && e.data.type === 'desk.pair' && !channel && /^[a-f0-9]{64}$/.test(e.data.channel)) {
    channel = new BroadcastChannel(e.data.channel);
    channel.onmessage = event => {
      if (Date.now() >= expiry) return;
      const d = event.data;
      if (!d || d.type !== 'desk.callback') return;
      parentWindow.postMessage({type:'desk.callback', witness, code:d.code, state:d.state, denied:d.denied}, desk);
      channel.postMessage('received'); channel.close();
    };
    parentWindow.postMessage({type:'desk.paired', witness}, desk);
    document.querySelector('p').textContent = 'Connected. Return to Account Desk to open OpenAI. Keep this window open.';
  }
}
addEventListener('message', receive);
'''

RETURN = '''
const p = new URLSearchParams(location.search), fragment = location.hash;
const code = p.get('code'), state = p.get('state'), denied = p.has('error');
history.replaceState(null, '', '/auth/callback');
if (!fragment && Date.now() < expiry && window.top === window) {
  const bus = new BroadcastChannel(channel);
  bus.onmessage = event => {
    if (event.data !== 'received') return;
    bus.close(); document.querySelector('p').textContent = 'Delivered. Return to Account Desk for the result.';
  };
  bus.postMessage({type:'desk.callback', code, state, denied});
}
'''


def callback_ok(target, state):
    u = urlsplit(target)
    if not target.startswith('/auth/callback?') or u.path != '/auth/callback' or u.fragment:
        return False
    q = parse_qs(u.query, keep_blank_values=True, strict_parsing=True, max_num_fields=8)
    if q.get('state') != [state] or any(len(v) != 1 for v in q.values()):
        return False
    if 'error' in q:
        return set(q) <= {'state', 'error', 'error_description', 'error_uri'} and bool(q['error'][0])
    return (set(q) <= {'state', 'code', 'scope', 'iss'} and len(q.get('code', [])) == 1
            and re.fullmatch('[!-~]{1,8192}', q['code'][0]) is not None)


def handler(cfg, used):
    class Handler(BaseHTTPRequestHandler):
        timeout = 1

        def log_message(self, *_):
            pass  # Never log request targets.

        def page(self, script, declarations, text):
            nonce = secrets.token_hex(16)
            content = ("<!doctype html><meta charset=utf-8><title>Account Desk</title><p>" + text +
                       "</p><script nonce='" + nonce + "'>(()=>{" + declarations + script + '})();</script>').encode()
            self.send_response(200)
            self.send_header('Content-Type', 'text/html; charset=utf-8')
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Referrer-Policy', 'no-referrer')
            self.send_header('X-Content-Type-Options', 'nosniff')
            self.send_header('Content-Security-Policy', "default-src 'none'; script-src 'nonce-" + nonce + "'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
            self.end_headers()
            self.wfile.write(content)

        def do_GET(self):
            if (self.headers.get_all('Host') != ['localhost:1455'] or len(self.path) > 16384
                    or self.requestline.split()[1] != self.path
                    or used[0] or time.time() * 1000 >= cfg['expires']):
                return self.send_error(400)
            expiry = 'const expiry=' + str(int(cfg['expires'])) + ';'
            if self.path == '/desk-bridge':
                return self.page(BRIDGE, expiry + 'const desk=' + json.dumps(DESK) + ',witness=' + json.dumps(cfg['witness']) + ';',
                                 'Waiting for the Account Desk tab. If pairing fails, return there and use manual completion.')
            try:
                valid = callback_ok(self.path, cfg['state'])
            except ValueError:
                valid = False
            if not valid:
                return self.send_error(400)
            used[0] = True
            self.page(RETURN, expiry + 'const channel=' + json.dumps(cfg['channel']) + ';',
                      'Sending to the paired desk window. If this message remains, start a new session on Account Desk.')

        def send_error(self, code, *_, **__):
            self.send_response(code)
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Referrer-Policy', 'no-referrer')
            self.end_headers()
    return Handler


class LocalServer(HTTPServer):
    allow_reuse_address = False

    def server_bind(self):
        if hasattr(socket, 'SO_EXCLUSIVEADDRUSE'):
            self.socket.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        else:
            # Immediate sequential sessions after TCP TIME_WAIT; never set SO_REUSEPORT.
            self.socket.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        if self.address_family == socket.AF_INET6:
            self.socket.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 1)
        # HTTPServer.server_bind also resolves a hostname; no DNS is needed.
        self.socket.bind(self.server_address)

    def handle_error(self, *_):
        pass


class LocalV6(LocalServer):
    address_family = socket.AF_INET6


def main():
    cfg = configuration()
    used = [False]
    h = handler(cfg, used)
    deadline = time.monotonic() + min(600, cfg['expires'] / 1000 - time.time())
    with contextlib.ExitStack() as stack:
        sel = stack.enter_context(selectors.DefaultSelector())
        # Claim both localhost families or fail closed; no wildcard or alternate port.
        for cls, addr in ((LocalServer, '127.0.0.1'), (LocalV6, '::1')):
            srv = stack.enter_context(cls((addr, 1455), h))
            sel.register(srv, selectors.EVENT_READ, srv)
        print('Ready. Choose Connect receiver on Account Desk. Ctrl+C stops this session.', flush=True)
        while not used[0] and time.monotonic() < deadline:
            for key, _ in sel.select(max(0, min(1, deadline - time.monotonic()))):
                key.data.handle_request()
                if used[0]:
                    break


if __name__ == '__main__':
    try:
        main()
    except KeyboardInterrupt:
        pass
    except Exception:
        sys.exit('Receiver unavailable: use a fresh download, enable both localhost families and free port 1455, or finish manually.')
