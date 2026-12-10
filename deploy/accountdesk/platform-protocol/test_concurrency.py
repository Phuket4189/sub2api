"""Local concurrency regression. Fake provider only; no network credentials needed."""
import asyncio
import contextlib
import importlib.util
import io
import json
from pathlib import Path
import sys
import threading
import time
import unittest
import unittest.mock

SID = 'fixture-session-123456789'
EMAIL = 'owner@example.invalid'
PROXY = 'socks5://fixture:fixture@127.0.0.1:1080'
BODY = {'session_id': SID, 'email': EMAIL, 'password': 'fixture-only', 'proxy': PROXY}


class FakeFlow:
    instances = []
    creates = 0

    def __init__(self, proxy):
        self.proxy = proxy
        self.loops = []
        type(self).instances.append(self)

    def loop(self):
        self.loops.append(asyncio.get_running_loop())

    async def open(self):
        self.loop()

    async def oauth_login(self, *args):
        self.loop()
        return 'fixture-token', None

    async def dashboard_login(self, token):
        self.loop()
        return {'session_key': 'fixture-session-key', 'org': 'org-fixture', 'role': 'owner', 'project': 'proj-fixture'}, None

    async def create_admin_key(self, *args):
        self.loop()
        type(self).creates += 1
        return {'admin_key': 'sk-admin-fixture_only_123456789', 'key_id': 'key_fixture'}, None

    async def close(self):
        self.loop()


class ConcurrencyTests(unittest.TestCase):
    def setUp(self):
        spec = importlib.util.spec_from_file_location('worker_lock_fixture', Path(__file__).with_name('worker.py'))
        self.w = importlib.util.module_from_spec(spec)
        sys.modules[spec.name] = self.w
        spec.loader.exec_module(self.w)
        FakeFlow.instances = []
        FakeFlow.creates = 0
        self.w.ProtocolFlow = FakeFlow
        self.logs = []
        self.w.log_event = lambda event, **fields: self.logs.append((event, fields))

    def call(self, fn, body):
        box = {}
        def run():
            try:
                box['value'] = fn(body)
            except BaseException as exc:
                box['error'] = exc
        t = threading.Thread(target=run, daemon=True)
        t.start()
        t.join(1.5)
        self.assertFalse(t.is_alive(), 'handler deadlocked after fake provider returned')
        if 'error' in box:
            raise box['error']
        return box['value']

    def login(self):
        return self.call(self.w.do_login, dict(BODY))

    def create(self):
        return self.call(self.w.do_create, {'session_id': SID, 'email': EMAIL, 'organization_id': 'org-fixture', 'name': 'Fixture key'})

    def test_successful_login_commits_and_releases_locks(self):
        code, result = self.login()
        self.assertEqual((code, result['status']), (200, 'authenticated'))
        self.assertIn(SID, self.w.SESSIONS)
        self.assertFalse(self.w.LOCK.locked())
        self.assertTrue(self.w.begin_operation())
        self.w.OPERATION.release()
        self.assertEqual(len(set(FakeFlow.instances[0].loops)), 1)
        self.assertEqual(self.logs[-1][1]['outcome'], 'authenticated')
        self.assertNotIn('fixture-token', json.dumps(result))
        self.assertNotIn('fixture-session-key', json.dumps(result))

    def test_unknown_and_expired_session_return_without_deadlock(self):
        self.assertEqual(self.create()[0], 404)
        self.login()
        self.w.SESSIONS[SID].expires = time.monotonic() - 1
        self.assertEqual(self.create()[0], 404)
        self.assertNotIn(SID, self.w.SESSIONS)
        self.assertFalse(self.w.LOCK.locked())

    def test_create_receipt_repeat_and_cancel_complete_locally(self):
        self.login()
        code, created = self.create()
        self.assertEqual((code, created['status']), (200, 'created'))
        self.assertEqual(self.create()[1], created)
        self.assertEqual(FakeFlow.creates, 1)
        self.assertEqual(self.call(self.w.do_cancel, {'session_id': SID})[1]['code'], 'CANCELLED')
        self.assertNotIn(SID, self.w.SESSIONS)

    def test_only_success_path_previously_deadlocked(self):
        class Rejected(FakeFlow):
            async def oauth_login(self, *args):
                return None, 'fixture_rejected'
        self.w.ProtocolFlow = Rejected
        self.assertEqual(self.login()[1]['code'], 'LOGIN_REJECTED')
        self.assertEqual(self.w.SESSIONS, {})
        self.w.ProtocolFlow = FakeFlow
        self.assertEqual(self.login()[1]['status'], 'authenticated')

    def test_timeout_keeps_busy_until_actual_child_exit(self):
        entered, release = threading.Event(), threading.Event()
        class Slow(FakeFlow):
            async def oauth_login(self, *args):
                entered.set()
                release.wait(3)
                return await super().oauth_login(*args)
        self.w.ProtocolFlow = Slow
        self.w.OPERATION_DEADLINE = .03
        try:
            code, value = self.login()
            self.assertTrue(entered.is_set())
            self.assertEqual((code, value['detail']), (200, 'OPERATION_TIMEOUT'))
            self.assertEqual(self.w.do_login(dict(BODY))[0], 409)
            self.assertEqual(self.create()[0], 409)
            # A large clock jump must not fabricate capacity while the child is alive.
            with unittest.mock.patch.object(self.w.time, 'monotonic', return_value=10**10):
                self.assertFalse(self.w.begin_operation())
            self.assertEqual(self.w.SESSIONS, {})
        finally:
            release.set()
            self.w.RUNNING_TASK.join(1)
        self.assertFalse(self.w.RUNNING_TASK.is_alive())
        self.w.ProtocolFlow = FakeFlow
        self.w.OPERATION_DEADLINE = 1
        self.assertEqual(self.login()[1]['status'], 'authenticated')

    def test_cleanup_is_part_of_child_lifetime(self):
        entered, release = threading.Event(), threading.Event()
        class SlowClose(FakeFlow):
            async def close(self):
                entered.set()
                release.wait(3)
        self.w.ProtocolFlow = SlowClose
        self.w.OPERATION_DEADLINE = .03
        try:
            self.assertEqual(self.login()[1]['detail'], 'OPERATION_TIMEOUT')
            self.assertTrue(entered.is_set())
            self.assertFalse(self.w.begin_operation())
        finally:
            release.set()
            self.w.RUNNING_TASK.join(1)
        self.assertTrue(self.w.begin_operation())
        self.w.OPERATION.release()

    def test_gate_also_covers_session_commit_after_child_exit(self):
        entered, release = threading.Event(), threading.Event()
        original = self.w._sweep_locked
        def pause():
            entered.set()
            release.wait(3)
            original()
        self.w._sweep_locked = pause
        box = {}
        t = threading.Thread(target=lambda: box.update(result=self.w.do_login(dict(BODY))), daemon=True)
        t.start()
        try:
            self.assertTrue(entered.wait(1))
            self.assertFalse(self.w.RUNNING_TASK.is_alive())
            self.assertEqual(self.w.do_login(dict(BODY))[0], 409)
        finally:
            release.set()
            t.join(1)
        self.assertFalse(t.is_alive())
        self.assertEqual(box['result'][1]['status'], 'authenticated')

    def test_validation_exception_and_cleanup_failure_release_gate(self):
        self.assertEqual(self.call(self.w.do_login, {'session_id': 'short'})[0], 400)
        class Broken(FakeFlow):
            async def oauth_login(self, *args):
                raise RuntimeError('SECRET_FIXTURE')
        self.w.ProtocolFlow = Broken
        result = self.login()[1]
        self.assertEqual(result['detail'], 'RuntimeError')
        self.assertNotIn('SECRET_FIXTURE', json.dumps(result))
        class BadClose(FakeFlow):
            async def close(self):
                raise RuntimeError('SECRET_CLEANUP')
        self.w.ProtocolFlow = BadClose
        self.assertEqual(self.login()[1]['status'], 'authenticated')
        self.assertFalse(self.w.OPERATION.locked())

    def test_concurrent_calls_keep_one_holder(self):
        barrier = threading.Barrier(12)
        release = threading.Event()
        lock = threading.Lock()
        acquired = []
        def call():
            barrier.wait(timeout=2)
            ok = self.w.begin_operation()
            with lock:
                acquired.append(ok)
            if ok:
                release.wait(3)
                self.w.OPERATION.release()
        threads = [threading.Thread(target=call, daemon=True) for _ in range(12)]
        for thread in threads:
            thread.start()
        try:
            deadline = time.monotonic() + 2
            while len(acquired) < 12 and time.monotonic() < deadline:
                threading.Event().wait(.005)
            self.assertEqual(len(acquired), 12)
            self.assertEqual(sum(acquired), 1)
        finally:
            release.set()
            for thread in threads:
                thread.join(1)
        self.assertFalse(self.w.OPERATION.locked())


if __name__ == '__main__':
    import unittest.mock
    unittest.main()
