#!/usr/bin/env python3
"""Destructive to a FRESH disposable desk project only. Does not manage the core."""
import argparse
import http.client
import json
from pathlib import Path
import subprocess
import threading
import time

import deskctl as d


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--state',required=True,type=Path)
    for arg in ('first','second','bad-ready'):
        p.add_argument('--'+arg,required=True,nargs=2,metavar=('RELEASE','LOCAL_IMAGE'))
    p.add_argument('--core-health-port',required=True,type=int,help='existing local read-only core HTTP /health endpoint')
    a=p.parse_args(); root=a.state.resolve(); c=d.Controller(root)
    d.require(root.name.startswith('accountdesk-rehearsal-') and d.load(root/'deployment.json')==d.EMPTY,'requires a fresh disposable accountdesk-rehearsal-* state; use a separate Docker daemon from production')
    with d.locked(root):
        c.release(*a.first); original=d.load(root/'deployment.json')['active']; r=a.first[0]
        identity=(root/'core-endpoint.id').read_text().strip()
        old_asset=d.bundle(root/'public'/r,r)[0]; expected=c.http(old_asset)
        stop=threading.Event(); failures=[]; samples=[]
        def sample():
            conn=http.client.HTTPConnection('127.0.0.1',a.core_health_port,timeout=2)
            try:
                conn.request('GET','/health'); resp=conn.getresponse()
                d.require(resp.status==200 and json.loads(resp.read(4096))['status']=='ok','core health interrupted')
                code,release,body=c.http(d.PAGES[0]); d.require(code==200 and release in (r,a.second[0]) and body==(root/'public'/release/'desk.html').read_bytes(),'desk page interrupted')
                d.require(c.http(old_asset)==expected,'old tab asset interrupted'); samples.append(release)
            finally: conn.close()
        def monitor():
            while not stop.is_set():
                try: sample()
                except Exception as e: failures.append(str(e)); return
                stop.wait(.25)
        sample(); t=threading.Thread(target=monitor); t.start()
        try:
            c.release(*a.second); sample()
            try: c.release(*a.bad_ready)
            except subprocess.CalledProcessError as e:
                d.require(e.cmd[-1]=='http://127.0.0.1:8091/readyz','fault occurred before the intended candidate readiness probe')
            else: raise RuntimeError('fault image unexpectedly healthy')
            d.require(d.load(root/'deployment.json')['active']['release']==a.second[0],'failed candidate changed committed release'); sample()
            c.release(); c.verify(original); c.guard(); sample()
        finally: stop.set(); t.join()
        d.require(not failures and (root/'core-endpoint.id').read_text().strip()==identity,'continuity/identity failure: '+repr(failures))
        print(json.dumps({'samples':len(samples),'sampled_releases':sorted(set(samples)),'failed_ready':a.bad_ready[0],'restored':r,'core_endpoint_unchanged':True}))


if __name__=='__main__': main()
