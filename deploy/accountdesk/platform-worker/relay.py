"""Loopback SOCKS5 relay that adds upstream credentials Chromium cannot send.

Chromium supports SOCKS5 without authentication only. This relay accepts a
loopback, unauthenticated SOCKS5 connection from the browser and re-originates
it to the operator-configured authenticated upstream proxy. It binds 127.0.0.1
on an ephemeral port, accepts no configuration from a request, and never logs
targets or credentials.
"""
import ipaddress
import select
import socket
import struct
import threading

MAX_HEADER = 512
UPSTREAM_TIMEOUT = 15


class RelayError(Exception):
    pass


def _read_exact(sock, size):
    data = b''
    while len(data) < size:
        chunk = sock.recv(size - len(data))
        if not chunk:
            raise RelayError('short read')
        data += chunk
    return data


def _upstream_handshake(upstream, username, password, host, port):
    upstream.sendall(b'\x05\x01\x02')
    if _read_exact(upstream, 2) != b'\x05\x02':
        raise RelayError('upstream auth method rejected')
    user, secret = username.encode(), password.encode()
    if not 1 <= len(user) <= 255 or not 1 <= len(secret) <= 255:
        raise RelayError('upstream credentials too long')
    upstream.sendall(b'\x01' + bytes([len(user)]) + user + bytes([len(secret)]) + secret)
    if _read_exact(upstream, 2)[1] != 0:
        raise RelayError('upstream authentication failed')
    try:
        addr = ipaddress.ip_address(host)
        atyp = b'\x01' + addr.packed if addr.version == 4 else b'\x04' + addr.packed
    except ValueError:
        name = host.encode('idna')
        if not 1 <= len(name) <= 255:
            raise RelayError('target host invalid')
        atyp = b'\x03' + bytes([len(name)]) + name
    upstream.sendall(b'\x05\x01\x00' + atyp + struct.pack('>H', port))
    reply = _read_exact(upstream, 4)
    if reply[0] != 5 or reply[1] != 0:
        raise RelayError('upstream connect refused')
    if reply[3] == 1:
        _read_exact(upstream, 4 + 2)
    elif reply[3] == 4:
        _read_exact(upstream, 16 + 2)
    elif reply[3] == 3:
        _read_exact(upstream, _read_exact(upstream, 1)[0] + 2)
    else:
        raise RelayError('upstream reply malformed')


def _handle(client, upstream_addr, username, password):
    upstream = None
    try:
        client.settimeout(UPSTREAM_TIMEOUT)
        greeting = _read_exact(client, 2)
        if greeting[0] != 5:
            return
        _read_exact(client, greeting[1])
        client.sendall(b'\x05\x00')
        head = _read_exact(client, 4)
        if head[0] != 5 or head[1] != 1:
            client.sendall(b'\x05\x07\x00\x01\x00\x00\x00\x00\x00\x00')
            return
        if head[3] == 1:
            host = socket.inet_ntoa(_read_exact(client, 4))
        elif head[3] == 4:
            host = socket.inet_ntop(socket.AF_INET6, _read_exact(client, 16))
        elif head[3] == 3:
            host = _read_exact(client, _read_exact(client, 1)[0]).decode('idna')
        else:
            client.sendall(b'\x05\x08\x00\x01\x00\x00\x00\x00\x00\x00')
            return
        port = struct.unpack('>H', _read_exact(client, 2))[0]
        upstream = socket.create_connection(upstream_addr, timeout=UPSTREAM_TIMEOUT)
        _upstream_handshake(upstream, username, password, host, port)
        client.sendall(b'\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00')
        client.settimeout(None)
        upstream.settimeout(None)
        sockets = [client, upstream]
        while True:
            readable, _, broken = select.select(sockets, [], sockets, 60)
            if broken:
                return
            if not readable:
                return
            for source in readable:
                data = source.recv(65536)
                if not data:
                    return
                (upstream if source is client else client).sendall(data)
    except (OSError, RelayError):
        return
    finally:
        for sock in (client, upstream):
            if sock is not None:
                try:
                    sock.close()
                except OSError:
                    pass


class Relay:
    """Loopback-only unauthenticated SOCKS5 front for one authenticated upstream."""

    def __init__(self, upstream_url):
        from urllib.parse import urlsplit
        parsed = urlsplit(upstream_url)
        if parsed.scheme not in ('socks5', 'socks5h') or not parsed.hostname or not parsed.port:
            raise ValueError('relay requires an authenticated socks5 upstream')
        if not parsed.username or not parsed.password:
            raise ValueError('relay requires upstream credentials')
        self.upstream = (parsed.hostname, parsed.port)
        self.username, self.password = parsed.username, parsed.password
        self.server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.server.bind(('127.0.0.1', 0))
        self.server.listen(16)
        self.port = self.server.getsockname()[1]
        self.stopped = threading.Event()
        self.thread = threading.Thread(target=self._accept, daemon=True)

    def _accept(self):
        while not self.stopped.is_set():
            try:
                client, _ = self.server.accept()
            except OSError:
                return
            threading.Thread(target=_handle, args=(client, self.upstream, self.username, self.password), daemon=True).start()

    def start(self):
        self.thread.start()
        return self

    def close(self):
        self.stopped.set()
        try:
            self.server.close()
        except OSError:
            pass
