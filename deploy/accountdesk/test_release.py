"""Offline fault injection: real release/controller disk transitions, fake Docker & HTTP."""
import json
from pathlib import Path
import re
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import deskctl as d


def write_ui(path, r):
    (path/'assets').mkdir()
    (path/'assets'/'app.js').write_text('export default '+repr(r))
    (path/'desk.html').write_text(f'<script src="/_account-desk/{r}/assets/app.js"></script>')


class Engine(d.Controller):
    def __init__(self,root):
        super().__init__(root); self.images={}; self.slots={}; self.ids={}; self.history=[]; self.running=None; self.fail=''; self.schema='0'*64; self.peers={'core-id':{'Name':'sub2api'}}

    def image(self,r):
        tag='ci:'+r; iid='sha256:'+d.hashlib.sha256(r.encode()).hexdigest(); self.images[tag]=self.images[iid]=(r,iid); return tag

    def call(self,*a,compose=False):
        self.history.append((compose,a)); op=a[0]
        if compose:
            if op=='up':
                name=a[-1]
                if name.startswith('desk-'):
                    ref=self.env['DESK_'+name[5:].upper()+'_IMAGE']; r,iid=self.images[ref]; self.slots[name]=r; self.ids[r]=iid[7:]
                return ''
            if op=='ps': return self.ids[self.slots[a[-1]]]
            if op=='run':
                if self.fail=='migration': raise RuntimeError('migration')
                return ''
            if op=='exec' and a[2]=='edge':
                if 'ps' in a: return 'nginx: worker process is shutting down' if self.fail=='drain' else 'nginx: worker process'
                if self.fail in ('syntax','reload') and ('-t' if self.fail=='syntax' else 'reload') in a:
                    self.fail=''; raise RuntimeError('invalid reload')
                if 'reload' in a:
                    txt=(self.root/'route'/'active.conf').read_text(); match=re.search('X-Accountdesk-Release "(.*?)"',txt)
                    self.running=match.group(1) if match else None
                return ''
            if op=='exec':
                if a[-1].endswith('/readyz'):
                    if self.fail=='ready': raise RuntimeError('candidate not ready')
                    return '302' if self.fail=='redirect' else '200'
                if a[-1].endswith('/health'): return json.dumps({'status':'bad' if self.fail=='core' else 'ok'})
                return '200' if self.fail=='auth' else '401'
        else:
            if op=='ps' or a[:2]==('volume','ls'): return ''
            if a[:2]==('network','inspect'): return json.dumps([{'Driver':'bridge','Scope':'local','IPAM':{'Config':[{'Subnet':'172.19.0.0/24'}]},'Containers':self.peers}])
            if a[:2]==('image','inspect'):
                r,iid=self.images[a[-1]]
                if '--format' in a: return iid
                return json.dumps([{'Id':iid,'Config':{'Labels':{'org.sub2api.accountdesk.release':r}}}])
            if a[:2]==('image','ls'): return 'exists' if a[-1] in self.images else ''
            if a[:2]==('image','tag'): self.images[a[-1]]=self.images[a[-2]]; return ''
            if op=='run': return self.schema+'  /app/desk-schema.sql'
            if op=='inspect': return 'sha256:'+a[-1]
            if op=='cp':
                r=next(r for r,cid in self.ids.items() if a[1].startswith(cid+':')); write_ui(Path(a[-1]),'wrong' if self.fail=='asset' else r); return ''
        raise AssertionError(a)

    def http(self,path,method='GET'):
        if path==d.ASSETS+'bridge.js': return 200,None,(d.HERE/'bridge.js').read_bytes()
        if path.startswith(d.ASSETS): return 200,None,(self.root/'public'/path[len(d.ASSETS):]).read_bytes()
        if self.running is None: return 503,None,b''
        r=self.running
        if path in d.PAGES: return 200,r,(self.root/'public'/r/'desk.html').read_bytes()
        if path==d.PROBE: return (503 if self.fail=='post:'+r else 200),r,b''
        return 401,r,b''


class Tests(unittest.TestCase):
    def setUp(self):
        directory=tempfile.TemporaryDirectory(); self.addCleanup(directory.cleanup); self.root=Path(directory.name)
        d.init(self.root,SimpleNamespace(core_network='desk-gateway',core_endpoint='sub2api',subnet='172.30.244.0/28',port=18091,edge_image='nginx:stable-alpine',pg_image='postgres:16-alpine'))
        self.c=Engine(self.root)

    def publish(self,r): self.c.release(r,self.c.image(r))
    def committed(self): return d.load(self.root/'deployment.json')['active']['release']

    def test_publish_rollback_old_assets_and_exact_routes(self):
        self.publish('a'); self.publish('b'); self.assertEqual(self.c.running,'b'); self.c.release()
        self.assertEqual((self.c.running,self.committed()),('a','a')); self.assertEqual(self.c.slots,{'desk-blue':'a','desk-green':'b'})
        for r in 'ab': self.assertEqual(self.c.http(d.ASSETS+r+'/assets/app.js')[0],200)
        conf=(self.root/'main-site.include').read_text(); self.assertEqual(re.findall(r'^location (.*?) \{',conf,re.M),[f'= {p}' for p in (*d.PAGES,d.INTAKE,d.STEP)]+['^~ '+d.ASSETS]); self.assertNotIn('/oauth',conf)
        self.assertTrue(all('prune' not in args and 'down' not in args and 'restart' not in args for _,args in self.c.history))
        self.assertTrue(all('edge' in args for _,args in self.c.history if 'reload' in args))

    def test_failures_leave_old_route_and_release_is_burned(self):
        self.publish('a')
        for idx,fault in enumerate(('migration','ready','core','auth','asset','syntax','reload','post:bad7')):
            with self.subTest(fault=fault):
                self.c.fail=fault; r='bad'+str(idx)
                with patch.object(d.time,'monotonic',side_effect=lambda seq=iter(range(0,10000,20)): next(seq)):
                    with self.assertRaises(RuntimeError): self.publish(r)
                self.assertEqual((self.c.running,self.committed()),('a','a')); self.assertFalse((self.root/'switch.pending').exists())
                self.c.fail=''; self.c.verify(d.load(self.root/'deployment.json')['active'])
                with self.assertRaisesRegex(RuntimeError,'already reserved'): self.publish(r)

    def test_failed_candidate_overwrote_standby_rollback_rehydrates(self):
        self.publish('first'); self.publish('second'); self.c.fail='ready'
        with self.assertRaises(RuntimeError): self.publish('third')
        self.assertEqual(self.c.slots['desk-blue'],'third'); self.c.fail=''; self.c.release(); self.assertEqual(self.c.slots['desk-blue'],'first'); self.assertEqual(self.committed(),'first')

    def test_interrupted_switch_recovers_durable_ledger(self):
        self.publish('stable'); old=d.load(self.root/'deployment.json')['active']; self.c.running='interrupted'
        d.atomic(self.root/'route'/'active.conf',d.render(dict(old,release='interrupted'))); d.save(self.root/'switch.pending',{})
        self.c.recover(); self.assertEqual(self.c.running,'stable'); self.assertFalse((self.root/'switch.pending').exists())

    def test_schema_change_aborts_before_migration(self):
        self.publish('r1'); self.c.history.clear(); self.c.schema='1'*64
        with self.assertRaisesRegex(RuntimeError,'schema differs'): self.publish('r2')
        self.assertFalse(any(compose and args[0]=='run' for compose,args in self.c.history)); self.assertEqual(self.c.running,'r1')

    def test_private_secrets_and_core_dsn_rejected_before_docker(self):
        for key in ('ingress','app-password','bootstrap-password','encryption-key'):
            self.assertRegex((self.root/'secrets'/key).read_text().strip(),'^[0-9a-f]{64}$')
        self.assertEqual(len({(self.root/'secrets'/key).read_bytes() for key in ('ingress','app-password','bootstrap-password','encryption-key')}),4)
        d.atomic(self.root/'secrets'/'dsn','postgres://x@core:5432/accountdesk');
        with self.assertRaisesRegex(RuntimeError,'DSN'): self.publish('bad')
        self.assertEqual(self.c.history,[])

    def test_draining_worker_blocks_slot_reuse_and_redirect_fails_closed(self):
        self.publish('a'); self.c.fail='drain'
        with patch.object(d.time,'monotonic',side_effect=[0,10]), self.assertRaisesRegex(RuntimeError,'workers still draining'): self.publish('b')
        self.assertFalse((self.root/'releases'/'b').exists()); self.c.fail='redirect'
        with self.assertRaisesRegex(RuntimeError,'exactly 200'): self.publish('b')
        self.assertEqual((self.c.running,self.committed()),('a','a'))

    def test_disk_floor_blocks_new_release_before_docker(self):
        with patch.object(d.shutil,'disk_usage',return_value=SimpleNamespace(free=1)):
            with self.assertRaisesRegex(RuntimeError,'disk floor'): self.publish('r1')
        self.assertEqual(self.c.history,[]); self.assertFalse((self.root/'releases'/'r1').exists())

    def test_rejects_shared_data_network_and_changed_core_identity(self):
        self.c.peers['rogue']={'Name':'production-redis'}
        with self.assertRaisesRegex(RuntimeError,'approved core'): self.publish('wrong-network')
        self.assertIsNone(self.c.running); del self.c.peers['rogue']; self.publish('stable')
        self.c.peers={'new-id':{'Name':'sub2api'}}
        with self.assertRaisesRegex(RuntimeError,'identity changed'): self.publish('unstable')
        self.assertEqual(self.c.running,'stable')

    def test_streaming_and_site_security_headers(self):
        host=(self.root/'main-site.include').read_text(); edge=d.render({'release':'r','slot':'green'})
        for conf in (host,edge):
            self.assertIn('proxy_http_version 1.1;',conf); self.assertIn('proxy_request_buffering off;',conf); self.assertIn('client_body_in_file_only off;',conf)
        self.assertIn('client_max_body_size 1m;',host); self.assertIn("script-src 'self'",edge); self.assertIn("frame-ancestors 'none'",edge)

    def test_lock_and_invalid_release(self):
        with d.locked(self.root), self.assertRaisesRegex(RuntimeError,'holds the release lock'), d.locked(self.root): pass
        with self.assertRaisesRegex(RuntimeError,'invalid release ID'): self.c.register('../escape','unused')
        with self.assertRaisesRegex(RuntimeError,'label mismatch'): self.c.register('wrong',self.c.image('actual'))

    def test_bundle_rejects_symlink(self):
        root=self.root/'public'; write_ui(root,'ok'); (root/'assets'/'extra').symlink_to('/etc/passwd')
        with self.assertRaisesRegex(RuntimeError,'symlink'): d.bundle(root,'ok')

    def test_first_release_readiness_failure_remains_closed(self):
        self.c.fail='ready'
        with self.assertRaises(RuntimeError): self.publish('r1')
        self.assertEqual(self.c.http(d.PROBE)[0],503); self.assertIsNone(d.load(self.root/'deployment.json')['active'])

    def test_env_excludes_core_docker_context_and_host_proxy(self):
        import os
        with patch.dict(os.environ,{'POSTGRES_PASSWORD':'core-secret','DOCKER_HOST':'tcp://remote:2375','COMPOSE_PROJECT_NAME':'core','HTTP_PROXY':'bad'}):
            c=d.Controller(self.root); self.assertTrue(set(c.env).isdisjoint({'POSTGRES_PASSWORD','DOCKER_HOST','COMPOSE_PROJECT_NAME','HTTP_PROXY'})); self.assertIn('unix://',c.docker[-1]); self.assertIn(d.PROJECT,c.compose)


if __name__=='__main__': unittest.main()
