"""Offline table interactions acceptance with globally sorted synthetic pages."""
import json,mimetypes,sys
from pathlib import Path
from urllib.parse import urlsplit,parse_qs
from playwright.sync_api import sync_playwright
SITE='https://desk-table.invalid';PATH='/admin/account-desk';API='/api/v1/admin/account-desk'
dist=Path(sys.argv[1]).resolve();out=Path(sys.argv[2]).resolve();out.mkdir(parents=True,exist_ok=True)
user={'id':81,'username':'fixture','email':'fixture@example.invalid','role':'admin','status':'active','concurrency':1}
base={'note':'','admin_note':'','has_mailbox':False,'stock_status':'in_stock','recharge_cards':None,'cost_cents':None,'revenue_cents':None,'quota_5h_percent':None,'quota_7d_percent':None,'quota_checked_at':None,'admin_key_count':0,'project_key_count':0,'oauth_row_id':None}
records=[dict(base,id=i,account=f'example-{31-i:02}@example.invalid',created_at=f'2026-12-{(i%25)+1:02}T08:30:45Z',stock_status='reserved' if i%2 else 'in_stock') for i in range(1,31)]
queries=[];writes=[];errors=[]
def mock(route):
 r=route.request;u=urlsplit(r.url);p=u.path
 if u.scheme+'://'+u.netloc!=SITE:raise AssertionError('external request')
 if r.resource_type=='document':route.fulfill(path=dist/'desk.html',content_type='text/html');return
 prefix='/_account-desk/'+dist.name+'/'
 if p.startswith(prefix):
  f=(dist/p[len(prefix):]).resolve();assert f.is_relative_to(dist) and f.is_file();route.fulfill(path=f,content_type=mimetypes.guess_type(f.name)[0]);return
 if p.startswith('/api/'):
  if r.method!='GET':writes.append((r.method,p));route.fulfill(status=405);return
  data={}
  if p.endswith('/auth/me'):data=user
  elif p==API+'/intake':
   q={k:v[0] for k,v in parse_qs(u.query).items()};queries.append(q);field=q.get('sort_by','id');order=q.get('sort_order','desc');page=int(q.get('page','1'));size=int(q.get('page_size','25'))
   assert field in ('id','account','created_at','stock_status') and order in ('asc','desc')
   items=sorted(records,key=lambda x:(x[field],x['id']),reverse=order=='desc');data={'items':items[(page-1)*size:page*size],'total':len(items)}
  elif p==API:data={'items':[]}
  elif p==API+'/platform':raise AssertionError('platform request')
  elif p.endswith('/compliance/status'):data={'required':False,'acknowledged':True}
  elif p.endswith('/settings/public'):data={'site_name':'Sub2API','risk_control_enabled':False}
  route.fulfill(json={'code':0,'data':data});return
 route.fulfill(status=204)
with sync_playwright() as pw:
 b=pw.chromium.launch(channel='chrome',headless=True)
 try:
  ctx=b.new_context(viewport={'width':1680,'height':1000},locale='zh-CN',service_workers='block');ctx.route('**/*',mock)
  ctx.add_init_script("(()=>{const u="+json.dumps(user)+";localStorage.setItem('auth_user',JSON.stringify(u));localStorage.setItem('auth_token','fixture');localStorage.setItem('sub2api_locale','zh');for(const k of ['admin_guide','user_guide','onboarding_tour'])localStorage.setItem(`${k}_${u.id}_${u.role}_v4_interactive`,'true')})()")
  pg=ctx.new_page();pg.set_default_timeout(12000);pg.on('pageerror',lambda e:errors.append(str(e)));pg.goto(SITE+PATH)
  ledger=pg.locator('section[aria-labelledby="desk-records-title"]');rows=ledger.locator('tbody tr');rows.nth(24).wait_for()
  assert rows.first.locator('[data-record-number]').inner_text()=='#30'
  first=rows.first.locator('input[type=checkbox]');head=ledger.locator('[data-select-page]');first.check();assert head.evaluate('(e)=>e.indeterminate')
  head.check();assert rows.locator('input:checked').count()==25
  ledger.get_by_role('button',name='清空选择',exact=True).click();assert rows.locator('input:checked').count()==0
  ledger.get_by_role('button',name='账号',exact=True).click();pg.wait_for_function("document.querySelector('[data-record-number]')?.textContent.trim()==='#30'");pg.wait_for_timeout(150)
  assert queries[-1]['sort_by']=='account' and queries[-1]['sort_order']=='asc' and queries[-1]['page']=='1'
  with pg.expect_response(lambda r:urlsplit(r.url).path==API+'/intake'):
   ledger.get_by_role('button',name='账号',exact=True).click()
  pg.wait_for_function("document.querySelector('[data-record-number]')?.textContent.trim()==='#1'")
  assert queries[-1]['sort_order']=='desc'
  # Select current-page row then page forward; the new page must start unselected.
  rows.first.locator('input[type=checkbox]').check()
  with pg.expect_response(lambda r:urlsplit(r.url).path==API+'/intake'):ledger.get_by_role('button',name='下一页资料',exact=True).click()
  pg.wait_for_function("document.querySelector('[data-record-number]')?.textContent.trim()==='#26'");assert rows.locator('input:checked').count()==0
  with pg.expect_response(lambda r:urlsplit(r.url).path==API+'/intake'):ledger.get_by_role('button',name='录入时间',exact=True).click()
  pg.wait_for_timeout(150);assert queries[-1]['page']=='1' and queries[-1]['sort_by']=='created_at'
  time=rows.first.locator('time');assert time.locator('span').count()>=2
  scroller=ledger.locator('[data-ledger-scroll]');left=rows.first.locator('.desk-account');right=rows.first.locator('.desk-actions')
  scroller.evaluate('(e)=>e.scrollLeft=0');pg.wait_for_timeout(100);before=[left.bounding_box()['x'],right.bounding_box()['x']]
  scroller.evaluate('(e)=>e.scrollLeft=e.scrollWidth');pg.wait_for_timeout(100);after=[left.bounding_box()['x'],right.bounding_box()['x']]
  assert all(abs(a-z)<2 for a,z in zip(before,after)),(before,after)
  ledger.screenshot(path=str(out/'test-r10-table.png'))
  assert not writes and not errors
  result={'synthetic':True,'checkboxes_and_indeterminate':True,'page_selection_cleared':True,'server_sort_params':queries,'id_not_row_index':True,'split_timestamp':True,'fixed_left_and_right':True,'writes':writes,'js_errors':errors}
  (out/'test-r10-table-smoke.json').write_text(json.dumps(result,ensure_ascii=False,indent=2));print(json.dumps(result,ensure_ascii=False))
 finally:b.close()
