"""Fixture SSE witness for rehearse.py. No paid model calls or reconnections."""
import argparse
import http.client
import json
import os
import subprocess
import sys
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *_): pass

    def do_GET(self):
        if self.path == '/health':
            self.send_response(200); self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(b'{"status":"ok"}'); return
        if self.path != '/__accountdesk_fixture_stream':
            self.send_error(404); return
        self.send_response(200)
        self.send_header('Content-Type','text/event-stream')
        self.send_header('X-Fixture-Component',os.environ.get('HOSTNAME','local'))
        self.send_header('Cache-Control','no-store'); self.send_header('X-Accel-Buffering','no'); self.end_headers()
        session=uuid.uuid4().hex
        try:
            for seq in range(6000):
                self.wfile.write(b'data: '+json.dumps([session,seq]).encode()+b'\n\n'); self.wfile.flush(); time.sleep(.1)
        except (BrokenPipeError,ConnectionResetError): pass


def witness(port, host_marker, action):
    cv=threading.Condition(); stop=threading.Event(); failure=[]; seen=[]
    def read():
        conn=http.client.HTTPConnection('127.0.0.1',port,timeout=7)
        try:
            conn.request('GET','/__accountdesk_fixture_stream')
            with conn.getresponse() as r:
                if r.status != 200 or r.getheader('Content-Type') != 'text/event-stream' or r.getheader('X-Fixture-Component') != host_marker:
                    raise RuntimeError('wrong fixture endpoint')
                while not stop.is_set():
                    line=r.readline(1024)
                    if line in (b'\n',b'\r\n'): continue
                    if not line.startswith(b'data: ') or not line.endswith(b'\n'): raise RuntimeError('lost or malformed stream')
                    key,seq=json.loads(line[6:])
                    with cv:
                        if not key or (seen and seen[0]!=key) or seq!=len(seen): raise RuntimeError('stream ID or sequence changed')
                        seen.append(key); cv.notify_all()
        except Exception as e:
            with cv: failure.append(e); cv.notify_all()
        finally: conn.close()

    def progress():
        with cv:
            target=len(seen)+1
            if not cv.wait_for(lambda: len(seen)>=target or failure,timeout=9): raise RuntimeError('no progress from original connection')
            if failure: raise RuntimeError('stream continuity failed') from failure[0]
    thread=threading.Thread(target=read,daemon=True); thread.start()
    try:
        progress(); action(); progress()
    finally:
        stop.set(); thread.join(timeout=8)
    if thread.is_alive() or failure: raise RuntimeError('stream witness failed')
    return len(seen)


def main():
    ap=argparse.ArgumentParser(description=__doc__)
    sub=ap.add_subparsers(dest='mode',required=True)
    sub.add_parser('serve',help='start the synthetic core; only for an isolated Docker daemon')
    sub.add_parser('selftest',help='test the witness itself on loopback without Docker')
    run=sub.add_parser('verify',help='run the actual Docker release/failure/rollback with one continuously open SSE connection')
    run.add_argument('--state',type=Path,required=True); run.add_argument('--core-health-port',type=int,required=True)
    for name in ('first','second','bad-ready'): run.add_argument('--'+name,nargs=2,required=True)
    a=ap.parse_args()
    if a.mode=='serve':
        ThreadingHTTPServer(('0.0.0.0',8080),Fixture).serve_forever(); return
    if a.mode=='selftest':
        with ThreadingHTTPServer(('127.0.0.1',0),Fixture) as s:
            thread=threading.Thread(target=s.serve_forever); thread.start()
            try: print('fixture-only consecutive SSE events:',witness(s.server_port,os.environ.get('HOSTNAME','local'),lambda:time.sleep(.35)))
            finally: s.shutdown(); thread.join()
        return
    import deskctl
    root=a.state.resolve()
    if not root.name.startswith('accountdesk-rehearsal-'): raise SystemExit('disposable rehearsal state required')
    c=deskctl.Controller(root)
    def identity():
        i=json.loads(c.call('inspect',c.settings['CORE_ENDPOINT']))[0]
        return i['Id'],i['State']['StartedAt'],i['State']['Pid'],i['RestartCount'],i['Config']['Hostname']
    before=identity()
    command=[sys.executable,'-B',str(Path(__file__).with_name('rehearse.py')),'--state',str(root),'--core-health-port',str(a.core_health_port),'--first',*a.first,'--second',*a.second,'--bad-ready',*a.bad_ready]
    events=witness(a.core_health_port,before[-1],lambda:subprocess.run(command,check=True,timeout=510))
    if before!=identity(): raise RuntimeError('core was restarted or replaced')
    print(json.dumps({'core_process_unchanged':True,'consecutive_events_on_one_connection':events}))


if __name__=='__main__': main()
