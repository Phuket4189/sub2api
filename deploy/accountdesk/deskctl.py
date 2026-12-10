#!/usr/bin/env python3
"""Local-only Account Desk two-slot release controller (Python 3.9+)."""
import argparse
import contextlib
import fcntl
import hashlib
import http.client
import ipaddress
import json
import os
from pathlib import Path
import re
import selectors
import secrets
import shutil
import stat
import subprocess
import sys
import tempfile
import time
from html.parser import HTMLParser

HERE = Path(__file__).resolve().parent
PROJECT = 'accountdesk-release'
PAGES = ('/admin/account-desk', '/admin/account-desk/settings')
INTAKE = '/api/v1/admin/account-desk/intake'
STEP = '/api/v1/admin/account-desk/step-up'
ASSETS = '/_account-desk/'
PROBE = '/__accountdesk_private_ready'
VALID_ID = re.compile(r'[A-Za-z0-9][A-Za-z0-9._-]{0,63}')
EMPTY = {'active': None, 'previous': None}


def require(ok, msg):
    if not ok:
        raise RuntimeError(msg)


def syncdir(p):
    fd = os.open(p, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic(p, text, mode=0o600):
    with tempfile.NamedTemporaryFile(dir=p.parent, delete=False) as f:
        os.fchmod(f.fileno(), mode)
        f.write(text.encode()); f.flush(); os.fsync(f.fileno())
    os.replace(f.name, p)
    syncdir(p.parent)


def save(p, obj):
    atomic(p, json.dumps(obj, sort_keys=True) + '\n')


def load(p):
    return json.loads(p.read_text())


@contextlib.contextmanager
def locked(root):
    with (root/'lock').open('a') as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise RuntimeError('another Account Desk operation holds the release lock') from None
        yield


def host_include(port, token):
    # A server-level include containing only the five owned locations.
    directives = [f'= {p}' for p in (*PAGES, INTAKE, STEP)] + [f'^~ {ASSETS}']
    return ''.join(f'''location {loc} {{
    proxy_pass http://127.0.0.1:{port};
    proxy_set_header Host $host;
    proxy_set_header X-Accountdesk-Ingress {token};
    proxy_set_header X-Accountdesk-Client-IP $remote_addr;
    proxy_set_header User-Agent $http_user_agent;
    proxy_http_version 1.1;
    proxy_request_buffering off;
    proxy_buffering off;
    client_body_in_file_only off;
    client_max_body_size 1m;
    access_log off;
    proxy_cache off;
    proxy_next_upstream off;
}}
''' for loc in directives)


def render(active):
    if active is None:
        return ''.join(f'location = {p} {{ return 503; }}\n' for p in (*PAGES, INTAKE, STEP, PROBE))
    r, slot = active['release'], active['slot']
    require(VALID_ID.fullmatch(r) and slot in ('blue', 'green'), 'invalid committed route')
    head = f'add_header X-Accountdesk-Release "{r}" always; '
    def proxy(path, upstream=''):
        return f'''location = {path} {{
    set $backend desk-{slot}:8091;
    proxy_pass http://$backend{upstream};
    proxy_set_header X-Accountdesk-Ingress "";
    proxy_http_version 1.1;
    proxy_request_buffering off;
    proxy_buffering off;
    client_body_in_file_only off;
    proxy_set_header X-Accountdesk-Client-IP $http_x_accountdesk_client_ip;
    proxy_set_header User-Agent $http_user_agent;
    proxy_next_upstream off;
    proxy_connect_timeout 2s;
    proxy_read_timeout 12s;
    {head}
}}
'''
    csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
    page_headers = f'add_header Content-Security-Policy "{csp}" always; add_header X-Content-Type-Options nosniff always; add_header Referrer-Policy no-referrer always;'
    pages = ''.join(f'location = {p} {{ alias /desk-public/{r}/desk.html; default_type text/html; {head}{page_headers} add_header Cache-Control "private, no-store" always; }}\n' for p in PAGES)
    return pages + proxy(INTAKE) + proxy(STEP) + proxy(PROBE, '/readyz')


def init(root, args):
    require(not any(p.name != 'lock' for p in root.iterdir()), 'init requires an empty private state directory; restore existing secrets rather than rotating them')
    net = ipaddress.ip_network(args.subnet)
    require(net.version == 4 and net.is_private and net.prefixlen <= 28 and not net.is_loopback and not net.is_link_local, 'choose a free private IPv4 bridge subnet (/28 or larger)')
    require(1024 <= args.port <= 65535 and re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]*', args.core_network) and args.core_network not in ('bridge','host','none'), 'invalid port or dedicated core network name')
    for name in ('secrets', 'route', 'public', 'releases'):
        (root/name).mkdir(mode=0o700 if name in ('secrets', 'releases') else 0o755)
        # The mount root must be traversable by the unprivileged nginx UID.
        if name in ('public','route'):
            (root/name).chmod(0o755)
    pwd = secrets.token_hex(32)
    token = secrets.token_hex(32)
    values = {'app-password':pwd, 'bootstrap-password':secrets.token_hex(32), 'encryption-key':secrets.token_hex(32), 'dsn':f'postgres://accountdesk:{pwd}@accountdesk-db:5432/accountdesk?sslmode=disable'}
    for name, value in values.items():
        atomic(root/'secrets'/name, value+'\n', 0o444)
    atomic(root/'secrets'/'ingress', token+'\n')
    atomic(root/'route'/'ingress.conf', f'if ($http_x_accountdesk_ingress != "{token}") {{ return 403; }}\n', 0o444)
    atomic(root/'route'/'active.conf', render(None), 0o444)
    atomic(root/'main-site.include', host_include(args.port,token))
    save(root/'deployment.json', EMPTY)
    save(root/'settings.json', {'DESK_INSTANCE':secrets.token_hex(16), 'DESK_PORT':str(args.port), 'DESK_SUBNET':str(net),'DESK_EDGE_IP':str(net[2]),'CORE_PROXY_NETWORK':args.core_network,'CORE_ENDPOINT':args.core_endpoint,'PG_IMAGE':args.pg_image,'EDGE_IMAGE':args.edge_image})


class Entries(HTMLParser):
    def __init__(self):
        super().__init__(); self.urls = []; self.scripts = 0

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == 'script':
            self.scripts += 1; self.urls.append(a.get('src',''))
        if tag == 'link' and a.get('rel') in ('stylesheet', 'modulepreload', 'preload'):
            self.urls.append(a.get('href',''))


def bundle(dest, r):
    require(dest.is_dir() and not dest.is_symlink(), 'missing release directory')
    for p in dest.rglob('*'):
        require(not p.is_symlink() and (p.is_dir() or p.is_file()), 'bundle contains symlink or special file')
    html = dest/'desk.html'
    parser = Entries(); parser.feed(html.read_text()); parser.close()
    require(parser.scripts > 0 and (dest/'assets').is_dir(), 'missing module or assets')
    prefix = ASSETS+r+'/'
    for url in parser.urls:
        require(url.startswith(prefix+'assets/') and re.fullmatch(r'[A-Za-z0-9_./-]+',url) and '..' not in url.split('/'), 'wrong release prefix in HTML')
        p = dest/url[len(prefix):]; require(p.is_file() and p.stat().st_size, 'missing entry asset: '+url)
    return parser.urls


class Controller:
    def __init__(self, root):
        self.root = root
        self.settings = load(root/'settings.json')
        self.env = {k:v for k,v in os.environ.items() if k in ('PATH','HOME','LANG','DOCKER_CONFIG','XDG_RUNTIME_DIR')}
        self.env.update(self.settings, DESK_STATE=str(root), COMPOSE_DISABLE_ENV_FILE='1')
        self.env.update({f'DESK_{k}_IMAGE':'accountdesk-release:unused' for k in ('BLUE','GREEN','MIGRATE')})
        sock = os.environ.get('ACCOUNTDESK_DOCKER_SOCKET','/var/run/docker.sock')
        require(sock.startswith('/') and ':' not in sock, 'only a local absolute Unix Docker socket is accepted')
        self.docker = ['docker','--host','unix://'+sock]
        self.compose = self.docker+['compose','--env-file','/dev/null','--project-name',PROJECT,'--file',str(HERE/'compose.yaml')]
        platform = root/'platform-worker.enabled'
        if platform.exists():
            require(platform.read_text().strip() == '1', 'invalid platform worker activation marker')
            require((root/'secrets'/'platform-worker-token').is_file(), 'platform worker credential absent')
            self.compose += ['--file', str(HERE/'compose.platform.yaml')]
        self.token = (root/'secrets'/'ingress').read_text().strip()

    def call(self, *args, compose=False):
        p = subprocess.run((self.compose if compose else self.docker)+list(args), env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, text=True, check=True, timeout=120)
        return p.stdout.strip()

    def dc(self,*args): return self.call(*args, compose=True)

    def guard(self):
        pw = (self.root/'secrets'/'app-password').read_text().strip()
        dsn = (self.root/'secrets'/'dsn').read_text().strip()
        key = (self.root/'secrets'/'encryption-key').read_text().strip()
        require(re.fullmatch('[a-f0-9]{64}',pw) and dsn == f'postgres://accountdesk:{pw}@accountdesk-db:5432/accountdesk?sslmode=disable', 'DSN must target this project accountdesk-db/accountdesk')
        require(re.fullmatch('[a-f0-9]{64}',key) and key != pw, 'invalid independent encryption key')
        label = 'io.sub2api.accountdesk.instance'
        marker = self.settings['DESK_INSTANCE']
        own_slots = set()
        fmt = '{{.ID}}:{{.Label "'+label+'"}}:{{.Label "com.docker.compose.service"}}'
        for val in self.call('ps','-a','--no-trunc','--filter','label=com.docker.compose.project='+PROJECT,'--format',fmt).splitlines():
            cid, identity, service = val.split(':',2)
            require(identity == marker, 'project already belongs to another instance')
            if service in ('desk-blue','desk-green'): own_slots.add(cid)
        volume = PROJECT+'_desk_pg'
        if self.call('volume','ls','--format','{{.Name}}','--filter','name=^'+volume+'$'):
            attrs = json.loads(self.call('volume','inspect',volume))[0]
            require((attrs.get('Labels') or {}).get(label)==marker, 'database volume belongs to another instance')
        network = json.loads(self.call('network','inspect',self.settings['CORE_PROXY_NETWORK']))[0]
        require(network['Driver']=='bridge' and network['Scope']=='local', 'core proxy must be an existing local private bridge')
        ranges = [ipaddress.ip_network(cfg['Subnet']) for cfg in network['IPAM']['Config'] if cfg.get('Subnet')]
        require(ranges and all(n.is_private for n in ranges), 'core proxy subnet must be private')
        peers = {cid:node['Name'] for cid,node in network['Containers'].items() if cid not in own_slots}
        require(list(peers.values()) == [self.settings['CORE_ENDPOINT']], 'dedicated proxy network must contain only the approved core API endpoint and desk slots; refuse shared data/redis networks')
        endpoint_id = next(iter(peers)); identity = self.root/'core-endpoint.id'
        if identity.exists(): require(identity.read_text().strip()==endpoint_id, 'core endpoint identity changed; review required')
        else: atomic(identity,endpoint_id+'\n')
        require((HERE/'bridge.js').is_file() and (HERE/'bridge.js').stat().st_size, 'bridge.js absent')

    def infra(self):
        self.guard()
        self.dc('up','-d','--pull','never','--no-build','--no-recreate','--no-deps','--wait','--wait-timeout','65','accountdesk-db','edge')

    def capacity(self, extra=0):
        require(shutil.disk_usage(self.root).free >= (1 << 30) + extra, 'desk state disk floor requires 1 GiB free plus candidate image size')

    def register(self,r,image):
        require(VALID_ID.fullmatch(r), 'invalid release ID')
        record = self.root/'releases'/r
        require(not record.exists() and not (self.root/'public'/r).exists(), 'release ID already reserved; use a fresh ID')
        info = json.loads(self.call('image','inspect',image))[0]
        self.capacity(int(info.get('Size',0)))
        require((info['Config'].get('Labels') or {}).get('org.sub2api.accountdesk.release')==r, 'release label mismatch')
        tag = 'accountdesk-release:build-'+r
        require(not self.call('image','ls','-q',tag), 'release image tag already exists')
        iid = info['Id']; require(re.fullmatch('sha256:[a-f0-9]{64}',iid), 'invalid local image ID')
        # Reserve even if a subsequent preflight fails; never recycle a published URL.
        record.mkdir(); syncdir(record.parent)
        self.call('image','tag',iid,tag)
        schema = self.call('run','--rm','--network','none','--pull','never','--read-only','--cap-drop','ALL','--security-opt','no-new-privileges','--memory','32m','--cpus','0.25','--pids-limit','16','--entrypoint','sha256sum',tag,'/app/desk-schema.sql').split()[0]
        require(re.fullmatch('[0-9a-f]{64}',schema), 'missing schema fingerprint')
        meta = {'release':r,'image':tag,'id':iid,'schema':schema}; save(record/'image.json',meta)
        return meta

    def prepare(self, meta, slot, old, fresh):
        require(old is None or old['schema']==meta['schema'], 'live schema differs; require a separately reviewed expand/contract migration')
        require(self.call('image','inspect','--format','{{.Id}}',meta['image'])==meta['id'], 'release image changed or missing')
        self.env['DESK_'+slot.upper()+'_IMAGE'] = meta['image']; self.env['DESK_MIGRATE_IMAGE'] = meta['image']
        if fresh:
            self.dc('run','--rm','-T','--no-deps','--pull','never','migrate')
        name = 'desk-'+slot
        self.dc('up','-d','--pull','never','--no-build','--no-deps',name)
        cid = self.dc('ps','-q',name)
        require(re.fullmatch('[a-f0-9]{12,64}',cid), 'candidate is not running')
        require(self.call('inspect','--format','{{.Image}}',cid)==meta['id'], 'candidate is running wrong image')
        curl = ('exec','-T',name,'curl','--noproxy','*','--silent','--show-error','--connect-timeout','2','--max-time','5')
        ready = self.dc(*curl,'--fail','--retry','8','--retry-connrefused','--retry-delay','1','-o','/dev/null','-w','%{http_code}','http://127.0.0.1:8091/readyz')
        require(ready=='200','candidate readyz must return exactly 200')
        require(json.loads(self.dc(*curl,'--fail','http://sub2api:8080/health')).get('status')=='ok', 'core health check failed from candidate')
        for path,method in ((INTAKE,'GET'),(STEP,'POST')):
            require(self.dc(*curl,'-X',method,'-o','/dev/null','-w','%{http_code}','http://127.0.0.1:8091'+path)=='401', 'candidate auth preflight failed')
        dest = self.root/'public'/meta['release']
        if fresh:
            with tempfile.TemporaryDirectory(dir=self.root) as stage:
                tmp = Path(stage)/'ui'; tmp.mkdir()
                self.call('cp',cid+':/app/ui/.',str(tmp)); bundle(tmp,meta['release'])
                for p in [tmp,*tmp.rglob('*')]: p.chmod(0o755 if p.is_dir() else 0o644)
                require(not dest.exists(), 'release static directory already exists'); tmp.rename(dest); syncdir(dest.parent)
        for url in bundle(dest,meta['release']):
            code,_,body = self.http(url)
            local = dest/url[len(ASSETS+meta['release']+'/'):]
            require(code==200 and hashlib.sha256(body).digest()==hashlib.sha256(local.read_bytes()).digest(), 'edge serves incorrect entry asset')
        code,_,body = self.http(ASSETS+'bridge.js'); require(code==200 and body==(HERE/'bridge.js').read_bytes(), 'edge bridge mismatch')
        return dict(meta,slot=slot)

    def http(self,path,method='GET'):
        c = http.client.HTTPConnection('127.0.0.1',int(self.settings['DESK_PORT']),timeout=5)
        try:
            c.request(method,path,headers={'X-Accountdesk-Ingress':self.token,'X-Accountdesk-Client-IP':'127.0.0.1','Connection':'close'})
            resp = c.getresponse(); return resp.status,resp.getheader('X-Accountdesk-Release'),resp.read(16*1024*1024+1)
        finally: c.close()

    def switch(self,active):
        atomic(self.root/'route'/'active.conf',render(active),0o444)
        for cmd in (('-t',),('-s','reload')):
            self.dc('exec','-T','edge','nginx','-c','/desk-source/edge.conf',*cmd)
        end = time.monotonic()+12
        while True:
            try:
                self.verify(active); return
            except (OSError,RuntimeError,http.client.HTTPException):
                if time.monotonic()>=end: raise
                time.sleep(0.25)

    def verify(self,active):
        if not active:
            require(self.http(PROBE)[0]==503,'bootstrap route must fail closed'); return
        r = active['release']; html = (self.root/'public'/r/'desk.html').read_bytes()
        for p in PAGES:
            require(self.http(p)==(200,r,html),'page has not switched to requested release')
        for p,method,want in ((PROBE,'GET',200),(INTAKE,'GET',401),(STEP,'POST',401)):
            require(self.http(p,method)[:2]==(want,r),'edge/backend readiness or auth preflight failed')

    def recover(self):
        pending = self.root/'switch.pending'
        if pending.exists():
            self.switch(load(self.root/'deployment.json')['active']); pending.unlink(); syncdir(self.root)

    @contextlib.contextmanager
    def platform_idle(self):
        if not (self.root/'platform-worker.enabled').exists():
            yield
            return
        self.guard()
        # Same session advisory lock used by platformManager.operation. Holding
        # it across cutover closes the check/start race without touching core.
        sql = """DO $guard$
DECLARE busy boolean;
BEGIN
 IF NOT pg_try_advisory_lock(751490114) THEN RAISE EXCEPTION 'platform operation active'; END IF;
 IF to_regclass('public.accountdesk_platform_jobs') IS NOT NULL THEN
  EXECUTE 'SELECT EXISTS(SELECT 1 FROM public.accountdesk_platform_jobs WHERE expires_at>now() AND status IN (''logging_in'',''awaiting_verification'',''challenge_required'',''ready'',''creating_admin_key''))' INTO busy;
  IF busy THEN RAISE EXCEPTION 'platform session active'; END IF;
 END IF;
END $guard$;
SELECT 'ACCOUNTDESK_PLATFORM_RELEASE_LOCKED';
"""
        command = self.docker+['exec','-i',PROJECT+'-accountdesk-db-1','sh','-ec',
            'export PGPASSWORD="$(cat /run/secrets/app_password)"; exec psql -XqAt -h 127.0.0.1 -U accountdesk -d accountdesk -v ON_ERROR_STOP=1']
        with subprocess.Popen(command, env=self.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True) as proc:
            try:
                proc.stdin.write(sql); proc.stdin.flush()
                with selectors.DefaultSelector() as selector:
                    selector.register(proc.stdout, selectors.EVENT_READ)
                    require(selector.select(8), 'platform release lock timed out')
                    require(proc.stdout.readline().strip()=='ACCOUNTDESK_PLATFORM_RELEASE_LOCKED', 'platform task/session active or private release lock unavailable; finish or cancel it before publishing')
                require(proc.poll() is None, 'platform release lock connection closed')
                yield
                require(proc.poll() is None, 'platform release lock connection lost during deployment')
            finally:
                proc.stdin.close()
                try: proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.terminate(); proc.wait(timeout=5)

    def release(self,r=None,image=None):
        with self.platform_idle():
            return self._release_idle(r,image)

    def _release_idle(self,r=None,image=None):
        if r is not None: self.capacity()
        self.infra(); self.recover()
        ledger = self.root/'deployment.json'; state = load(ledger); old = state['active']
        if old:
            deadline = time.monotonic()+6
            while 'nginx: worker process is shutting down' in self.dc('exec','-T','edge','ps','-o','args'):
                require(time.monotonic()<deadline,'old desk edge workers still draining; retry after requests finish')
                time.sleep(.25)
        slot = 'green' if old and old['slot']=='blue' else 'blue'
        if r is None:
            meta = state['previous']; require(meta, 'no previous successful release')
        else:
            meta = self.register(r,image)
        new = self.prepare(meta,slot,old,r is not None)
        pending = self.root/'switch.pending'; save(pending,{'target':new['release']})
        try:
            self.switch(new)
            save(ledger,{'active':new,'previous':old})
        except BaseException:
            # Recover using the durable ledger, including interruptions around rename.
            self.recover(); raise
        pending.unlink(); syncdir(self.root)
        print(f"active={new['release']} slot={slot} previous={old['release'] if old else '-'}")


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--state', type=Path, default=Path('/var/lib/accountdesk-release'))
    sp = ap.add_subparsers(dest='cmd', required=True)
    i = sp.add_parser('init'); i.add_argument('--core-network', required=True); i.add_argument('--core-endpoint',default='sub2api'); i.add_argument('--subnet',default='172.30.244.0/28'); i.add_argument('--port',type=int,default=18091)
    i.add_argument('--pg-image',default='postgres:16-alpine'); i.add_argument('--edge-image',default='nginx:stable-alpine')
    p = sp.add_parser('publish'); p.add_argument('release'); p.add_argument('image'); sp.add_parser('rollback');sp.add_parser('recover');sp.add_parser('status')
    a = ap.parse_args(); root = a.state.resolve()
    require(root != Path('/') and not root.is_relative_to(HERE.parents[1]), 'state must live outside source tree')
    if a.cmd=='init': root.mkdir(mode=0o700, parents=True, exist_ok=True)
    info = root.stat(); require(info.st_uid==os.geteuid() and stat.S_IMODE(info.st_mode)==0o700,'state must be owned by operator and mode 0700')
    with locked(root):
        if a.cmd=='init': init(root,a); return
        if a.cmd=='status':
            print(json.dumps({'committed':load(root/'deployment.json'),'needs_recovery':(root/'switch.pending').exists()},indent=2)); return
        c = Controller(root)
        if a.cmd=='recover': c.infra(); c.recover(); c.verify(load(root/'deployment.json')['active'])
        elif a.cmd=='rollback': c.release()
        else: c.release(a.release,a.image)


if __name__=='__main__':
    try: main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError, http.client.HTTPException) as e:
        sys.exit('accountdesk: '+str(e))
