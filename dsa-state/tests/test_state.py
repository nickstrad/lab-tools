import base64
import concurrent.futures
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest
import uuid

SPEC = importlib.util.spec_from_file_location('dsa', Path(__file__).resolve().parents[1] / 'dsa-state.py')
d = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(d)
SSTATE = os.environ.get('SSTATE', '/root/.local/bin/sstate')
SHA = 'a' * 40

def uid():
    return str(uuid.uuid4())

class StateTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='dsa-synthetic-')
        self.addCleanup(self.temp.cleanup)
        self.path = Path(self.temp.name)
        self.cfg = {'host': 'vm1', 'root': str(self.path / 'authority'), 'local_root': str(self.path / 'client'), 'sstate': SSTATE, 'sstate_revision': 'cc66134', 'plan': 'fictional', 'ttl': 3, 'test_margin': 1, 'renew_interval': .2}
        self.a = d.Authority(self.cfg)
        self.q('init', manifest={'plan': 'fictional', 'chunks': [{'id': 'x'}, {'id': 'y'}, {'id': 'z'}, {'id': 'four'}, {'id': 'dep'}, {'id': 'special', 'landing_requires': ['dep']}]})

    def q(self, op, **kw):
        return self.a.handle(dict(op=op, host='vm1', request_id=uid(), **kw))

    def claim(self, chunk='x', target_host='vm1'):
        admission = self.q('admit', chunk=chunk, phase='build', target_host=target_host, deps={})
        aid = uid()
        q = dict(op='claim', host=target_host, chunk=chunk, attempt=aid, admission=admission['id'], scope=str(self.path / aid), request_id=uid())
        return q, self.a.handle(q)

    def stop(self, q):
        return self.a.handle(dict(op='stop', host=q['host'], chunk=q['chunk'], attempt=q['attempt'], reason='synthetic verified stop', evidence={'kind': 'group-empty', 'verified': True, 'host': q['host'], 'attempt': q['attempt'], 'observed_at': d.utc(), 'detail': 'fixture has never launched a worker'}, request_id=uid()))

    def test_claim_contention_retry_and_fencing(self):
        q, receipt = self.claim()
        self.assertEqual(self.a.handle(q), receipt)
        with self.assertRaises(d.Error) as e:
            self.claim()
        self.assertEqual(e.exception.code, 3)
        with self.assertRaises(d.Error):
            self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=999)
        self.assertEqual(self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=receipt['lease'])['lease'], receipt['lease'])
        changed = dict(q, scope='/tmp/different')
        with self.assertRaises(d.Error):
            self.a.handle(changed)

    def test_expiry_quarantine_recovery(self):
        q, receipt = self.claim()
        time.sleep(3.1)
        with self.assertRaises(d.Error) as e:
            self.claim()
        self.assertEqual(e.exception.code, 3)
        self.claim('y')
        self.q('recover', chunk=q['chunk'], attempt=q['attempt'], reason='verified synthetic stop', evidence={'kind': 'group-empty', 'verified': True, 'host': q['host'], 'attempt': q['attempt'], 'observed_at': d.utc(), 'detail': 'never launched'})
        q2, r2 = self.claim()
        self.assertNotEqual(receipt['lease'], r2['lease'])
        with self.assertRaises(d.Error):
            self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=receipt['lease'])
        types = [e['type'] for e in self.a.ss('events', '--limit', '0')]
        self.assertIn('lease-taken-over', types)

    def test_global_slots(self):
        for c in ['x', 'y', 'z']:
            self.claim(c)
        with self.assertRaises(d.Error) as e:
            self.claim('four')
        self.assertEqual(e.exception.code, 3)
        self.assertEqual(sum(d.load(p)['active'] for p in (self.a.coord / 'slots').glob('*.json')), 3)

    def test_lead_and_paths(self):
        with self.assertRaises(d.Error):
            self.a.handle(dict(op='admit', host='lab', request_id=uid()))
        for name in ['../x', '..', 'A', 'x/y', 'é', 'x;true']:
            with self.assertRaises(d.Error):
                d.slug(name)
        source = Path(d.__file__).read_text()
        self.assertNotIn("'git', 'merge'", source)
        self.assertNotIn("'git', 'push'", source)

    def test_readable_export_cache(self):
        self.claim()
        exported = self.q('export')
        p = self.a.root / 'exports' / 'current'
        self.assertTrue(p.is_symlink())
        self.assertIn('Event watermark:', (p / 'BOARD.md').read_text())
        self.assertIn('# Landing queue', (p / 'QUEUE.md').read_text())
        c = d.Client(self.cfg)
        c.sync()
        self.assertTrue(c.cached()['cached'])
        self.assertGreaterEqual(c.cached()['age_seconds'], 0)
        self.assertEqual(exported['status']['event_watermark'], c.cached()['event_watermark'])

    def test_brief_immutable(self):
        m = {'chunk': 'x', 'phase': 'build', 'base_sha': SHA, 'sha256': d.digest(b'fictional brief'), 'dependencies': {}}
        q = dict(op='brief-put', host='vm1', id='fixture', manifest=m, content=base64.b64encode(b'fictional brief').decode(), request_id=uid())
        self.a.handle(q)
        self.assertEqual(self.a.read(dict(op='brief-get', id='fixture'))['manifest'], m)
        q.update(request_id=uid(), content=base64.b64encode(b'changed').decode())
        with self.assertRaises(d.Error):
            self.a.handle(q)

    def test_manifest_validation(self):
        p = self.path / 'upload'
        p.mkdir()
        for name in d.REQUIRED:
            (p / name).write_text('fictional')
        m = {'schema': 1, 'files': {name: {'sha256': d.digest((p / name).read_bytes()), 'bytes': (p / name).stat().st_size} for name in d.REQUIRED}}
        self.a.validate_final(p, m)
        (p / 'evil').write_text('no')
        with self.assertRaises(d.Error):
            self.a.validate_final(p, m)
        (p / 'evil').unlink()
        (p / 'run.log').unlink(); (p / 'run.log').symlink_to(p / 'brief.md')
        with self.assertRaises(d.Error):
            self.a.validate_final(p, m)

    def test_doctor_incomplete(self):
        q, _ = self.claim()
        path = self.a.coord / 'requests' / (uid() + '.json')
        d.put(path, {'id': uid(), 'state': 'prepared'})
        self.assertTrue(self.a.doctor()['issues'])

    def queue_fixture(self, chunk='x'):
        repo = self.path / 'repo'
        subprocess.run(['git', 'init', '-q', str(repo)], check=True)
        subprocess.run(['git', '-C', str(repo), '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '--allow-empty', '-qm', 'fixture'], check=True)
        head = d.git(repo, 'rev-parse', 'HEAD')
        self.cfg['repository'] = str(repo)
        q, receipt = self.claim(chunk)
        branch = 'work/' + q['attempt'][:8]
        subprocess.run(['git', '-C', str(repo), 'branch', branch], check=True)
        manifest = {'chunk': chunk, 'phase': 'build', 'base_sha': head, 'sha256': d.digest(b'fixture brief'), 'dependencies': {}}
        self.q('brief-put', id='fixture', manifest=manifest, content=base64.b64encode(b'fixture brief').decode())
        artifacts = []
        review = {'run_id': 'review-fixture', 'seat': 'fable', 'company': 'anthropic', 'verdict': 'PASS', 'reviewed_sha': head}
        for phase in ['build', 'review']:
            run_id = phase + '-fixture'
            p = self.a.root / 'incoming' / q['host'] / uid()
            p.mkdir(parents=True)
            meta = {'attempt': q['attempt'], 'head_sha': head, 'phase': phase}
            for name in d.REQUIRED:
                (p / name).write_text('fixture')
            d.put(p / 'run.json', meta)
            d.put(p / 'exit.json', {'code': 0})
            d.put(p / 'gates.json', {'tested_sha': head, 'commands': [{'command': 'true', 'exit_code': 0, 'log': 'run.log'}]})
            if phase == 'review':
                d.put(p / 'review.json', review)
            m = {'schema': 1, 'files': {f.name: {'sha256': d.digest(f.read_bytes()), 'bytes': f.stat().st_size} for f in p.iterdir()}}
            d.put(self.a.coord / 'runs' / (run_id + '.json'), {'attempt': q['attempt']})
            upload = self.q('upload', chunk=chunk, attempt=q['attempt'], run_id=run_id, upload_id=p.name, manifest=m)
            artifacts.append({'host': q['host'], 'attempt': q['attempt'], 'run_id': run_id, 'manifest_sha256': upload['manifest_sha256']})
        request = {'schema': 1, 'chunk': chunk, 'attempt': q['attempt'], 'lease': receipt['lease'], 'actor': receipt['actor'], 'host': q['host'], 'head_sha': head, 'base_sha': head, 'dependencies': {}, 'branch': branch, 'brief_id': 'fixture', 'brief_sha256': manifest['sha256'], 'builder_seat': 'opus', 'builder_company': 'anthropic', 'artifacts': artifacts, 'reviews': [review]}
        return dict(op='enqueue', host=q['host'], chunk=chunk, attempt=q['attempt'], lease=receipt['lease'], request=request, request_id=uid()), repo

    def test_queue_evidence_and_reservation(self):
        self.cfg['ttl'] = 120
        q, repo = self.queue_fixture()
        import copy
        for change in ['review-sha', 'reviewer', 'branch', 'lease']:
            bad = copy.deepcopy(q)
            bad['request_id'] = uid()
            if change == 'review-sha':
                bad['request']['reviews'][0]['reviewed_sha'] = 'b' * 40
            elif change == 'reviewer':
                bad['request']['reviews'][0]['seat'] = 'opus'
            elif change == 'branch':
                bad['request']['head_sha'] = 'b' * 40
            else:
                bad['lease'] = 999
            with self.assertRaises(d.Error):
                self.a.handle(bad)
        result = self.a.handle(q)
        self.assertEqual(result, self.a.handle(q))
        self.assertEqual(self.a.ss('chunk', 'show', 'x')['status'], 'review')
        with self.assertRaises(d.Error):
            self.claim()
        decision = self.q('decide', chunk='x', attempt=q['attempt'], state='held', expected_revision=0, reason='fixture hold')
        self.assertEqual(decision['revision'], 1)
        with self.assertRaises(d.Error):
            self.q('decide', chunk='x', attempt=q['attempt'], state='rejected', expected_revision=0, reason='stale', next_owner='fixture')
        self.q('decide', chunk='x', attempt=q['attempt'], state='rejected', expected_revision=1, reason='fixture reject', next_owner='fixture')
        # Rejection clears reservation but old attempt still needs explicit stop.
        self.assertFalse(self.a.reserved('x'))

    def test_claim_crash_boundaries(self):
        for label in ['prepared', 'sstate-0', 'file-' + 'claim-placeholder', 'file-' + 'slot-placeholder', 'applied', 'done']:
            with tempfile.TemporaryDirectory(prefix='dsa-crash-') as root:
                cfg = dict(self.cfg, root=root, ttl=120)
                a = d.Authority(cfg)
                a.handle(dict(op='init', host='vm1', request_id=uid(), manifest={'plan': 'fictional', 'chunks': [{'id': 'x'}]}))
                admission = a.handle(dict(op='admit', host='vm1', request_id=uid(), chunk='x', phase='build', target_host='vm1', deps={}))
                attempt = uid()
                if 'placeholder' in label:
                    label = 'file-' + (admission['id'] if 'claim-' in label else attempt) + '.json'
                q = dict(op='claim', host='vm1', request_id=uid(), chunk='x', attempt=attempt, admission=admission['id'], scope='/tmp/fictional')
                pid = os.fork()
                if pid == 0:
                    a.cfg = dict(cfg, test_fault=label)
                    a.handle(q)
                    os._exit(0)
                _, status = os.waitpid(pid, 0)
                self.assertEqual(os.waitstatus_to_exitcode(status), 86, label)
                result = d.Authority(cfg).handle(q)
                self.assertEqual(result['attempt'], attempt)
                self.assertEqual(len(d.Authority(cfg).ss('chunk', 'show', 'x')['leases']), 1)

    def test_queue_and_landing_crash_boundaries(self):
        self.cfg['ttl'] = 120
        q, repo = self.queue_fixture('special')
        for label in ['file-request.json', 'sstate-0', 'sstate-1', 'applied']:
            # Each fault run resumes the same request; later faults may already be past.
            pid = os.fork()
            if pid == 0:
                self.a.cfg = dict(self.cfg, test_fault=label)
                self.a.handle(q)
                os._exit(0)
            _, status = os.waitpid(pid, 0)
            self.assertIn(os.waitstatus_to_exitcode(status), [0, 86])
        self.a.handle(q)
        self.assertTrue(self.a.reserved('special'))
        head = q['request']['head_sha']
        subprocess.run(['git', '-C', str(repo), 'update-ref', 'refs/remotes/origin/main', head], check=True)
        landed = dict(op='decide', host='vm1', request_id=uid(), chunk='special', attempt=q['attempt'], expected_revision=0, state='landed', reason='synthetic landing', merge=head, verification={'origin_main_sha': head, 'verified_at': d.utc(), 'evidence': 'scratch repository only'})
        with self.assertRaises(d.Error):
            self.a.handle(landed)
        self.assertEqual(self.a.ss('chunk', 'show', 'special')['status'], 'review')
        # Mark scratch dependency landed through sstate, no production repo involved.
        self.a.ss('claim', 'dep', actor='fixture')
        self.a.ss('complete', 'dep', actor='fixture')
        landed['request_id'] = uid()
        pid = os.fork()
        if pid == 0:
            self.a.cfg = dict(self.cfg, test_fault='sstate-1')
            self.a.handle(landed)
            os._exit(0)
        _, status = os.waitpid(pid, 0)
        self.assertEqual(os.waitstatus_to_exitcode(status), 86)
        result = self.a.handle(landed)
        self.assertEqual(result['state'], 'landed')
        self.assertEqual(self.a.ss('chunk', 'show', 'special')['status'], 'done')

    def test_watchdog_supervisor_death_and_deadline(self):
        for reason in ['death', 'deadline', 'child-exit']:
            directory = self.path / reason
            directory.mkdir()
            rc, wc = os.pipe(); rr, wr = os.pipe()
            pid = os.fork()
            if pid == 0:
                os.close(wc); os.close(rr)
                script = "import os,signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); p=os.fork(); time.sleep(60)"
                if reason == 'child-exit':
                    script = "pass"
                d.guardian(rc, wr, ['python3', '-c', script], self.path, directory, d.clock() + .5)
            os.close(rc); os.close(wr)
            message = json.loads(os.read(rr, 65536))
            pgid = message['started']['pgid']
            if reason == 'death':
                os.close(wc)
            os.waitpid(pid, 0)
            if reason != 'death':
                os.close(wc)
            os.close(rr)
            ex = d.load(directory / 'exit.json')
            self.assertTrue(ex['group_empty'])
            self.assertTrue(d.empty_group(pgid))
            self.assertIn(ex['reason'], {'supervisor-died', 'safe-deadline', 'child-exit'})
            self.assertTrue((directory / 'result.md').exists())

    def test_supervisor_offline_late_reply_restart_and_outbox(self):
        import argparse
        original = Path.cwd()
        self.addCleanup(os.chdir, original)
        repo = self.path / 'repo'
        subprocess.run(['git', 'init', '-q', str(repo)], check=True)
        subprocess.run(['git', '-C', str(repo), '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '--allow-empty', '-qm', 'fixture'], check=True)
        head = d.git(repo, 'rev-parse', 'HEAD')
        for index, failure in enumerate(['offline', 'late', 'normal']):
            chunk = ['x', 'y', 'z'][index]
            attempt = uid()
            scope = self.path / attempt
            subprocess.run(['git', '-C', str(repo), 'worktree', 'add', '-qb', 'work/' + attempt[:8], str(scope)], check=True)
            adm = self.q('admit', chunk=chunk, phase='build', target_host='vm1', deps={})
            receipt = self.q('claim', chunk=chunk, attempt=attempt, admission=adm['id'], scope=str(scope))
            brief = 'brief-' + str(index)
            self.q('brief-put', id=brief, manifest={'chunk': chunk, 'phase': 'build', 'base_sha': head, 'dependencies': {}, 'sha256': d.digest(b'fictional')}, content=base64.b64encode(b'fictional').decode())
            c = d.Client(self.cfg)
            real_rpc = c.rpc
            calls = [0]
            def fake_rpc(q):
                if q['op'] == 'heartbeat':
                    calls[0] += 1
                    if calls[0] > 1:
                        if failure == 'offline':
                            raise d.Error('synthetic partition', 4)
                        if failure == 'late':
                            time.sleep(2.2)
                if failure == 'offline' and calls[0] > 1:
                    raise d.Error('synthetic partition', 4)
                return real_rpc(q)
            c.rpc = fake_rpc
            argv = ['python3', '-c', 'import os,signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); os.fork(); time.sleep(60)']
            if failure == 'normal':
                argv = ['python3', '-c', 'pass']
            args = argparse.Namespace(chunk=chunk, attempt=attempt, lease=receipt['lease'], phase='build', run_id='run-' + str(index), brief=brief, admission=None, seat='fixture', argv=argv)
            os.chdir(scope)
            result = d.supervise(c, args)
            self.assertTrue(result['exit']['group_empty'])
            self.assertEqual(result['exit']['reason'], 'child-exit' if failure == 'normal' else 'safe-deadline')
            if failure == 'offline':
                self.assertTrue(list((c.local / 'outbox').glob('*/request.json')))
                c.rpc = real_rpc
                c.sync(); c.sync()
                self.assertFalse(list((c.local / 'outbox').glob('*/request.json')))
            with self.assertRaises(d.Error) as e:
                d.supervise(c, args)
            self.assertEqual(e.exception.code, 3)
            os.chdir(original)

    def test_upload_interruption_duplicate_and_secret(self):
        self.cfg['ttl'] = 120
        q, _ = self.queue_fixture()
        # Final trees exist only after successful whole-manifest promotion.
        for item in q['request']['artifacts']:
            final = self.a.root / 'runs' / item['host'] / item['attempt'] / item['run_id'] / 'final'
            manifest = d.load(final / 'manifest.json')
            upload = dict(op='upload', host='vm1', request_id=uid(), chunk='x', attempt=q['attempt'], run_id=item['run_id'], upload_id=uid(), manifest=manifest)
            self.assertTrue(self.a.handle(upload)['promoted'])
            manifest['files']['result.md']['sha256'] = '0' * 64
            with self.assertRaises(d.Error):
                self.a.handle(dict(upload, request_id=uid()))
        partial = self.a.root / 'incoming' / 'vm1' / uid()
        partial.mkdir(parents=True)
        (partial / 'run.log').write_text('interrupted transfer')
        with self.assertRaises(d.Error):
            self.a.validate_final(partial, {'schema': 1, 'files': {'run.log': {'bytes': 20, 'sha256': '0' * 64}}})
        final = next((self.a.root / 'runs').glob('*/*/*/final'))
        secret = b'DSA_FIXTURE_SECRET_deliberately_seeded'
        (final / 'run.log').write_bytes(secret)
        manifest = d.load(final / 'manifest.json')
        manifest['files']['run.log'] = {'bytes': len(secret), 'sha256': d.digest(secret)}
        with self.assertRaises(d.Error):
            self.a.validate_final(final, manifest)

if __name__ == '__main__':
    unittest.main()
