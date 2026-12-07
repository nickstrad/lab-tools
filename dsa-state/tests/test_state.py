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
        (p / 'run.log').unlink()
        os.mkfifo(p / 'run.log')
        with self.assertRaises(d.Error):
            self.a.validate_final(p, m)
        (p / 'run.log').unlink()
        (p / 'run.log').write_text('changed checksum')
        with self.assertRaises(d.Error):
            self.a.validate_final(p, m)
        (p / 'run.log').write_text('fictional')
        m['files']['../traversal'] = {'bytes': 0, 'sha256': '0' * 64}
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
            brief_id = 'fixture' if phase == 'build' else 'fixture-review'
            if phase == 'review':
                self.q('brief-put', id=brief_id, manifest=dict(manifest, phase='review'), content=base64.b64encode(b'fixture brief').decode())
            meta = {'attempt': q['attempt'], 'head_sha': head, 'phase': phase, 'base_sha': head, 'brief_sha256': manifest['sha256'], 'brief_id': brief_id, 'run_id': run_id, 'host': q['host'], 'chunk': chunk, 'seat': 'opus' if phase == 'build' else 'fable', 'company': 'anthropic'}
            for name in d.REQUIRED:
                (p / name).write_text('fixture')
            (p / 'brief.md').write_bytes(b'fixture brief')
            d.put(p / 'run.json', meta)
            d.put(p / 'exit.json', {'code': 0, 'group_empty': True})
            d.put(p / 'gates.json', {'tested_sha': head, 'commands': [{'command': 'true', 'exit_code': 0, 'log': 'run.log'}]})
            if phase == 'review':
                d.put(p / 'review.json', review)
            m = {'schema': 1, 'files': {f.name: {'sha256': d.digest(f.read_bytes()), 'bytes': f.stat().st_size} for f in p.iterdir()}}
            d.put(self.a.coord / 'runs' / (run_id + '.json'), {'attempt': q['attempt'], 'exited': True, 'run_id': run_id, 'host': q['host']})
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
            args = argparse.Namespace(chunk=chunk, attempt=attempt, lease=receipt['lease'], phase='build', run_id='run-' + str(index), brief=brief, admission=None, seat='fixture', company='fixture', argv=argv)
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

    def test_every_durable_claim_queue_landed_boundary(self):
        import shutil
        self.cfg['ttl'] = 600
        def exercise(request, check):
            snapshot = self.path / ('snapshot-' + uid())
            shutil.copytree(self.a.root, snapshot)
            original_replace = os.replace
            count = [0]
            def launch(root, stop_at):
                cfg = dict(self.cfg, root=str(root))
                a = d.Authority(cfg)
                ss = a.ss
                def boundary():
                    count[0] += 1
                    if count[0] == stop_at:
                        os._exit(86)
                def replace(*args, **kw):
                    original_replace(*args, **kw)
                    boundary()
                def state(*args, **kw):
                    result = ss(*args, **kw)
                    if args[0] in {'claim', 'review', 'release', 'complete', 'note'}:
                        boundary()
                    return result
                os.replace = replace
                a.ss = state
                try:
                    return a.handle(request)
                finally:
                    os.replace = original_replace
            baseline = self.path / ('baseline-' + uid())
            shutil.copytree(snapshot, baseline)
            launch(baseline, -1)
            boundaries = count[0]
            self.assertGreater(boundaries, 5)
            for stop_at in range(1, boundaries + 1):
                root = self.path / ('boundary-' + uid())
                shutil.copytree(snapshot, root)
                pid = os.fork()
                if pid == 0:
                    count[0] = 0
                    launch(root, stop_at)
                    os._exit(0)
                _, status = os.waitpid(pid, 0)
                self.assertEqual(os.waitstatus_to_exitcode(status), 86, (request['op'], stop_at))
                a = d.Authority(dict(self.cfg, root=str(root)))
                try:
                    result = a.handle(request)
                except Exception as e:
                    self.fail(str((request['op'], stop_at, boundaries, str(e))))
                check(a, result)
            return boundaries
        admission = self.q('admit', chunk='four', phase='build', target_host='vm1', deps={})
        request = dict(op='claim', host='vm1', request_id=uid(), chunk='four', attempt=uid(), admission=admission['id'], scope='/tmp/synthetic')
        def check_claim(a, result):
            self.assertEqual(len(a.ss('chunk', 'show', 'four')['leases']), 1)
        claim_boundaries = exercise(request, check_claim)
        queued, repo = self.queue_fixture('special')
        def check_queue(a, result):
            self.assertTrue(a.reserved('special'))
            self.assertIsNone(a.ss('chunk', 'show', 'special')['lease'])
        queue_boundaries = exercise(queued, check_queue)
        self.a.handle(queued)
        self.a.ss('claim', 'dep', actor='fixture')
        self.a.ss('complete', 'dep', actor='fixture')
        head = queued['request']['head_sha']
        subprocess.run(['git', '-C', str(repo), 'update-ref', 'refs/remotes/origin/main', head], check=True)
        landed = dict(op='decide', host='vm1', request_id=uid(), chunk='special', attempt=queued['attempt'], expected_revision=0, state='landed', reason='synthetic', merge=head, verification={'origin_main_sha': head, 'verified_at': d.utc(), 'evidence': 'scratch only'})
        def check_landed(a, result):
            self.assertEqual(a.ss('chunk', 'show', 'special')['status'], 'done')
            self.assertEqual(a.queue_entries()[0]['decision']['state'], 'landed')
        landed_boundaries = exercise(landed, check_landed)
        print('Crash matrix durable boundaries:', claim_boundaries, queue_boundaries, landed_boundaries, flush=True)

    def test_malformed_requests_snapshot_immutability_and_clock_jump(self):
        # Invalid payloads cannot poison the recovery queue for unrelated chunks.
        with self.assertRaises(d.Error):
            self.q('admit', chunk='x', phase='build', target_host='vm1', deps=[])
        self.claim('y')
        self.cfg['ttl'] = 120
        q, receipt = self.claim('x')
        d.put(self.a.coord / 'runs' / 'snapshot-fixture.json', {'attempt': q['attempt'], 'host': q['host']})
        status = {'observed_at': d.utc(), 'seq': 5, 'state': 'running'}
        snap = dict(op='snapshot', host='vm1', request_id=uid(), chunk='x', attempt=q['attempt'], run_id='snapshot-fixture', seq=5, status=status, tail='fictional')
        self.a.handle(snap)
        self.a.handle(dict(snap, request_id=uid()))
        with self.assertRaises(d.Error):
            self.a.handle(dict(snap, request_id=uid(), tail='changed'))
        self.a.handle(dict(snap, request_id=uid(), seq=4, status=dict(status, seq=4)))
        observations = self.q('status')['observations']
        self.assertEqual(observations[0]['seq'], 5)
        self.assertGreaterEqual(observations[0]['observation_age_seconds'], 0)
        stamp = self.a.coord / 'clock.json'
        value = d.load(stamp); value['wall'] += 3600; d.put(stamp, value)
        self.assertTrue(any(x.get('clock_reconciliation') for x in self.a.doctor()['issues']))
        with self.assertRaises(d.Error) as e:
            self.claim('z')
        self.assertEqual(e.exception.code, 5)

    def test_enqueue_recovery_after_lease_expiry(self):
        self.cfg['ttl'] = 3
        q, repo = self.queue_fixture()
        # Renew fixture after its setup so the accepted enqueue is initially live.
        self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=q['lease'])
        pid = os.fork()
        if pid == 0:
            self.a.cfg = dict(self.cfg, test_fault='file-request.json')
            self.a.handle(q)
            os._exit(0)
        _, status = os.waitpid(pid, 0)
        self.assertEqual(os.waitstatus_to_exitcode(status), 86)
        time.sleep(3.1)
        result = self.a.handle(q)
        self.assertEqual(result['state'], 'pending')
        self.assertEqual(self.a.ss('chunk', 'show', 'x')['status'], 'review')
        self.assertIsNone(self.a.ss('chunk', 'show', 'x')['lease'])
        self.assertTrue(self.a.reserved('x'))
        # The old worker actor was never renewed. Reconciliation uses a lead-only actor.
        self.assertTrue(any(e['actor'].startswith('reconcile-') for e in self.a.ss('events', '--limit', '0')))

    def test_review_repair_admissions_and_export_failure(self):
        self.cfg['ttl'] = 120
        q, receipt = self.claim()
        common = {'chunk': 'x', 'attempt': q['attempt'], 'lease': receipt['lease']}
        scope = d.load(self.a.attempt_path(q['attempt']))['scope']
        def brief(name, phase):
            self.q('brief-put', id=name, manifest={'chunk': 'x', 'phase': phase, 'base_sha': SHA, 'dependencies': {}, 'sha256': d.digest(b'fixture')}, content=base64.b64encode(b'fixture').decode())
        brief('build', 'build'); brief('review', 'review'); brief('repair', 'repair')
        self.q('run-begin', **common, phase='build', run_id='build', brief='build', base_sha=SHA, head_sha=SHA, scope=scope, branch='work/' + q['attempt'][:8])
        self.q('run-exit', **common, run_id='build', group_empty=True, evidence={'fixture': 'observed exit'})
        self.assertFalse(d.load(self.a.slot_path(q['attempt']))['active'])
        self.q('run-begin', **common, phase='review', run_id='review', brief='review', base_sha=SHA, head_sha=SHA, scope=scope + '-review', branch='review/' + q['attempt'][:8])
        self.assertFalse(d.load(self.a.slot_path(q['attempt']))['active'])
        self.q('run-exit', **common, run_id='review', group_empty=True, evidence={'fixture': 'observed exit'})
        with self.assertRaises(d.Error):
            self.q('run-begin', **common, phase='repair', run_id='repair', brief='repair', base_sha=SHA, head_sha=SHA, scope=scope + '-repair', branch='repair/' + q['attempt'][:8], admission=q['admission'])
        fresh = self.q('admit', chunk='x', phase='repair', target_host='vm1', deps={})
        self.q('run-begin', **common, phase='repair', run_id='repair', brief='repair', base_sha=SHA, head_sha=SHA, scope=scope + '-repair', branch='repair/' + q['attempt'][:8], admission=fresh['id'])
        self.assertTrue(d.load(self.a.slot_path(q['attempt']))['active'])
        # Uncertain running work retains its slot even if its lease is considered stale.
        self.assertFalse(d.load(self.a.attempt_path(q['attempt']))['stopped'])
        original = self.a.export
        self.a.export = lambda: (_ for _ in ()).throw(d.Error('synthetic export failure'))
        with self.assertRaises(d.Error):
            self.q('export')
        self.assertEqual(self.q('heartbeat', **common)['lease'], receipt['lease'])
        self.a.export = original
        self.assertIn('generation', self.q('export'))

    def test_queue_rejects_failed_gate_and_missing_report(self):
        import copy
        self.cfg['ttl'] = 120
        request, repo = self.queue_fixture()
        artifact = request['request']['artifacts'][0]
        directory = self.a.root / 'runs' / artifact['host'] / artifact['attempt'] / artifact['run_id'] / 'final'
        original = {p.name: p.read_bytes() for p in directory.iterdir()}
        for mutation in ['failed-gate', 'missing-report', 'failed-exit', 'missing-build']:
            for name, content in original.items():
                (directory / name).write_bytes(content)
            bad = copy.deepcopy(request); bad['request_id'] = uid()
            if mutation == 'failed-gate':
                gates = d.load(directory / 'gates.json'); gates['commands'][0]['exit_code'] = 1; d.put(directory / 'gates.json', gates)
            elif mutation == 'missing-report':
                (directory / 'result.md').unlink()
            elif mutation == 'failed-exit':
                d.put(directory / 'exit.json', {'code': 1, 'group_empty': True})
            else:
                bad['request']['artifacts'] = bad['request']['artifacts'][1:]
            if mutation != 'missing-build':
                manifest = {'schema': 1, 'files': {p.name: {'bytes': p.stat().st_size, 'sha256': d.digest(p.read_bytes())} for p in directory.iterdir() if p.name != 'manifest.json'}}
                d.put(directory / 'manifest.json', manifest)
                bad['request']['artifacts'][0]['manifest_sha256'] = d.digest((directory / 'manifest.json').read_bytes())
            with self.assertRaises(d.Error) as e:
                self.a.handle(bad)
            self.assertEqual(e.exception.code, 5)
            self.assertFalse(self.a.reserved('x'))
        for name, content in original.items():
            (directory / name).write_bytes(content)
        self.assertEqual(self.a.handle(request)['state'], 'pending')

    def test_bad_and_expired_journals_do_not_wedge_authority(self):
        self.cfg['ttl'] = 2
        for op, kwargs in [('heartbeat', {'chunk': 'x', 'attempt': uid(), 'lease': 1}), ('decide', {'chunk': 'x', 'attempt': uid(), 'state': 'landed', 'expected_revision': 0, 'reason': 'missing'})]:
            with self.assertRaises(d.Error):
                self.q(op, **kwargs)
            self.assertIn('chunks', self.q('status'))
        q, receipt = self.claim('x')
        for stage in ['prepared', 'applied']:
            request = dict(op='heartbeat', host='vm1', request_id=uid(), chunk='x', attempt=q['attempt'], lease=receipt['lease'])
            if stage == 'applied':
                # Use a fresh lease on another chunk for the applied case.
                q, receipt = self.claim('y')
                request.update(chunk='y', attempt=q['attempt'], lease=receipt['lease'])
            pid = os.fork()
            if pid == 0:
                self.a.cfg = dict(self.cfg, test_fault=stage)
                self.a.handle(request)
                os._exit(0)
            _, status = os.waitpid(pid, 0)
            self.assertEqual(os.waitstatus_to_exitcode(status), 86)
            time.sleep(2.1)
            self.assertIn('chunks', self.q('status'))
            retried = self.a.handle(request)
            self.assertEqual('error' in retried, stage == 'prepared')
        self.claim('z')
        self.assertFalse(list((self.a.coord / 'requests').glob('*.json')))
        self.assertTrue(list((self.a.coord / 'receipts').glob('*.json')))

    def test_watchdog_tracks_setsid_and_signal_disposition(self):
        directory = self.path / 'setsid'
        directory.mkdir()
        rc, wc = os.pipe(); rr, wr = os.pipe()
        pid = os.fork()
        if pid == 0:
            os.close(wc); os.close(rr)
            script = "import subprocess,time,signal; assert signal.getsignal(signal.SIGTERM)==signal.SIG_DFL; subprocess.Popen(['python3','-c','import signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); time.sleep(60)'],start_new_session=True); time.sleep(60)"
            d.guardian(rc, wr, ['python3', '-c', script], self.path, directory, d.clock() + 1.2)
        os.close(rc); os.close(wr)
        first = json.loads(os.read(rr, 65536))
        time.sleep(.3)
        tracked = d.descendants(pid)
        self.assertGreaterEqual(len(tracked), 2)
        os.waitpid(pid, 0)
        os.close(wc); os.close(rr)
        ex = d.load(directory / 'exit.json')
        self.assertTrue(ex['group_empty'])
        self.assertFalse(any(Path('/proc', str(p)).exists() for p in tracked))

    def test_completed_receipts_do_not_enter_recovery_scan(self):
        # Large archived log tails are pruned; UUID lookup is direct, no receipt scans.
        q, receipt = self.claim()
        d.put(self.a.coord / 'runs' / 'snapshot-fixture.json', {'attempt': q['attempt'], 'host': q['host']})
        request = dict(op='snapshot', host='vm1', request_id=uid(), chunk='x', attempt=q['attempt'], run_id='snapshot-fixture', seq=1, status={'seq': 1, 'observed_at': d.utc()}, tail='bounded-' * 4000)
        self.a.handle(request)
        record = d.load(self.a.coord / 'receipts' / (request['request_id'] + '.json'))
        self.assertNotIn('tail', record['request'])
        self.assertEqual(self.a.handle(request)['seq'], 1)
        receipts = self.a.coord / 'receipts'
        for i in range(1000):
            (receipts / ('unused-' + str(i) + '.json')).write_text('not parsed in a status or heartbeat')
        self.assertIn('chunks', self.q('status'))
        self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=receipt['lease'])

    def test_lead_resolution_of_uncertain_chunk_preserves_other_work(self):
        self.cfg['ttl'] = 120
        q, receipt = self.claim()
        target = uid()
        original = dict(op='note', host='vm1', chunk='x', attempt=q['attempt'], text='uncertain synthetic note', request_id=target)
        d.put(self.a.coord / 'requests' / (target + '.json'), {'id': target, 'state': 'prepared', 'created_at': d.utc(), 'request': original, 'steps': [{'argv': ['note', 'deliberately-divergent'], 'actor': 'vm1', 'before': 0, 'result': {}}]})
        self.assertIn(target, self.q('status')['incomplete_requests'])
        self.claim('y')
        with self.assertRaises(d.Error):
            self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=receipt['lease'])
        evidence = {'kind': 'group-empty', 'verified': True, 'attempt': q['attempt'], 'host': 'vm1', 'observed_at': d.utc(), 'detail': 'synthetic attempt never launched'}
        result = self.q('resolve-request', target_request=target, evidence=evidence, reason='verified synthetic stop')
        self.assertEqual(result['resolved'], target)
        self.assertNotIn(target, self.q('status')['incomplete_requests'])
        with self.assertRaises(d.Error) as e:
            self.q('heartbeat', chunk='x', attempt=q['attempt'], lease=receipt['lease'])
        self.assertEqual(e.exception.code, 3)
        self.assertTrue(d.load(self.a.attempt_path(q['attempt']))['stopped'])

    def test_speculative_dependency_and_cross_host_fresh_review(self):
        self.cfg['ttl'] = 120
        deps = {'dep': SHA}
        admission = self.q('admit', chunk='special', phase='build', target_host='vm1', deps=deps)
        attempt = uid(); scope = str(self.path / attempt)
        receipt = self.q('claim', chunk='special', attempt=attempt, admission=admission['id'], scope=scope)
        common = {'chunk': 'special', 'attempt': attempt, 'lease': receipt['lease']}
        for phase in ['build', 'review']:
            self.q('brief-put', id='spec-' + phase, manifest={'chunk': 'special', 'phase': phase, 'base_sha': SHA, 'dependencies': deps, 'sha256': d.digest(b'fictional')}, content=base64.b64encode(b'fictional').decode())
        self.assertEqual(self.a.ss('chunk', 'show', 'dep')['status'], 'todo')
        self.assertTrue(self.q('run-begin', **common, phase='build', run_id='spec-build', brief='spec-build', base_sha=SHA, head_sha=SHA, scope=scope, branch='build/' + attempt[:8])['authorized'])
        self.q('run-exit', **common, run_id='spec-build', group_empty=True, evidence={'fixture': 'observed exit'})
        # Reusing the builder's worktree is rejected; a fresh lab review needs no slot.
        with self.assertRaises(d.Error):
            self.q('run-begin', **common, phase='review', run_id='spec-review', brief='spec-review', base_sha=SHA, head_sha=SHA, scope=scope, branch='review/' + attempt[:8])
        reviewed = self.a.handle(dict(op='run-begin', host='lab', request_id=uid(), **common, phase='review', run_id='spec-review', brief='spec-review', base_sha=SHA, head_sha=SHA, scope='/tmp/fresh-lab-review-' + attempt, branch='review/' + attempt[:8]))
        self.assertTrue(reviewed['authorized'])
        self.assertFalse(d.load(self.a.slot_path(attempt))['active'])
        self.a.handle(dict(op='heartbeat', host='lab', request_id=uid(), **common))
        self.assertEqual(self.a.ss('chunk', 'show', 'dep')['status'], 'todo')

    def test_outbox_observed_exit_precedes_stop_regardless_of_uuid(self):
        self.cfg['ttl'] = 120
        q, receipt = self.claim()
        common = {'chunk': 'x', 'attempt': q['attempt'], 'lease': receipt['lease']}
        d.put(self.a.coord / 'runs' / 'outbox-run.json', dict(attempt=q['attempt'], host='vm1', run_id='outbox-run', exited=False))
        c = d.Client(self.cfg)
        evidence = {'kind': 'group-empty', 'verified': True, 'attempt': q['attempt'], 'host': 'vm1', 'observed_at': d.utc(), 'detail': 'fixture verified stop'}
        stop = dict(op='stop', **common, reason='offline fixture', evidence=evidence, request_id='00000000-0000-0000-0000-000000000001')
        exited = dict(op='run-exit', **common, run_id='outbox-run', group_empty=True, evidence=evidence, request_id='ffffffff-ffff-ffff-ffff-ffffffffffff')
        for record in [stop, exited]:
            d.put(c.local / 'outbox' / record['request_id'] / 'request.json', record)
        synced = c.sync()
        self.assertTrue(synced['synced'], synced)
        self.assertFalse(list((c.local / 'outbox').glob('*/request.json')))
        self.assertTrue(d.load(self.a.attempt_path(q['attempt']))['stopped'])

    def test_suspend_jump_and_actual_supervisor_sigkill(self):
        import signal
        for mode in ['suspend', 'sigkill']:
            directory = self.path / mode
            directory.mkdir()
            supervisor = os.fork()
            if supervisor == 0:
                rc, wc = os.pipe(); rr, wr = os.pipe()
                watcher = os.fork()
                if watcher == 0:
                    os.close(wc); os.close(rr)
                    real_clock = d.clock
                    began = real_clock()
                    if mode == 'suspend':
                        d.clock = lambda: real_clock() + (1000 if real_clock() - began > .2 else 0)
                    d.guardian(rc, wr, ['python3', '-c', 'import os,signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); os.fork(); time.sleep(60)'], self.path, directory, real_clock() + 1.5)
                os.close(rc); os.close(wr)
                first = json.loads(os.read(rr, 65536))
                d.put(directory / 'started.json', first)
                if mode == 'sigkill':
                    time.sleep(60)
                else:
                    os.waitpid(watcher, 0)
                    os.close(wc); os.close(rr)
                    os._exit(0)
            until = d.clock() + 5
            while not (directory / 'started.json').exists() and d.clock() < until:
                time.sleep(.01)
            self.assertTrue((directory / 'started.json').exists())
            if mode == 'sigkill':
                os.kill(supervisor, signal.SIGKILL)
            os.waitpid(supervisor, 0)
            while not (directory / 'exit.json').exists() and d.clock() < until:
                time.sleep(.01)
            ex = d.load(directory / 'exit.json')
            self.assertTrue(ex['group_empty'])
            self.assertEqual(ex['reason'], 'supervisor-died' if mode == 'sigkill' else 'safe-deadline')
            self.assertTrue(d.empty_group(d.load(directory / 'started.json')['started']['pgid']))

    def test_local_stop_replays_watchdog_exit_before_chain_stop(self):
        import argparse
        import signal
        repo = self.path / 'repo'
        subprocess.run(['git', 'init', '-q', str(repo)], check=True)
        subprocess.run(['git', '-C', str(repo), '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '--allow-empty', '-qm', 'fixture'], check=True)
        head = d.git(repo, 'rev-parse', 'HEAD')
        self.cfg['ttl'] = 120
        for chunk, mode in zip(['x', 'y', 'z', 'four'], ['queued', 'publication-gap', 'offline', 'blocked']):
            with self.subTest(mode=mode):
                attempt = uid()
                scope = self.path / attempt
                subprocess.run(['git', '-C', str(repo), 'worktree', 'add', '-qb', 'work/' + attempt[:8], str(scope)], check=True)
                adm = self.q('admit', chunk=chunk, phase='build', target_host='vm1', deps={})
                receipt = self.q('claim', chunk=chunk, attempt=attempt, admission=adm['id'], scope=str(scope))
                self.q('brief-put', id=mode, manifest={'chunk': chunk, 'phase': 'build', 'base_sha': head, 'dependencies': {}, 'sha256': d.digest(b'fictional')}, content=base64.b64encode(b'fictional').decode())
                c = d.Client(self.cfg)
                directory = c.local / 'local-runs' / mode
                release = self.path / 'release-watchdog'
                release.unlink(missing_ok=True)
                supervisor = os.fork()
                if supervisor == 0:
                    try:
                        os.chdir(scope)
                        real_put = d.put
                        def put(path, value, **kw):
                            if mode == 'publication-gap' and Path(path).name == 'request.json' and 'outbox' in Path(path).parts:
                                until = d.clock() + 15
                                while not release.exists() and d.clock() < until:
                                    time.sleep(.01)
                            return real_put(path, value, **kw)
                        d.put = put
                        d.supervise(c, argparse.Namespace(chunk=chunk, attempt=attempt, lease=receipt['lease'], phase='build', run_id=mode, brief=mode, admission=None, seat='fixture', company='fixture', argv=['python3', '-c', 'import time; time.sleep(60)']))
                        os._exit(0)
                    except BaseException:
                        os._exit(1)
                try:
                    until = d.clock() + 10
                    while not (directory / 'identity.json').exists() and d.clock() < until:
                        time.sleep(.01)
                    self.assertTrue((directory / 'identity.json').exists())
                finally:
                    if mode == 'blocked' and (directory / 'identity.json').exists():
                        os.kill(supervisor, signal.SIGSTOP)
                    else:
                        os.kill(supervisor, signal.SIGKILL)
                        os.waitpid(supervisor, 0)
                until = d.clock() + 10
                while mode != 'blocked' and not (directory / 'exit.json').exists() and d.clock() < until:
                    time.sleep(.01)
                if mode != 'blocked':
                    self.assertTrue(d.load(directory / 'exit.json')['group_empty'])
                else:
                    self.assertFalse((directory / 'exit.json').exists())
                self.assertFalse(d.load(self.a.coord / 'runs' / (mode + '.json'))['exited'])
                if mode not in {'publication-gap', 'blocked'}:
                    while not any(d.load(p).get('run_id') == mode for p in (c.local / 'outbox').glob('*/request.json')) and d.clock() < until:
                        time.sleep(.01)
                else:
                    self.assertFalse(any(d.load(p).get('run_id') == mode for p in (c.local / 'outbox').glob('*/request.json')))
                switch = self.failing_sstate() if mode == 'offline' else None
                config = self.path / 'config.json'
                d.put(config, self.cfg)
                request_id = uid()
                cmd = ['python3', d.__file__, '--config', str(config), '--json', 'stop', chunk, '--attempt', attempt, '--reason', 'synthetic local stop', '--request-id', request_id]
                try:
                    result = subprocess.run(cmd, capture_output=True, text=True, timeout=15)
                    self.assertEqual(result.returncode, 4 if switch else 0, result.stdout + result.stderr)
                    if mode == 'blocked':
                        self.assertEqual(d.load(directory / 'exit.json')['reason'], 'explicit-stop')
                    exit_request = d.load(directory / 'exit-request.json')
                    if switch:
                        self.assertTrue((c.local / 'outbox' / exit_request['request_id'] / 'request.json').exists())
                        self.assertTrue((c.local / 'outbox' / request_id / 'request.json').exists())
                        self.assertFalse(d.load(self.a.attempt_path(attempt))['stopped'])
                        switch.unlink()
                        self.assertTrue(c.sync()['synced'])
                    self.assertTrue(d.load(self.a.coord / 'runs' / (mode + '.json'))['exited'])
                    self.assertTrue(d.load(self.a.attempt_path(attempt))['stopped'])
                    self.assertFalse(d.load(self.a.slot_path(attempt))['active'])
                    self.assertIsNone(self.a.ss('chunk', 'show', chunk)['lease'])
                    # Replaying the durable exit UUID is identical, including after stop.
                    self.assertEqual(c.rpc(exit_request), c.rpc(exit_request))
                finally:
                    release.touch()
                    if mode == 'blocked':
                        os.kill(supervisor, signal.SIGCONT)
                        until = d.clock() + 10
                        while d.clock() < until:
                            pid, status = os.waitpid(supervisor, os.WNOHANG)
                            if pid:
                                self.assertEqual(os.waitstatus_to_exitcode(status), 0)
                                break
                            time.sleep(.02)
                        else:
                            os.kill(supervisor, signal.SIGKILL)
                            os.waitpid(supervisor, 0)
                            self.fail('resumed supervisor did not exit')
                # Let the watchdog publish its remaining intents before scratch cleanup.
                until = d.clock() + 5
                while not any(d.load(p).get('attempt') == attempt and d.load(p).get('op') == 'stop' for p in (c.local / 'outbox').glob('*/request.json')) and d.clock() < until:
                    time.sleep(.01)
                self.assertTrue(c.sync()['synced'])
                self.assertTrue(c.sync()['synced'])

    def test_stop_rejection_receipt_cleanup_and_uncertain_retention(self):
        from unittest.mock import patch
        self.cfg['ttl'] = 120
        q, claim = self.claim()
        client = d.Client(self.cfg)
        evidence = dict(kind='group-empty', verified=True, host='vm1',
                        attempt=q['attempt'], observed_at=d.utc(), detail='fixture')
        request = dict(op='stop', chunk='x', attempt=q['attempt'], reason='fixture',
                       evidence=evidence, request_id=uid())
        # A registered, unexited worker makes this an authoritative terminal exit 5.
        d.put(self.a.coord / 'runs' / 'pending.json', dict(attempt=q['attempt'], host='vm1', exited=False))
        for via_sync in (False, True):
            request['request_id'] = uid()
            path = client.pending(request)
            if via_sync:
                result = client.sync()
                self.assertFalse(result['synced'])
                self.assertEqual(result['outbox_errors'][0]['exit'], 5)
            else:
                with self.assertRaises(d.Error) as caught:
                    client.deliver(request)
                self.assertEqual(caught.exception.code, 5)
            self.assertFalse(path.exists())
            receipt = d.load(path.with_name('receipt.json'))
            self.assertEqual(receipt['request'], dict(request, host='vm1'))
            self.assertEqual(receipt['response']['request_state'], 'rejected')
            self.assertEqual(receipt['response'], self.a.handle(receipt['request']))
            self.assertTrue(client.sync()['synced'])
        # Exit codes alone and even a marker for another payload are not proof.
        for error in (d.Error('transport', 4), d.Error('incomplete request', 5),
                      d.Error('unknown rejection', 1),
                      d.Error('wrong receipt', 5, receipt=receipt['response'])):
            request['request_id'] = uid()
            with patch.object(client, 'send', side_effect=error):
                self.assertTrue(client.deferred(request)['retained_in_outbox'])
            path = client.local / 'outbox' / request['request_id'] / 'request.json'
            self.assertTrue(path.exists())
            self.assertFalse(path.with_name('receipt.json').exists())
        # No rejected stop releases the lease or changes canonical run/attempt state.
        self.assertFalse(d.load(self.a.attempt_path(q['attempt']))['stopped'])
        self.assertEqual(self.a.ss('chunk', 'show', 'x')['lease']['id'], claim['lease'])

    def test_stop_rejection_transport_preserves_detail(self):
        from unittest.mock import patch
        client = d.Client(dict(self.cfg, host='lab', known_hosts='/tmp/fictional-known-hosts', destination='fictional'))
        request = dict(op='stop', request_id=uid(), chunk='x')
        wire = dict(request, host='lab')
        response = dict(error='rejected', exit=5, detail={'sstate': 'original detail'},
                        request_state='rejected', request_id=request['request_id'],
                        request_digest=d.digest(d.data(wire)))
        result = subprocess.CompletedProcess([], 5, stdout=json.dumps(response), stderr='')
        with patch.object(d, 'process', return_value=result):
            with self.assertRaises(d.Error) as caught:
                client.deliver(request)
        self.assertEqual(caught.exception.detail, response['detail'])
        path = client.local / 'outbox' / request['request_id']
        self.assertFalse((path / 'request.json').exists())
        self.assertEqual(d.load(path / 'receipt.json')['response'], response)

    def test_local_stop_blank_reason_has_no_effects(self):
        from unittest.mock import patch
        config = self.path / 'blank-config.json'
        d.put(config, self.cfg)
        # Any traversal of local runs or delivery is already too late.
        for reason in ('', '   ', '\t\n'):
            argv = ['dsa-state', '--config', str(config), 'stop', 'x',
                    '--attempt', uid(), '--reason', reason]
            with patch.object(d.sys, 'argv', argv), patch.object(Path, 'glob', side_effect=AssertionError('local process inspection')), patch.object(d.Client, 'pending', side_effect=AssertionError('persisted intent')), patch.object(d.Client, 'rpc', side_effect=AssertionError('RPC')):
                self.assertEqual(d.main(), 2)
        self.assertFalse(Path(self.cfg['local_root']).exists())

    def failing_sstate(self, mode='before', code=4):
        # Real subprocess boundary: fail the note CLI before/after its transaction.
        switch = self.path / 'fail-note'
        switch.write_text(mode)
        shim = self.path / 'sstate-fault'
        shim.write_text('#!/usr/bin/env python3\nimport pathlib,subprocess,sys\n'
                        + 'flag=pathlib.Path(' + repr(str(switch)) + ')\n'
                        + 'fail=sys.argv[1]=="note" and flag.exists()\n'
                        + 'if fail and flag.read_text()=="before":\n print("{}")\n sys.exit(' + str(code) + ')\n'
                        + 'r=subprocess.run([' + repr(SSTATE) + ']+sys.argv[1:])\n'
                        + 'sys.exit(' + str(code) + ' if fail else r.returncode)\n')
        shim.chmod(0o755)
        self.cfg['sstate'] = str(shim)
        return switch

    def begin_fixture(self):
        self.cfg['ttl'] = 120
        q, receipt = self.claim()
        self.q('brief-put', id='begin', manifest={'chunk': 'x', 'phase': 'build', 'base_sha': SHA, 'sha256': d.digest(b'brief'), 'dependencies': {}}, content=base64.b64encode(b'brief').decode())
        return dict(op='run-begin', host='vm1', request_id=uid(), chunk='x', attempt=q['attempt'], lease=receipt['lease'], phase='build', run_id='begin', brief='begin', base_sha=SHA, scope=q['scope'], branch='work/' + q['attempt'][:8])

    def test_arbitration_clock_empty_stopped_and_future_fault(self):
        stamp = self.a.coord / 'clock.json'
        def reboot():
            old = d.load(stamp); old['boot_id'] = uid(); d.put(stamp, old)
        reboot()
        with self.assertRaises(d.Error):
            self.claim()
        request = dict(op='reconcile-clock', host='vm1', request_id=uid(), reason='scratch reboot, no workers')
        with self.assertRaises(d.Error):
            self.a.handle(dict(request, host='lab'))
        result = self.a.handle(request)
        self.assertTrue(result['reconciled'])
        self.assertFalse(self.a.clock_changed())
        q, _ = self.claim()
        reboot()
        with self.assertRaises(d.Error):
            self.q('reconcile-clock', reason='active attempt cannot be blessed')
        self.assertEqual(self.a.handle(request), result)
        self.assertTrue(self.a.clock_changed())
        self.stop(q)
        self.assertTrue(self.a.clock_changed())
        self.q('reconcile-clock', reason='only stopped historical attempts')
        self.assertFalse(self.a.clock_changed())
        self.claim()

    def test_arbitration_clock_uncertain_and_interrupted(self):
        switch = self.failing_sstate()
        note = dict(op='note', host='vm1', request_id=uid(), chunk='x', text='pending')
        with self.assertRaises(d.Error):
            self.a.handle(note)
        with self.assertRaises(d.Error):
            self.q('reconcile-clock', reason='pending transaction')
        switch.unlink()
        self.a.handle(note)
        request = dict(op='reconcile-clock', host='vm1', request_id=uid(), reason='empty scratch')
        switch.write_text('before')
        with self.assertRaises(d.Error):
            self.a.handle(request)
        journal = d.load(self.a.coord / 'requests' / (request['request_id'] + '.json'))
        # Simulate a second clock epoch after the saved reconciliation snapshot.
        from unittest.mock import patch
        switch.unlink()
        with patch.object(d.time, 'time', return_value=journal['clock_stamp']['wall'] + 3600):
            self.assertTrue(self.a.handle(request)['reconciled'])
            self.assertTrue(self.a.clock_changed())
            with self.assertRaises(d.Error):
                self.claim()

    def test_arbitration_transient_notes_exact_replay(self):
        for mode in ['before', 'after']:
            with self.subTest(mode=mode):
                switch = self.failing_sstate(mode)
                request = dict(op='note', host='vm1', request_id=uid(), chunk='x', text='retry-' + mode)
                with self.assertRaises(d.Error):
                    self.a.handle(request)
                self.assertTrue((self.a.coord / 'requests' / (request['request_id'] + '.json')).exists())
                # Same actor/text on a different chunk, and a different text on x,
                # must not satisfy this request's lost-response audit match.
                real = d.Authority(dict(self.cfg, sstate=SSTATE))
                text = 'vm1: ' + request['text'] + ' [request ' + request['request_id'] + ']'
                real.ss('note', '--chunk', 'y', text, actor='vm1')
                real.ss('note', '--chunk', 'x', 'unrelated', actor='vm1')
                switch.unlink()
                self.a.handle(request)
                self.a.handle(request)
                events = self.a.ss('events', '--limit', '0')
                self.assertEqual(len([e for e in events if e['type'] == 'note' and e['chunk'] == 'x' and e['payload']['text'] == text]), 1)

    def test_arbitration_file_effects_survive_note_failure(self):
        request = self.begin_fixture()
        switch = self.failing_sstate(code=1)
        with self.assertRaises(d.Error):
            self.a.handle(request)
        self.assertFalse(d.load(self.a.coord / 'runs' / 'begin.json')['exited'])
        journal = self.a.coord / 'requests' / (request['request_id'] + '.json')
        self.assertTrue(d.load(journal)['file_effects'])
        switch.unlink()
        self.assertTrue(self.a.handle(request)['authorized'])
        # Prepare actual incoming files, then fail the note after atomic promotion.
        upload_id = uid()
        incoming = self.a.root / 'incoming' / 'vm1' / upload_id
        incoming.mkdir(parents=True)
        for name in d.REQUIRED:
            (incoming / name).write_text('fixture')
        d.put(incoming / 'run.json', dict(attempt=request['attempt'], run_id='begin', host='vm1', chunk='x'))
        manifest = {'schema': 1, 'files': {p.name: {'bytes': p.stat().st_size, 'sha256': d.digest(p.read_bytes())} for p in incoming.iterdir()}}
        upload = dict(op='upload', host='vm1', request_id=uid(), chunk='x', attempt=request['attempt'], run_id='begin', upload_id=upload_id, manifest=manifest)
        switch.write_text('before')
        with self.assertRaises(d.Error):
            self.a.handle(upload)
        final = self.a.root / 'runs' / 'vm1' / request['attempt'] / 'begin' / 'final'
        self.assertTrue(final.exists())
        self.assertFalse(incoming.exists())
        self.assertTrue((self.a.coord / 'requests' / (upload['request_id'] + '.json')).exists())
        switch.unlink()
        self.assertTrue(self.a.handle(upload)['promoted'])
        self.a.handle(upload)
        events = self.a.ss('events', '--limit', '0')
        for rid in [request['request_id'], upload['request_id']]:
            self.assertEqual(len([e for e in events if e['type'] == 'note' and rid in e['payload']['text']]), 1)

    def test_arbitration_run_begin_expiry_stays_fenced(self):
        request = self.begin_fixture()
        switch = self.failing_sstate()
        with self.assertRaises(d.Error):
            self.a.handle(request)
        switch.unlink()
        self.a.ss('release', 'x', actor='vm1-' + request['attempt'])
        with self.assertRaises(d.Error):
            self.a.handle(request)
        self.assertTrue((self.a.coord / 'requests' / (request['request_id'] + '.json')).exists())
        self.claim('y')
        with self.assertRaises(d.Error):
            self.q('reconcile-clock', reason='uncertain worker registration')

    def test_arbitration_first_pipe_epipe(self):
        directory = self.path / 'broken-pipe'; directory.mkdir()
        rc, wc = os.pipe(); rr, wr = os.pipe()
        os.close(rr)
        pid = os.fork()
        if pid == 0:
            os.close(wc)
            d.guardian(rc, wr, ['sleep', '60'], self.path, directory, d.clock() + 2)
            os._exit(0)
        os.close(rc); os.close(wr); os.close(wc)
        _, status = os.waitpid(pid, 0)
        self.assertEqual(os.waitstatus_to_exitcode(status), 0)
        ex = d.load(directory / 'exit.json')
        self.assertEqual(ex['reason'], 'supervisor-died')
        self.assertTrue(ex['group_empty'])

    def test_arbitration_claim_does_not_hash_artifacts(self):
        from unittest.mock import patch
        with patch.object(self.a, 'doctor', side_effect=AssertionError('claim ran doctor')), patch.object(self.a, 'validate_final', side_effect=AssertionError('claim hashed artifacts')):
            self.claim()

    def test_arbitration_lead_note_requires_own_audit(self):
        switch = self.failing_sstate()
        request = dict(op='admit', host='vm1', request_id=uid(), chunk='x', phase='build', target_host='vm1', deps={})
        with self.assertRaises(d.Error):
            self.a.handle(request)
        real = d.Authority(dict(self.cfg, sstate=SSTATE))
        real.ss('note', '--chunk', 'y', 'admission ' + request['request_id'])
        real.ss('note', '--chunk', 'x', 'unrelated admission')
        switch.unlink()
        self.assertEqual(self.a.handle(request)['id'], request['request_id'])
        events = self.a.ss('events', '--limit', '0')
        self.assertEqual(len([e for e in events if e['type'] == 'note' and e['actor'] == 'lead' and e['chunk'] == 'x' and e['payload']['text'] == 'admission ' + request['request_id']]), 1)

    def test_arbitration_outbox_failed_exit_keeps_stop_pending(self):
        self.cfg['ttl'] = 120
        q, receipt = self.claim()
        d.put(self.a.coord / 'runs' / 'outbox-run.json', dict(attempt=q['attempt'], host='vm1', run_id='outbox-run', exited=False))
        evidence = {'kind': 'group-empty', 'verified': True, 'attempt': q['attempt'], 'host': 'vm1', 'observed_at': d.utc(), 'detail': 'fixture verified stop'}
        common = dict(chunk='x', attempt=q['attempt'], lease=receipt['lease'])
        stop = dict(op='stop', **common, reason='offline fixture', evidence=evidence, request_id='00000000-0000-0000-0000-000000000001')
        exited = dict(op='run-exit', **common, run_id='outbox-run', group_empty=True, evidence=evidence, request_id='ffffffff-ffff-ffff-ffff-ffffffffffff')
        switch = self.failing_sstate()
        client = d.Client(self.cfg)
        for record in [stop, exited]:
            d.put(client.local / 'outbox' / record['request_id'] / 'request.json', record)
        self.assertFalse(client.sync()['synced'])
        self.assertFalse((self.a.coord / 'receipts' / (stop['request_id'] + '.json')).exists())
        self.assertFalse(d.load(self.a.attempt_path(q['attempt']))['stopped'])
        switch.unlink()
        self.assertTrue(client.sync()['synced'])
        self.assertTrue(client.sync()['synced'])
        self.assertFalse(list((client.local / 'outbox').glob('*/request.json')))
        self.assertTrue(d.load(self.a.attempt_path(q['attempt']))['stopped'])

if __name__ == '__main__':
    unittest.main()
