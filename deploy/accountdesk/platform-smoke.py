"""Offline actual-bundle Platform controls smoke. Every network request is synthetic."""
import json,mimetypes,sys
from pathlib import Path
from urllib.parse import urlsplit,parse_qs
from playwright.sync_api import sync_playwright
SITE='https://desk-platform.invalid';API='/api/v1/admin/account-desk';dist=Path(sys.argv[1]).resolve();out=Path(sys.argv[2]);out.mkdir(parents=True,exist_ok=True)
USER={'id':81,'username':'fixture','email':'owner@example.invalid','role':'admin','status':'active','concurrency':1}
record={'id':2,'account':'owner@example.invalid','note':'','admin_note':'','has_mailbox':False,'created_at':'2026-12-08T00:00:00Z','oauth_row_id':None,'stock_status':'in_stock','recharge_cards':None,'cost_cents':None,'revenue_cents':None,'quota_5h_percent':None,'quota_7d_percent':None,'quota_checked_at':None,'admin_key_count':0,'project_key_count':0}
state='idle';actions=[];errs=[];polls=[]
def view():
 return {'intake_id':2,'job_id':'fixture-session' if state!='idle' else '', 'status':state,'organization_id':'org-fixture123' if state in ('ready','creating_admin_key','completed') else '', 'organization_role':'owner' if state in ('ready','creating_admin_key','completed') else '', 'can_create_admin_key':state=='ready','has_admin_key':state=='completed','admin_key_count':1 if state=='completed' else 0}
def mock(route):
 global state
 req=route.request;u=urlsplit(req.url);p=u.path
 if u.scheme+'://'+u.netloc!=SITE:raise AssertionError('external request')
 if req.resource_type=='document':route.fulfill(path=dist/'desk.html',content_type='text/html');return
 prefix='/_account-desk/'+dist.name+'/'
 if p.startswith(prefix):
  f=(dist/p[len(prefix):]).resolve();assert f.is_relative_to(dist) and f.is_file();route.fulfill(path=f,content_type=mimetypes.guess_type(f.name)[0]);return
 data={}
 if p.startswith('/api/'):
  if p==API+'/intake':
   if req.method=='GET':
    q=parse_qs(u.query)
    if 'platform_record_id' in q:
     assert q['platform_record_id']==['2'];polls.append(state)
     if state=='logging_in':state='ready'
     elif state=='creating_admin_key':state='completed';record['admin_key_count']=1
     data=view()
    else:data={'items':[record],'total':1}
   elif req.method=='POST':
    body=req.post_data_json;actions.append(body['platform_action']);assert body['intake_id']==2
    if body['platform_action']=='login':assert state=='idle';state='logging_in'
    elif body['platform_action']=='create_admin_key':
     assert state=='ready' and body['organization_id']=='org-fixture123' and body['key_name']=='Fixture admin key';state='creating_admin_key'
    else:raise AssertionError('unexpected action')
    data=view()
   else:raise AssertionError('unexpected method')
  elif req.method!='GET':raise AssertionError('unexpected mutation '+p)
  elif p.endswith('/auth/me'):data=USER
  elif p==API:data={'items':[]}
  elif p.endswith('/compliance/status'):data={'required':False,'acknowledged':True}
  elif p.endswith('/settings/public'):data={'site_name':'Sub2API','risk_control_enabled':False}
  route.fulfill(json={'code':0,'data':data});return
 route.fulfill(status=204)
with sync_playwright() as pw:
 b=pw.chromium.launch(channel='chrome',headless=True)
 try:
  ctx=b.new_context(viewport={'width':1920,'height':1080},locale='zh-CN',service_workers='block');ctx.route('**/*',mock)
  ctx.add_init_script("(()=>{const u="+json.dumps(USER)+";localStorage.setItem('auth_user',JSON.stringify(u));localStorage.setItem('auth_token','fixture');localStorage.setItem('sub2api_locale','zh');for(const k of ['admin_guide','user_guide','onboarding_tour'])localStorage.setItem(`${k}_${u.id}_${u.role}_v4_interactive`,'true')})()")
  page=ctx.new_page();page.set_default_timeout(15000);page.on('pageerror',lambda e:errs.append(str(e)));page.goto(SITE+'/admin/account-desk')
  row=page.locator('tr[data-record-id="2"]');row.wait_for();assert not actions and not polls
  assert row.locator('[data-platform-row-create]').is_disabled();row.locator('[data-platform-row-login]').click()
  dialog=page.get_by_role('dialog');dialog.wait_for();dialog.locator('[data-platform-status]').filter(has_text='Platform 已登录').wait_for()
  assert actions==['login'];dialog.locator('[data-platform-org]').fill('org-fixture123');dialog.locator('[data-platform-name]').fill('Fixture admin key')
  dialog.locator('[data-platform-create]').click();assert actions==['login']
  dialog.locator('[data-platform-create]').click();dialog.locator('[data-platform-status]').filter(has_text='Admin Key 已创建并保存').wait_for()
  assert actions==['login','create_admin_key'] and not errs
  assert 'sk-admin-' not in dialog.inner_text();page.screenshot(path=str(out/'test-r11-synthetic-platform.png'))
  report={'synthetic_only':True,'actions':actions,'no_action_on_load':True,'explicit_single_create':True,'key_plaintext_in_ui':False,'js_errors':errs}
  (out/'test-r11-platform-offline.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n');print(json.dumps(report,ensure_ascii=False))
 finally:b.close()
