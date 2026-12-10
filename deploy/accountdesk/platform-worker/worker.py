"""Bounded single-account Platform browser worker. Standard UI only; no protocol replay."""
from __future__ import annotations
import base64
import concurrent.futures
import hashlib
import hmac
import json
import os
import queue
import re
import secrets
import struct
import threading
import time
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

PLATFORM = 'https://platform.openai.com'
AUTH = 'https://auth.openai.com'
SESSION = re.compile(r'^[A-Za-z0-9_-]{16,128}$')
ORG = re.compile(r'^org-[A-Za-z0-9_-]{3,120}$')
KEY = re.compile(r'^sk-admin-[A-Za-z0-9_-]{16,500}$')
EMAIL = re.compile(r'^[^\s@<>]{1,128}@[^\s@<>]{1,128}\.[^\s@<>]{1,64}$')
TTL = 600

def result(status, code, **fields):
    return {'status':status, 'code':code, **fields}

class Stop(Exception):
    def __init__(self, status, code): self.status,self.code=status,code

def exact_origin(raw, origins):
    try:
        u=urlsplit(raw)
        return u.scheme=='https' and not u.username and not u.password and u.port in (None,443) and u.hostname in origins
    except ValueError: return False

def totp(secret, timestamp=None):
    if not isinstance(secret,str) or len(secret)>2048: raise ValueError('factor')
    if secret.startswith('otpauth://'):
        u=urlsplit(secret);q=parse_qs(u.query,strict_parsing=True)
        if u.netloc!='totp' or set(q)-{'secret','issuer','algorithm','digits','period'} or any(len(v)!=1 for v in q.values()):raise ValueError('factor')
        if q.get('algorithm',['SHA1'])!=['SHA1'] or q.get('digits',['6'])!=['6'] or q.get('period',['30'])!=['30']:raise ValueError('factor')
        secret=q.get('secret',[''])[0]
    if not re.fullmatch(r'[A-Z2-7]{16,128}',secret):raise ValueError('factor')
    raw=base64.b32decode(secret+'='*((-len(secret))%8),casefold=False)
    counter=int(time.time() if timestamp is None else timestamp)//30
    digest=hmac.new(raw,struct.pack('>Q',counter),hashlib.sha1).digest();offset=digest[-1]&15
    return f'{(struct.unpack(">I",digest[offset:offset+4])[0]&0x7fffffff)%1000000:06d}'

def proxy_config():
    """Operator-fixed egress proxy. Never selected by a request; unset means direct.

    Chromium cannot authenticate to SOCKS5, so a credentialed socks5 upstream is
    fronted by a loopback-only relay owned by this process.
    """
    raw=os.environ.get('PLATFORM_WORKER_PROXY','').strip()
    path=os.environ.get('PLATFORM_WORKER_PROXY_FILE','').strip()
    if raw and path:raise ValueError('exactly one proxy source allowed')
    if path:
        from pathlib import Path as _Path
        st=os.stat(path)
        if st.st_mode & 0o022:raise ValueError('proxy file must not be group/world writable')
        raw=_Path(path).read_text().strip()
    if not raw:return None,None
    u=urlsplit(raw)
    if u.scheme not in ('socks5','socks5h','http','https') or not u.hostname or not u.port or u.path not in ('','/') or u.query or u.fragment:raise ValueError('proxy configuration')
    if u.scheme in ('socks5','socks5h'):
        if u.username or u.password:
            # -I omits the script directory from sys.path; add only this module's dir.
            import sys
            here=os.path.dirname(os.path.abspath(__file__))
            if here not in sys.path:sys.path.insert(0,here)
            from relay import Relay
            relay=Relay(raw).start()
            return {'server':f'socks5://127.0.0.1:{relay.port}'},relay
        return {'server':f'socks5://{u.hostname}:{u.port}'},None
    p={'server':f'{u.scheme}://{u.hostname}:{u.port}'}
    if u.username:p['username']=u.username
    if u.password:p['password']=u.password
    return p,None

class BrowserUI:
    """Production adapter: selectors are fail-closed, with no configurable URLs.

    One account keeps one browser identity: the same egress proxy, the same
    persisted storage state and the same pinned fingerprint are reused on every
    later action, so the provider keeps seeing a single device.
    """
    def __init__(self, *, executable=None, sandbox=True, proxy=None, profile=None, fingerprint=None):
        from playwright.sync_api import sync_playwright
        relay=None
        if proxy is None:
            proxy,relay=proxy_config()
        self.relay=relay
        self.pw=sync_playwright().start()
        try:
            launch={'headless':True,'chromium_sandbox':sandbox,'executable_path':executable}
            if proxy:launch['proxy']=proxy
            self.browser=self.pw.chromium.launch(**launch)
            context_options={'accept_downloads':False,'service_workers':'block'}
            if profile:context_options['storage_state']=profile
            if fingerprint:
                context_options['user_agent']=fingerprint['user_agent']
                context_options['locale']=fingerprint['locale']
                context_options['timezone_id']=fingerprint['timezone']
                context_options['viewport']=fingerprint['viewport']
                context_options['screen']=fingerprint['viewport']
            self.context=self.browser.new_context(**context_options)
        except Exception:
            if hasattr(self,'browser'):self.browser.close()
            self.pw.stop()
            if getattr(self,'relay',None):self.relay.close()
            raise
        self.blocked=False
        self.context.route('**/*',self._route)
        self.last_status=0
        self.page=self.context.new_page();self.page.set_default_timeout(3000)
        self.page.on('response',self._response)
        self.page.on('dialog',lambda d:d.dismiss())
    def _response(self,response):
        if response.request.is_navigation_request() and response.request.frame==self.page.main_frame:self.last_status=response.status
    def _route(self,route):
        r=route.request
        navigation=r.is_navigation_request()
        hosts={'platform.openai.com','auth.openai.com'}
        if not navigation:hosts|={'api.openai.com','cdn.oaistatic.com'}
        allowed=exact_origin(r.url,hosts)
        if urlsplit(r.url).hostname=='cdn.oaistatic.com' and r.method!='GET':allowed=False
        if allowed:route.continue_()
        else:
            # Ignore blocked telemetry/assets. Only a top-level navigation or a
            # data/form submission to an unexpected origin invalidates the flow.
            if (navigation and r.frame==self.page.main_frame) or r.method not in ('GET','HEAD','OPTIONS') or r.resource_type in ('xhr','fetch'):self.blocked=True
            route.abort()
    def guard(self):
        if getattr(self,'cancelled',lambda:False)():raise Stop('failed','CANCELLED')
        if self.blocked or not exact_origin(self.page.url,{'platform.openai.com','auth.openai.com'}):raise Stop('challenge_required','UNEXPECTED_HOST')
    def goto(self,url):
        if not exact_origin(url,{'platform.openai.com','auth.openai.com'}):raise Stop('failed','HOST_REJECTED')
        self.page.goto(url,wait_until='domcontentloaded',timeout=25000);self.guard();self.challenge()
    def one(self,locator):
        matches=[locator.nth(i) for i in range(min(locator.count(),12)) if locator.nth(i).is_visible()]
        if len(matches)!=1:raise Stop('layout_changed','AMBIGUOUS_OR_MISSING_CONTROL')
        return matches[0]
    def has(self,locator):return locator.count()>0 and locator.first.is_visible()
    def challenge(self):
        self.guard()
        if self.last_status==403:raise Stop('challenge_required','ACCESS_CHALLENGE')
        if re.search(r'Just a moment|请稍候|稍等|Checking your browser',self.page.title(),re.I):raise Stop('challenge_required','HUMAN_CHALLENGE')
        if self.has(self.page.get_by_text(re.compile(r'^(Verify you are human|Checking your browser|Complete the security check|Just a moment[.…]*|请稍候[.…]*|验证您是真人|安全验证)$',re.I))):
            raise Stop('challenge_required','HUMAN_CHALLENGE')
        if self.page.locator('iframe[src*="challenges.cloudflare.com"], iframe[src*="recaptcha"], iframe[src*="hcaptcha"]').count():
            raise Stop('challenge_required','HUMAN_CHALLENGE')
    def submit(self):
        self.guard();self.one(self.page.get_by_role('button',name=re.compile(r'^(Continue|Log in|Sign in|Verify|继续|登录|验证)$',re.I))).click(timeout=4000)
    def login(self,email,password,second_factor,deadline):
        self.goto(PLATFORM+'/login')
        used_email=used_password=used_factor=False
        while time.monotonic()<deadline:
            self.challenge()
            if urlsplit(self.page.url).hostname=='platform.openai.com' and '/login' not in urlsplit(self.page.url).path:
                return self.identity(email)
            field=self.page.locator('input[type="email"], input[name="email"], input[autocomplete="username"]')
            if not used_email and self.has(field):
                self.one(field).fill(email);self.submit();used_email=True
            elif not used_password and self.has(self.page.locator('input[type="password"]')):
                self.one(self.page.locator('input[type="password"]')).fill(password);password='';self.submit();used_password=True
            elif self.has(self.page.locator('input[autocomplete="one-time-code"]')):
                # Only a clear authenticator prompt may use the supplied legitimate seed.
                prompt=self.page.get_by_text(re.compile(r'authenticator|authentication app|验证器',re.I))
                if second_factor and not used_factor and self.has(prompt):
                    try:code=totp(second_factor)
                    except ValueError:return result('verification_required','MANUAL_CODE_REQUIRED',verification_kind='totp')
                    self.one(self.page.locator('input[autocomplete="one-time-code"]')).fill(code);second_factor='';self.submit();used_factor=True
                else:
                    kind='totp' if self.has(prompt) else 'email' if self.has(self.page.get_by_text(re.compile(r'code (sent|we sent) to (your )?email|check your email',re.I))) else 'one_time_code'
                    return result('verification_required','MANUAL_CODE_REQUIRED',verification_kind=kind)
            elif self.has(self.page.get_by_text(re.compile(r'incorrect password|invalid code|wrong code',re.I))):
                return result('failed','LOGIN_REJECTED')
            self.page.wait_for_timeout(250)
        raise Stop('layout_changed','LOGIN_LAYOUT_UNRECOGNIZED')
    def verify(self,email,code,deadline):
        self.challenge();self.one(self.page.locator('input[autocomplete="one-time-code"]')).fill(code);self.submit()
        while time.monotonic()<deadline:
            self.challenge()
            if urlsplit(self.page.url).hostname=='platform.openai.com' and '/login' not in urlsplit(self.page.url).path:return self.identity(email)
            if self.has(self.page.get_by_text(re.compile(r'invalid code|wrong code|incorrect code',re.I))):return result('verification_required','CODE_REJECTED',verification_kind='one_time_code')
            self.page.wait_for_timeout(250)
        raise Stop('layout_changed','VERIFICATION_LAYOUT_UNRECOGNIZED')
    def _field(self,label):
        # Production evidence must be visible, readonly labeled UI metadata.
        # Fixture-only selectors and arbitrary page text never establish identity.
        item=self.page.get_by_role('textbox',name=re.compile('^'+re.escape(label)+'$',re.I))
        if self.has(item):
            element=self.one(item)
            if element.get_attribute('readonly') is None and not element.is_disabled():raise Stop('layout_changed','IDENTITY_NOT_READONLY')
            return element.input_value().strip()
        # Definition lists are also common for organization metadata.
        terms=self.page.locator('dt').filter(has_text=re.compile('^'+re.escape(label)+'$',re.I))
        if self.has(terms):
            term=self.one(terms);value=term.locator('xpath=following-sibling::dd[1]')
            if self.has(value):return self.one(value).inner_text().strip()
        raise Stop('layout_changed','IDENTITY_METADATA_UNAVAILABLE')
    def identity(self,email,organization=None):
        self.guard()
        if urlsplit(self.page.url).hostname!='platform.openai.com':raise Stop('identity_mismatch','PLATFORM_SESSION_REQUIRED')
        observed=self._field('Email')
        org=self._field('Organization ID')
        if observed.casefold()!=email.casefold() or not ORG.fullmatch(org) or (organization is not None and org!=organization):raise Stop('identity_mismatch','ACCOUNT_OR_ORGANIZATION_MISMATCH')
        role=self._field('Organization role')
        return result('authenticated','IDENTITY_VERIFIED',email=observed,organization_id=org,organization_role='owner' if role.casefold()=='owner' else 'member')
    def create(self,email,organization,name,dispatch,deadline):
        self.goto(PLATFORM+'/settings/organization/admin-keys')
        info=self.identity(email,organization)
        if info['organization_role']!='owner':raise Stop('owner_required','ORGANIZATION_OWNER_REQUIRED')
        opening=self.one(self.page.get_by_role('button',name=re.compile(r'^Create new admin key$',re.I)))
        # Conservative: any UI operation on Create may mutate on a changed upstream layout.
        dispatch();opening.click(timeout=4000)
        dialog=self.one(self.page.get_by_role('dialog'))
        self.guard();self.one(dialog.get_by_role('textbox',name=re.compile(r'^Name$',re.I))).fill(name)
        self.identity(email,organization)
        self.one(dialog.get_by_role('button',name=re.compile(r'^Create admin key$',re.I))).click(timeout=4000)
        while time.monotonic()<deadline:
            self.guard()
            values=[]
            candidates=dialog.locator('input[readonly], textarea[readonly], code, pre')
            for i in range(min(candidates.count(),12)):
                element=candidates.nth(i)
                if not element.is_visible():continue
                tag=element.evaluate('(e)=>e.tagName')
                key=(element.input_value() if tag in ('INPUT','TEXTAREA') else element.inner_text()).strip()
                if KEY.fullmatch(key):values.append(key)
            values=list(set(values))
            if len(values)==1:
                return result('created','ADMIN_KEY_CREATED',email=email,organization_id=organization,organization_role='owner',admin_key=values[0],key_id='')
            if len(values)>1:raise Stop('outcome_unknown','KEY_VALUE_AMBIGUOUS')
            self.page.wait_for_timeout(250)
        raise Stop('outcome_unknown','KEY_RESULT_UNAVAILABLE')
    def close(self):
        try:self.context.close()
        finally:
            try:self.browser.close()
            finally:
                self.pw.stop()
                if getattr(self,'relay',None):self.relay.close()

@dataclass
class Session:
    sid:str
    email:str
    expires:float
    ui:object
    environment:dict=field(default_factory=dict)
    profile:dict|None=None
    state:dict=field(default_factory=lambda:result('failed','NOT_AUTHENTICATED'))
    issuance:str|None=None
    dispatched:bool=False
    receipt:dict|None=None
    acked:bool=False

FINGERPRINT_KEYS={'user_agent','locale','timezone','viewport'}

def session_environment(body):
    """Environment pinned by the account desk: proxy, stored state, fingerprint.

    The worker never chooses these; the desk derives them once per account and
    replays exactly the same values on every later login.
    """
    raw_proxy=body.get('proxy')
    proxy=None;relay=None
    if raw_proxy not in (None,''):
        if not isinstance(raw_proxy,str) or len(raw_proxy)>512:raise ValueError('proxy')
        u=urlsplit(raw_proxy)
        if u.scheme not in ('socks5','socks5h') or not u.hostname or not u.port or u.path not in ('','/') or u.query or u.fragment:raise ValueError('proxy')
        if not u.username or not u.password:raise ValueError('proxy credentials')
        import sys
        here=os.path.dirname(os.path.abspath(__file__))
        if here not in sys.path:sys.path.insert(0,here)
        from relay import Relay
        relay=Relay(raw_proxy).start()
        proxy={'server':f'socks5://127.0.0.1:{relay.port}'}
    profile=body.get('profile')
    if profile is not None:
        if not isinstance(profile,dict) or set(profile)-{'cookies','origins'}:raise ValueError('profile')
        if len(json.dumps(profile))>262144:raise ValueError('profile size')
    fingerprint=body.get('fingerprint')
    if fingerprint is not None:
        if not isinstance(fingerprint,dict) or set(fingerprint)!=FINGERPRINT_KEYS:raise ValueError('fingerprint')
        view=fingerprint.get('viewport')
        if (not isinstance(fingerprint.get('user_agent'),str) or not 16<=len(fingerprint['user_agent'])<=512
            or not isinstance(fingerprint.get('locale'),str) or not re.fullmatch(r'[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}',fingerprint['locale'])
            or not isinstance(fingerprint.get('timezone'),str) or not re.fullmatch(r'[A-Za-z_]+/[A-Za-z_+-]+',fingerprint['timezone'])
            or not isinstance(view,dict) or set(view)!={'width','height'}
            or not all(isinstance(view[k],int) and 320<=view[k]<=4096 for k in view)):
            raise ValueError('fingerprint')
    return {'proxy':proxy,'relay':relay,'profile':profile,'fingerprint':fingerprint}

class Engine:
    """Called exclusively on one executor thread; no Playwright objects cross threads."""
    def __init__(self,factory=BrowserUI,clock=time.monotonic):self.factory,self.clock,self.session=factory,clock,None;self.retired={};self.cancel_event=threading.Event()
    def retire(self,code):
        s=self.session
        if s:self.retired[hashlib.sha256(s.sid.encode()).digest()]=(s.expires,code,s.dispatched)
        self.close()
    def expire(self):
        self.retired={k:v for k,v in self.retired.items() if v[0]>self.clock()}
        if self.session and self.clock()>=self.session.expires:self.close()
    def close(self):
        s,self.session=self.session,None
        if s and s.ui:
            try:s.ui.close()
            except Exception:pass
        if s and s.environment.get('relay'):
            try:s.environment['relay'].close()
            except Exception:pass
        if s and s.receipt:s.receipt.clear()
    def execute(self,path,body):
        self.expire();sid=body.get('session_id')
        if not isinstance(sid,str) or not SESSION.fullmatch(sid):return 400,result('failed','INVALID_SESSION')
        retired=self.retired.get(hashlib.sha256(sid.encode()).digest())
        if retired:return 409,result('outcome_unknown' if retired[2] else 'failed',retired[1])
        if path=='/login':
            if len(self.retired)>=256:return 503,result('failed','SESSION_CAPACITY')
            if set(body)-{'session_id','email','password','second_factor','proxy','profile','fingerprint'}:return 400,result('failed','INVALID_INPUT')
            email,password=body.get('email'),body.get('password')
            if not isinstance(email,str) or not EMAIL.fullmatch(email) or not isinstance(password,str) or not 1<=len(password)<=4096 or not isinstance(body.get('second_factor',''),str):return 400,result('failed','INVALID_INPUT')
            if len(body.get('second_factor',''))>2048:return 400,result('failed','INVALID_INPUT')
            if self.session:
                if self.session.sid!=sid:return 409,result('failed','WORKER_OCCUPIED')
                if self.session.email!=email:return 409,result('identity_mismatch','SESSION_IDENTITY_MISMATCH')
                replay=self.session.state.copy()
                if self.session.profile is not None:replay['profile']=self.session.profile
                return 200,replay
            try:env=session_environment(body)
            except Exception:return 400,result('failed','INVALID_ENVIRONMENT')
            try:ui=self.factory(proxy=env['proxy'],profile=env['profile'],fingerprint=env['fingerprint'])
            except Exception:
                if env['relay']:env['relay'].close()
                return 503,result('failed','BROWSER_UNAVAILABLE')
            ui.cancelled=self.cancel_event.is_set
            self.session=Session(sid,email,self.clock()+TTL,ui,{'relay':env['relay'],'fingerprint':env['fingerprint']})
            return self._run(lambda s,d:s.ui.login(email,password,body.get('second_factor',''),d))
        s=self.session
        if not s or s.sid!=sid:return 404,result('failed','SESSION_EXPIRED_OR_UNKNOWN')
        if path in ('/receipt','/ack'):
            if set(body)!={'session_id','issuance_id'} or body.get('issuance_id')!=s.issuance:return 409,result('failed','ISSUANCE_MISMATCH')
            if path=='/ack':
                if not s.receipt:return 409,result('failed','RECEIPT_UNAVAILABLE')
                s.receipt.clear();s.receipt=None;s.acked=True;self.retire('RECEIPT_ACKNOWLEDGED');return 200,result('authenticated','RECEIPT_ACKNOWLEDGED')
            if s.receipt:return 200,s.receipt.copy()
            return 200,result('outcome_unknown','RECEIPT_ACKNOWLEDGED' if s.acked else 'OUTCOME_UNCONFIRMED')
        if path=='/cancel':
            if set(body)!={'session_id'}:return 400,result('failed','INVALID_INPUT')
            if not s.dispatched:
                self.retire('CANCELLED');return 200,result('failed','CANCELLED')
            if s.ui:s.ui.close();s.ui=None
            s.state=result('outcome_unknown','CANCELLED_AFTER_DISPATCH')
            return 200,s.state.copy()
        if s.ui is None:return 409,result('failed','SESSION_CLOSED')
        if path=='/verify':
            if set(body)!={'session_id','code'} or not isinstance(body.get('code'),str) or not re.fullmatch(r'[0-9]{6,8}',body['code']):return 400,result('failed','INVALID_CODE')
            if s.state['status']!='verification_required':return 409,result('failed','VERIFICATION_NOT_PENDING')
            return self._run(lambda s,d:s.ui.verify(s.email,body['code'],d))
        if path=='/create-key':
            if set(body)!={'session_id','email','organization_id','name','issuance_id'}:return 400,result('failed','INVALID_INPUT')
            org,name,issuance=body['organization_id'],body['name'],body['issuance_id']
            if not isinstance(org,str) or not ORG.fullmatch(org) or not isinstance(name,str) or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}',name) or not isinstance(issuance,str) or not SESSION.fullmatch(issuance):return 400,result('failed','INVALID_INPUT')
            if body['email']!=s.email:return 409,result('identity_mismatch','SESSION_IDENTITY_MISMATCH')
            if s.dispatched:
                if issuance==s.issuance and s.receipt:return 200,s.receipt.copy()
                return 409,result('outcome_unknown','CREATE_ALREADY_DISPATCHED')
            if s.state['status']!='authenticated':return 409,result('failed','LOGIN_REQUIRED')
            if s.state.get('organization_id')!=org:return 409,result('identity_mismatch','ORGANIZATION_MISMATCH')
            def dispatch():
                if self.cancel_event.is_set():raise Stop('failed','CANCELLED')
                s.dispatched=True;s.issuance=issuance
            code,res=self._run(lambda s,d:s.ui.create(s.email,org,name,dispatch,d))
            if res['status']=='created':s.receipt=res.copy()
            return code,res
        return 404,result('failed','UNKNOWN_ENDPOINT')
    def _run(self,call):
        s=self.session
        try:
            if self.cancel_event.is_set():raise Stop('failed','CANCELLED')
            res=call(s,min(self.clock()+80,s.expires))
        except Stop as e:res=result('outcome_unknown' if s.dispatched else e.status,'CREATE_UNCONFIRMED' if s.dispatched else e.code)
        except Exception:res=result('outcome_unknown' if s.dispatched else 'failed','CREATE_UNCONFIRMED' if s.dispatched else 'BROWSER_OPERATION_FAILED')
        if self.cancel_event.is_set() and res['status']!='created':res=result('outcome_unknown' if s.dispatched else 'failed','CANCELLED_AFTER_DISPATCH' if s.dispatched else 'CANCELLED')
        if res['status']!='created':res.pop('admin_key',None)
        # Only the receipt retains a one-time created secret, not ordinary session status.
        if res.get('status')=='authenticated':
            try:s.profile=s.ui.context.storage_state()
            except Exception:s.profile=None
            if s.profile is not None:res['profile']=s.profile
        s.state={k:v for k,v in res.items() if k not in ('admin_key','profile')}
        if not s.dispatched and res['status'] not in ('authenticated','verification_required'):
            self.retire(res['code'])
        elif self.cancel_event.is_set() and s.ui:
            s.ui.close();s.ui=None
        return 200,res

class Dispatcher:
    def __init__(self,engine):
        self.engine=engine;self.q=queue.Queue(maxsize=1);self.busy=threading.Lock();self.stopping=False;self.active_sid=None;self.active_lock=threading.Lock()
        self.thread=threading.Thread(target=self._loop,daemon=True);self.thread.start()
    def _loop(self):
        while not self.stopping:
            try:item=self.q.get(timeout=1)
            except queue.Empty:self.engine.expire();continue
            future,path,body=item
            try:response=self.engine.execute(path,body)
            except Exception:response=(500,result('failed','WORKER_FAILED'))
            finally:
                body.clear()
                with self.active_lock:self.active_sid=None
                self.busy.release()
            future.set_result(response)
        self.engine.close()
    def call(self,path,body):
        if path=='/cancel':
            if set(body)!={'session_id'} or not isinstance(body.get('session_id'),str) or not SESSION.fullmatch(body['session_id']):return 400,result('failed','INVALID_SESSION')
            with self.active_lock:
                if self.active_sid is not None:
                    if self.active_sid!=body['session_id']:return 404,result('failed','SESSION_EXPIRED_OR_UNKNOWN')
                    self.engine.cancel_event.set()
                    return 202,result('outcome_unknown','CANCEL_REQUESTED')
        if not self.busy.acquire(blocking=False):return 409,result('failed','WORKER_BUSY')
        with self.active_lock:
            self.active_sid=body.get('session_id');self.engine.cancel_event.clear()
        future=concurrent.futures.Future();self.q.put_nowait((future,path,body))
        try:return future.result(timeout=90)
        except concurrent.futures.TimeoutError:return 504,result('outcome_unknown' if path=='/create-key' else 'failed','OPERATION_TIMEOUT')
    def close(self):self.stopping=True;self.thread.join(timeout=92)

def token_from_env():
    value,path=os.environ.get('PLATFORM_WORKER_TOKEN'),os.environ.get('PLATFORM_WORKER_TOKEN_FILE')
    if bool(value)==bool(path):raise ValueError('one token source required')
    token=Path(path).read_text().strip() if path else value
    if not re.fullmatch(r'[A-Za-z0-9_-]{32,256}',token):raise ValueError('invalid token')
    return token

def server_handler(dispatch,token):
    class Handler(BaseHTTPRequestHandler):
        protocol_version='HTTP/1.1'
        def setup(self):super().setup();self.connection.settimeout(95)
        def log_message(self,*_):pass
        def log_error(self,*_):pass
        def send_error(self,*_):self.reply(400,result('failed','INVALID_REQUEST'))
        def reply(self,code,value):
            data=json.dumps(value,separators=(',',':')).encode()
            self.send_response(code);self.send_header('Content-Type','application/json');self.send_header('Cache-Control','no-store');self.send_header('Content-Length',str(len(data)));self.send_header('Connection','close');self.end_headers();self.close_connection=True
            try:self.wfile.write(data)
            except (BrokenPipeError,ConnectionResetError):pass
        def authorized(self):
            values=self.headers.get_all('Authorization') or []
            return len(values)==1 and hmac.compare_digest(values[0].encode('utf-8'),('Bearer '+token).encode('ascii'))
        def do_GET(self):
            if not self.authorized():return self.reply(401,result('failed','UNAUTHORIZED'))
            if self.path!='/healthz':return self.reply(404,result('failed','UNKNOWN_ENDPOINT'))
            if not dispatch.thread.is_alive() or dispatch.stopping:return self.reply(503,result('failed','WORKER_UNAVAILABLE'))
            self.reply(200,result('authenticated','READY'))
        def do_POST(self):
            if not self.authorized():return self.reply(401,result('failed','UNAUTHORIZED'))
            if self.path not in ('/login','/verify','/create-key','/cancel','/receipt','/ack'):return self.reply(404,result('failed','UNKNOWN_ENDPOINT'))
            if self.headers.get('Transfer-Encoding') or len(self.headers.get_all('Content-Length') or [])!=1 or self.headers.get_content_type()!='application/json':return self.reply(400,result('failed','INVALID_REQUEST'))
            try:
                length=int(self.headers['Content-Length']);assert 0<length<=16384
                def unique(pairs):
                    d={}
                    for k,v in pairs:
                        if k in d:raise ValueError('duplicate')
                        d[k]=v
                    return d
                body=json.loads(self.rfile.read(length),object_pairs_hook=unique);assert isinstance(body,dict)
            except Exception:return self.reply(400,result('failed','INVALID_REQUEST'))
            code,value=dispatch.call(self.path,body);self.reply(code,value)
    return Handler

class BoundedHTTPServer(ThreadingHTTPServer):
    daemon_threads=True
    request_queue_size=8
    def __init__(self,*args,**kwargs):
        self.http_slots=threading.BoundedSemaphore(8);super().__init__(*args,**kwargs)
    def process_request(self,request,client_address):
        if not self.http_slots.acquire(blocking=False):self.shutdown_request(request);return
        try:super().process_request(request,client_address)
        except BaseException:self.http_slots.release();raise
    def process_request_thread(self,request,client_address):
        try:super().process_request_thread(request,client_address)
        finally:self.http_slots.release()
    def handle_error(self,*_):pass

def main():
    import sys
    if sys.argv[1:]==['--self-test-browser']:
        ui=BrowserUI()
        try:ui.page.set_content('<h1>Browser ready</h1>');assert ui.page.get_by_role('heading').inner_text()=='Browser ready'
        finally:ui.close()
        print('Browser sandbox launch passed');return
    if sys.argv[1:]:raise ValueError('unsupported argument')
    token=token_from_env();dispatch=Dispatcher(Engine());server=BoundedHTTPServer(('0.0.0.0',8092),server_handler(dispatch,token))
    try:server.serve_forever(poll_interval=.5)
    finally:server.server_close();dispatch.close()
if __name__=='__main__':
    try:main()
    except KeyboardInterrupt:pass
    except Exception:raise SystemExit('Platform worker startup failed')
