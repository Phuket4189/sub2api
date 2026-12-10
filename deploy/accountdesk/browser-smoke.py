"""Exercise built assets, old-shell handoff and manual intake in a synthetic browser.

Usage: python browser-smoke.py /absolute/path/to/dist-account-desk/RELEASE
Set DESK_TEST_CHROME to an installed browser when Playwright Chromium is absent.
All requests are fulfilled or blocked in-process. No real accounts or hosts.
"""
import json
import mimetypes
import os
from pathlib import Path
import sys
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright

SITE = 'https://desk-smoke.invalid'
DESK = '/admin/account-desk'
INTAKE = '/api/v1/admin/account-desk/intake'
dist = Path(sys.argv[1]).resolve()
assets = '/_account-desk/' + dist.name + '/'
assert (dist/'desk.html').is_file()
fixture = {'id': 81, 'username': 'fixture', 'email': 'test@example.invalid', 'role': 'admin', 'status': 'active', 'concurrency': 1}
rows = []
actions = []
errors = []
external = []
docs = []
served = []

def mock(route):
    req = route.request
    url = urlsplit(req.url); path = url.path
    if (url.scheme, url.hostname) != ('https', 'desk-smoke.invalid'):
        external.append(url.hostname); route.abort(); return
    def success(data):
        route.fulfill(status=200, content_type='application/json', body=json.dumps({'code':0,'data':data}))
    if req.resource_type == 'document':
        docs.append(path)
        if path in (DESK, DESK+'/settings'):
            route.fulfill(path=dist/'desk.html', content_type='text/html'); return
        route.fulfill(content_type='text/html', body='<html><head><script defer src="/_account-desk/bridge.js"></script></head><body><a href="/admin/account-desk" onclick="event.preventDefault()">Desk</a><h1>Core fixture</h1></body></html>'); return
    if path == '/_account-desk/bridge.js':
        route.fulfill(path=Path(__file__).with_name('bridge.js'),content_type='text/javascript'); return
    if path.startswith(assets):
        target = (dist/path[len(assets):]).resolve()
        assert target.is_relative_to(dist) and target.is_file(), path
        served.append(path); route.fulfill(path=target, content_type=mimetypes.guess_type(target.name)[0] or 'application/octet-stream'); return
    if path.startswith('/api/'):
        if req.method == 'GET':
            if path.endswith('/auth/me'): success(fixture)
            elif path == INTAKE: success({'items':rows, 'total':len(rows)})
            elif path.endswith('/admin/account-desk'): success({'items':[]})
            elif path.endswith('/compliance/status'): success({'required':False,'acknowledged':True})
            elif path.endswith('/settings/public'): success({'site_name':'Sub2API','risk_control_enabled':True})
            else: success({})
            return
        actions.append(path)
        if path == INTAKE and req.method=='POST':
            items=req.post_data_json['items']
            assert [(x['account'],x.get('note',''),bool(x.get('mailbox_url'))) for x in items]==[('first','',True),('second','fixture note',False)]
            for i,x in enumerate(items):
                rows.append({'id':i+1,'account':x['account'],'note':x.get('note',''),'has_mailbox':bool(x.get('mailbox_url')),'created_at':'2026-01-01T00:00:00Z'})
            success({'inserted':2,'skipped':0}); return
        raise AssertionError('unexpected mutating request: '+path)
    route.fulfill(status=204)

with sync_playwright() as p:
    browser=p.chromium.launch(headless=True,executable_path=os.environ.get('DESK_TEST_CHROME'))
    try:
        ctx=browser.new_context(viewport={'width':1440,'height':960},locale='zh-CN',service_workers='block')
        ctx.add_init_script("""(()=>{ localStorage.setItem('auth_user',JSON.stringify(%s));localStorage.setItem('auth_token','local-fixture');localStorage.setItem('sub2api_locale','zh');localStorage.setItem('admin_guide_81_admin_v4_interactive','true') })()""" % json.dumps(fixture))
        ctx.route('**/*',mock)
        page=ctx.new_page();page.set_default_timeout(12000)
        page.on('pageerror',lambda err: errors.append(str(err)))
        page.goto(SITE+'/admin/accounts');page.get_by_text('Desk',exact=True).click()
        page.get_by_role('button',name='批量录入',exact=True).click()
        dialog=page.get_by_role('dialog',name='批量录入',exact=True)
        sample=b'first----example-only----factor-one----https://mail.invalid/private?sample=1\r\nsecond---example-only---factor-two---fixture note'
        def preview():
            dialog.locator('textarea').fill(sample.decode())
            dialog.get_by_role('button', name='预览资料').click()
            dialog.get_by_text('fixture note',exact=True).wait_for()
            visible=dialog.inner_text()
            assert all(x not in visible for x in ('example-only','factor-one','mail.invalid'))
        preview()
        dialog.get_by_role('button',name='取消',exact=True).click();assert not actions
        page.get_by_role('button',name='批量录入',exact=True).click();preview()
        dialog.get_by_role('button',name='确认录入').click()
        dialog.get_by_text('已录入: 2',exact=False).wait_for()
        assert not page.locator('input[autocomplete="one-time-code"]').count()
        assert actions == [INTAKE], actions
        assert len(rows)==2 and len(docs)==2
        dialog.get_by_role('button',name='返回首页',exact=True).click()
        row=page.locator('tr').filter(has_text='fixture note');row.get_by_text('待授权 · 尚无关联结果',exact=True).wait_for()
        row.get_by_role('button',name='前往官方授权').click()
        assert page.locator('#desk-name').input_value()=='second' and not page.get_by_role('dialog').count()
        page.get_by_role('button',name='取消',exact=True).click()
        page.locator('nav a[href="/admin/accounts"]').first.click()
        page.get_by_role('heading',name='Core fixture').wait_for()
        assert docs==['/admin/accounts',DESK,'/admin/accounts'] and served and not errors and not external
        print(json.dumps({'document_navigation':docs,'fixture_rows':len(rows),'cancel_writes':0,'published':False,'external_calls':0,'versioned_assets':len(served)},ensure_ascii=False))
        ctx.close()
    finally:
        browser.close()
