"""Pure tests plus real Chromium synthetic official-origin pages; zero provider traffic."""
import contextlib
import hashlib
import http.client
import importlib.util
import io
import json
import os
from pathlib import Path
import sys
import threading
import time
import unittest
from http.server import ThreadingHTTPServer

spec=importlib.util.spec_from_file_location('platform_worker',Path(__file__).with_name('worker.py'))
w=importlib.util.module_from_spec(spec);sys.modules[spec.name]=w;spec.loader.exec_module(w)
SID='fixture-session-123456789';ISS='fixture-issuance-123456789';EMAIL='owner@example.invalid';ORG='org-fixture123'
KEY='sk-admin-'+'fixture_key_only_123456789'

class FakeUI:
    created=0
    closed=0
    def __init__(self,**kwargs):
        self.environment=kwargs
    def login(self,email,password,factor,deadline):return w.result('verification_required','MANUAL_CODE_REQUIRED',verification_kind='one_time_code')
    def verify(self,email,code,deadline):return w.result('authenticated','IDENTITY_VERIFIED',email=email,organization_id=ORG,organization_role='owner')
    def create(self,email,org,name,dispatch,deadline):
        dispatch();self.created+=1
        return w.result('created','ADMIN_KEY_CREATED',email=email,organization_id=org,organization_role='owner',admin_key=KEY,key_id='key_fixture')
    def close(self):self.closed+=1

class EngineTests(unittest.TestCase):
    def setUp(self):
        self.ui=FakeUI();self.now=0;self.e=w.Engine(lambda **kw:self.ui,clock=lambda:self.now)
    def tearDown(self):self.e.close()
    def login(self):return self.e.execute('/login',{'session_id':SID,'email':EMAIL,'password':'fixture-password'})
    def ready(self):self.login();self.e.execute('/verify',{'session_id':SID,'code':'123456'})
    def create(self,**kw):return self.e.execute('/create-key',dict(session_id=SID,email=EMAIL,organization_id=ORG,name='Fixture key',issuance_id=ISS,**kw))
    def test_session_single_account_expiry(self):
        self.assertEqual(self.login()[1]['status'],'verification_required')
        self.assertEqual(self.e.execute('/login',{'session_id':SID+'x','email':EMAIL,'password':'fixture'})[0],409)
        self.assertEqual(self.e.execute('/login',{'session_id':SID,'email':'other@example.invalid','password':'fixture'})[1]['status'],'identity_mismatch')
        self.now=601;self.e.expire();self.assertEqual(self.ui.closed,1)
        self.assertEqual(self.e.execute('/verify',{'session_id':SID,'code':'123456'})[0],404)
    def test_explicit_create_idempotent_receipt_ack(self):
        self.ready();self.assertEqual(self.ui.created,0)
        code,r=self.create();self.assertEqual((code,r['status']),(200,'created'));self.assertEqual(r['admin_key'],KEY)
        self.assertNotIn('admin_key',self.e.session.state)
        self.assertEqual(self.create()[1],r);self.assertEqual(self.ui.created,1)
        self.assertEqual(self.e.execute('/receipt',{'session_id':SID,'issuance_id':ISS})[1],r)
        self.assertEqual(self.e.execute('/create-key',{'session_id':SID,'email':EMAIL,'organization_id':ORG,'name':'second','issuance_id':ISS+'x'})[1]['status'],'outcome_unknown')
        self.e.execute('/ack',{'session_id':SID,'issuance_id':ISS});self.assertIsNone(self.e.session)
        self.assertNotIn('admin_key',self.create()[1]);self.assertEqual(self.ui.created,1)
    def test_identity_before_any_create(self):
        self.ready()
        for payload in [{'session_id':SID,'email':'other@example.invalid','organization_id':ORG,'name':'Key','issuance_id':ISS},{'session_id':SID,'email':EMAIL,'organization_id':'org-other','name':'Key','issuance_id':ISS}]:
            self.assertEqual(self.e.execute('/create-key',payload)[1]['status'],'identity_mismatch')
        self.assertEqual(self.ui.created,0)
    def test_after_dispatch_exceptions_are_unknown_and_redacted(self):
        self.ready()
        def fail(email,org,name,dispatch,deadline):dispatch();raise RuntimeError(KEY+' cookie password')
        self.ui.create=fail
        _,r=self.create();self.assertEqual(r,w.result('outcome_unknown','CREATE_UNCONFIRMED'))
        self.assertEqual(self.create()[1]['code'],'CREATE_ALREADY_DISPATCHED')
        self.assertNotIn(KEY,json.dumps(r))
    def test_cancel_preserves_receipt(self):
        self.ready();self.create();self.e.execute('/cancel',{'session_id':SID})
        self.assertEqual(self.ui.closed,1)
        self.assertEqual(self.e.execute('/receipt',{'session_id':SID,'issuance_id':ISS})[1]['admin_key'],KEY)
        self.now=601;self.e.expire();self.assertIsNone(self.e.session)
    def test_invalid_input_and_totp(self):
        self.assertEqual(self.e.execute('/login',{'session_id':'short'})[0],400)
        self.assertEqual(w.totp('GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ',59),'287082')
        for factor in ['secret', 'JBSWY3DPEHPK3PXP?bad','otpauth://totp/x?secret=JBSWY3DPEHPK3PXP&digits=8']:
            with self.assertRaises(ValueError):w.totp(factor)
        for url in ['https://platform.openai.com.evil.invalid','http://platform.openai.com','https://platform.openai.com:444/','https://u:p@platform.openai.com','https://platform.openai.com@evil.invalid']:
            self.assertFalse(w.exact_origin(url,{'platform.openai.com'}))

class DispatcherTests(unittest.TestCase):
    def test_one_executor_thread_busy_and_cancel_release(self):
        entered=threading.Event();release=threading.Event();ids=[]
        class SlowUI(FakeUI):
            def __init__(self,**kw):ids.append(threading.get_ident());super().__init__(**kw)
            def login(self,*args):
                ids.append(threading.get_ident());entered.set();release.wait(3)
                return super().login(*args)
            def verify(self,*args):ids.append(threading.get_ident());return super().verify(*args)
            def close(self):ids.append(threading.get_ident());super().close()
        d=w.Dispatcher(w.Engine(SlowUI));responses=[]
        caller=threading.Thread(target=lambda:responses.append(d.call('/login',{'session_id':SID,'email':EMAIL,'password':'fixture-password'})))
        try:
            caller.start();self.assertTrue(entered.wait(2))
            self.assertEqual(d.call('/verify',{'session_id':SID,'code':'123456'})[0],409)
            release.set();caller.join(4);self.assertFalse(caller.is_alive())
            self.assertEqual(d.call('/verify',{'session_id':SID,'code':'123456'})[1]['status'],'authenticated')
            self.assertEqual(d.call('/cancel',{'session_id':SID})[1]['code'],'CANCELLED')
            self.assertIsNone(d.engine.session)
            self.assertEqual(len(set(ids)),1);self.assertNotEqual(ids[0],threading.get_ident())
        finally:release.set();caller.join(4);d.close()

    def test_inflight_cancel_signals_owner_thread_and_prevents_creation(self):
        entered=threading.Event();release=threading.Event();ids=[]
        class SlowUI(FakeUI):
            def login(self,*args):entered.set();release.wait(3);return super().login(*args)
            def close(self):ids.append(threading.get_ident());super().close()
        d=w.Dispatcher(w.Engine(SlowUI));responses=[]
        caller=threading.Thread(target=lambda:responses.append(d.call('/login',{'session_id':SID,'email':EMAIL,'password':'fixture'})))
        try:
            caller.start();self.assertTrue(entered.wait(2))
            self.assertEqual(d.call('/cancel',{'session_id':SID+'other'})[0],404)
            self.assertEqual(d.call('/cancel',{'session_id':SID}), (202,w.result('outcome_unknown','CANCEL_REQUESTED')))
            release.set();caller.join(4);self.assertEqual(responses[0][1]['code'],'CANCELLED');self.assertIsNone(d.engine.session)
            self.assertNotEqual(ids[0],threading.get_ident())
            self.assertEqual(d.call('/login',{'session_id':SID+'new','email':EMAIL,'password':'fixture'})[1]['status'],'verification_required')
        finally:release.set();caller.join(4);d.close()

class HTTPTests(unittest.TestCase):
    def test_bad_auth_host_shape_duplicate_and_redaction(self):
        ui=FakeUI();engine=w.Engine(lambda **kw:ui);dispatcher=w.Dispatcher(engine);token='fixtureToken_'+('x'*32)
        server=ThreadingHTTPServer(('127.0.0.1',0),w.server_handler(dispatcher,token));thread=threading.Thread(target=server.serve_forever,daemon=True);thread.start()
        def req(method,path,body='',auth=None,extra=None):
            c=http.client.HTTPConnection('127.0.0.1',server.server_port,timeout=5)
            headers={'Content-Type':'application/json',**(extra or {})}
            if auth:headers['Authorization']=auth
            try:
                c.request(method,path,body=body,headers=headers);r=c.getresponse();return r.status,json.loads(r.read())
            finally:c.close()
        try:
            self.assertEqual(req('GET','/healthz')[0],401)
            self.assertEqual(req('GET','/healthz',auth='Bearer '+token)[0],200)
            self.assertEqual(req('POST','/login','{"session_id":"x","session_id":"y"}',auth='Bearer '+token)[0],400)
            self.assertEqual(req('POST','/login?token=secret','{}',auth='Bearer '+token)[0],404)
            self.assertEqual(req('POST','/login',json.dumps({'session_id':SID,'email':EMAIL,'password':'fixture-password'}),auth='Bearer '+token)[1]['status'],'verification_required')
            self.assertNotIn('fixture-password',json.dumps(req('POST','/verify','{"session_id":"'+SID+'","code":"bad"}',auth='Bearer '+token)))
        finally:server.shutdown();server.server_close();thread.join();dispatcher.close()

PROFILE=f'<dl><dt>Email</dt><dd>{EMAIL}</dd><dt>Organization ID</dt><dd>{ORG}</dd><dt>Organization role</dt><dd>Owner</dd></dl>'
LOGIN='''<label>Email<input type=email></label><button onclick="location.href='https://auth.openai.com/password'">Continue</button>'''
PASSWORD='''<label>Password<input type=password></label><button onclick="location.href='https://auth.openai.com/mfa'">Continue</button>'''
MFA='''<p>Enter the code from your authenticator app</p><input autocomplete=one-time-code><button onclick="location.href='https://platform.openai.com/settings/profile'">Verify</button>'''
KEYPAGE=PROFILE+'''<button id=open>Create new admin key</button><dialog><label>Name<input aria-label=Name></label><button id=create>Create admin key</button><div id=result></div></dialog><script>
openButton=document.querySelector('#open');openButton.onclick=()=>document.querySelector('dialog').showModal();document.querySelector('#create').onclick=()=>{window.createCount=(window.createCount||0)+1;document.querySelector('#result').innerHTML='<code>'''+KEY+'''</code>'};</script>'''

class FixtureUI(w.BrowserUI):
    """Only tests instantiate this class. Production main cannot select an adapter."""
    def __init__(self,mode='normal',**environment):
        self.mode=mode;self.requests=[]
        executable=os.environ.get('WORKER_TEST_CHROME')
        super().__init__(executable=executable,sandbox=True,**environment)
    def _route(self,route):
        self.requests.append(route.request.url)
        path=urlsplit_safe(route.request.url)
        if not w.exact_origin(route.request.url,{'platform.openai.com','auth.openai.com'}):self.blocked=True;route.abort();return
        html={'/login':LOGIN,'/password':PASSWORD,'/mfa':MFA,'/settings/profile':PROFILE,'/settings/organization/admin-keys':KEYPAGE}.get(path,'')
        if self.mode=='mismatch':html=html.replace(EMAIL,'other@example.invalid')
        if self.mode=='member':html=html.replace('>Owner<','>Member<')
        if self.mode=='challenge' and path=='/login':html='<h1>Verify you are human</h1>'
        if self.mode=='challenge-title' and path=='/login':html='<title>请稍候…</title><h1>Loading</h1>'
        if self.mode=='missing':html=html.replace('<dt>Organization ID</dt>','<dt>Unknown metadata</dt>')
        route.fulfill(status=403 if self.mode=='challenge-status' and path=='/login' else 200,content_type='text/html; charset=utf-8',body='<meta charset=utf-8>'+html)

def urlsplit_safe(url):return w.urlsplit(url).path

@unittest.skipUnless(os.environ.get('WORKER_BROWSER_TEST')=='1','set WORKER_BROWSER_TEST=1 for real Chromium fixture')
class BrowserTests(unittest.TestCase):
    def test_full_standard_login_manual_mfa_identity_key(self):
        engine=w.Engine(lambda **kw:FixtureUI(**kw))
        try:
            c,r=engine.execute('/login',{'session_id':SID,'email':EMAIL,'password':'fixture-password'})
            self.assertEqual(r['status'],'verification_required',r)
            c,r=engine.execute('/verify',{'session_id':SID,'code':'123456'})
            self.assertEqual(r['status'],'authenticated',r)
            self.assertEqual(r['organization_id'],ORG)
            c,r=engine.execute('/create-key',{'session_id':SID,'email':EMAIL,'organization_id':ORG,'name':'Fixture key','issuance_id':ISS})
            self.assertEqual(r['status'],'created',r);self.assertEqual(r['admin_key'],KEY)
            page=engine.session.ui.page;self.assertEqual(page.evaluate('window.createCount'),1)
            c,r=engine.execute('/create-key',{'session_id':SID,'email':EMAIL,'organization_id':ORG,'name':'Fixture key','issuance_id':ISS});self.assertEqual(r['status'],'created');self.assertEqual(page.evaluate('window.createCount'),1)
        finally:engine.close()
    def test_legitimate_totp_prompt(self):
        e=w.Engine(lambda **kw:FixtureUI(**kw))
        try:
            _,r=e.execute('/login',{'session_id':SID,'email':EMAIL,'password':'fixture-password','second_factor':'JBSWY3DPEHPK3PXP'})
            self.assertEqual(r['status'],'authenticated',r)
        finally:e.close()
    def test_challenge_mismatch_missing_owner(self):
        for mode,status in [('challenge','challenge_required'),('challenge-title','challenge_required'),('challenge-status','challenge_required'),('mismatch','identity_mismatch'),('missing','layout_changed'),('member','owner_required')]:
            with self.subTest(mode=mode):
                e=w.Engine(lambda **kw:FixtureUI(mode,**kw))
                try:
                    _,r=e.execute('/login',{'session_id':SID,'email':EMAIL,'password':'fixture-password','second_factor':'JBSWY3DPEHPK3PXP'})
                    if mode=='member':_,r=e.execute('/create-key',{'session_id':SID,'email':EMAIL,'organization_id':ORG,'name':'Key','issuance_id':ISS})
                    self.assertEqual(r['status'],status,r);self.assertIsNone(e.session);self.assertNotIn('admin_key',r)
                finally:e.close()

if __name__=='__main__':unittest.main()
