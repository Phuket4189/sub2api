"""Offline browser acceptance of desk row layout using synthetic quota responses."""
import json,mimetypes,sys
from pathlib import Path
from datetime import datetime,timezone
from urllib.parse import urlsplit
from playwright.sync_api import sync_playwright
SITE='https://desk-smoke.invalid'; PATH='/admin/account-desk'; API='/api/v1/admin/account-desk'
dist=Path(sys.argv[1]).resolve();out=Path(sys.argv[2]).resolve();out.mkdir(exist_ok=True,parents=True)
user={'id':81,'username':'fixture','email':'fixture@example.invalid','role':'admin','status':'active','concurrency':1}
base={'note':'','admin_note':'','has_mailbox':False,'created_at':'2026-12-07T00:00:00Z','stock_status':'in_stock','recharge_cards':88,'cost_cents':None,'revenue_cents':None,'quota_5h_percent':None,'quota_7d_percent':None,'quota_checked_at':None,'admin_key_count':0,'project_key_count':0}
records=[dict(base,id=1,account='pending@example.invalid',oauth_row_id=None),dict(base,id=2,account='authorized@example.invalid',oauth_row_id=42,admin_key_count=2,project_key_count=4)]
queries=[];writes=[];errors=[]
def mock(route):
 req=route.request;u=urlsplit(req.url);p=u.path
 if u.scheme+'://'+u.netloc!=SITE:raise AssertionError('external request')
 if req.resource_type=='document':route.fulfill(path=dist/'desk.html',content_type='text/html');return
 prefix='/_account-desk/'+dist.name+'/'
 if p.startswith(prefix):
  f=(dist/p[len(prefix):]).resolve();assert f.is_relative_to(dist) and f.is_file();route.fulfill(path=f,content_type=mimetypes.guess_type(f.name)[0]);return
 if p.startswith('/api/'):
  if req.method!='GET':writes.append((req.method,p));route.fulfill(status=405);return
  data={}
  if p.endswith('/auth/me'):data=user
  elif p==API+'/intake':data={'items':records,'total':2}
  elif p==API:data={'items':[{'id':42,'name':'authorized@example.invalid','status':'staged','published_account_id':None}]}
  elif p==API+'/platform':raise AssertionError('unexpected platform request')
  elif p==API+'/42/quota':
   queries.append(p);data={'plan_type':'plus','primary_used_percent':0,'primary_reset_seconds':5400,'weekly_used_percent':58,'weekly_reset_seconds':393000,'available_reset_count':3,'fetched_at':datetime.now(timezone.utc).isoformat()}
  elif p.endswith('/compliance/status'):data={'required':False,'acknowledged':True}
  elif p.endswith('/settings/public'):data={'site_name':'Sub2API','risk_control_enabled':False}
  route.fulfill(json={'code':0,'data':data});return
 route.fulfill(status=204)
with sync_playwright() as pw:
 b=pw.chromium.launch(channel='chrome',headless=True)
 try:
  ctx=b.new_context(viewport={'width':1920,'height':1080},locale='zh-CN',service_workers='block')
  ctx.route('**/*',mock)
  ctx.add_init_script("(()=>{const u="+json.dumps(user)+";localStorage.setItem('auth_user',JSON.stringify(u));localStorage.setItem('auth_token','fixture');localStorage.setItem('sub2api_locale','zh');for(const k of ['admin_guide','user_guide','onboarding_tour'])localStorage.setItem(`${k}_${u.id}_${u.role}_v4_interactive`,'true')})()")
  pg=ctx.new_page();pg.set_default_timeout(12000);pg.on('pageerror',lambda e:errors.append(str(e)))
  pg.goto(SITE+PATH)
  ledger=pg.locator('section[aria-labelledby="desk-records-title"]');pending=ledger.locator('tr').filter(has_text='pending@example.invalid');linked=ledger.locator('tr').filter(has_text='authorized@example.invalid')
  pending.wait_for();linked.wait_for();headers=ledger.locator('thead th').all_text_contents()
  assert '用量窗口' in headers and 'Key' in headers and '套餐类型' in headers and '重置卡' in headers
  assert '充值卡数' not in headers and '5h额度' not in headers and '7d额度' not in headers
  assert pending.get_by_text('待授权',exact=True).count()==1
  assert '88' not in pending.inner_text() and '88' not in linked.inner_text()
  assert not queries
  refresh=linked.locator('[data-quota-refresh]')
  refresh.click();linked.get_by_text('58%',exact=True).wait_for()
  assert queries==[API+'/42/quota'] and not writes and not errors
  assert 'Plus' in linked.inner_text() and '0%' in linked.inner_text()
  assert not pg.locator('input[placeholder="sk-admin-..."]').count()
  spans=pending.locator('td').nth(1).locator('span')
  a,p=spans.nth(0).bounding_box(),spans.nth(1).bounding_box();assert p['y']>=a['y']+a['height']-1
  trigger=linked.get_by_role('button',name='更多操作面板',exact=True);trigger.click()
  dialog=pg.get_by_role('dialog');dialog.wait_for();assert dialog.get_attribute('aria-modal')=='true'
  assert 'authorized@example.invalid' in dialog.inner_text() and 'Plus' in dialog.inner_text()
  rect=dialog.bounding_box();assert rect['x']>1000 and rect['height']>=1000
  assert pg.evaluate('document.body.style.overflow')=='hidden'
  pg.screenshot(path=str(out/'test-r9-synthetic-drawer.png'))
  pg.keyboard.press('Escape');dialog.wait_for(state='hidden');assert trigger.evaluate('(e)=>document.activeElement===e')
  trigger.click();dialog.wait_for();pg.mouse.click(300,700);dialog.wait_for(state='hidden')
  assert pg.evaluate('document.body.style.overflow')!='hidden'
  pg.set_viewport_size({'width':390,'height':844});pending.get_by_role('button',name='更多操作面板',exact=True).click();dialog.wait_for()
  box=dialog.bounding_box();assert box['width']<=390 and box['x']>=0
  pg.screenshot(path=str(out/'test-r9-mobile-drawer.png'))
  pg.keyboard.press('Escape');dialog.wait_for(state='hidden');assert not errors and not writes
  result={'synthetic_only':True,'columns':headers,'quota_gets':queries,'writes':writes,'js_errors':len(errors),'legacy_manual_cards_ignored':True}
  (out/'test-r9-offline-smoke.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n');print(json.dumps(result,ensure_ascii=False))
 finally:b.close()
