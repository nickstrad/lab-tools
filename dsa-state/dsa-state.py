#!/usr/bin/env python3
"""Single-authority, lease-fenced DSA coordination. Python standard library only."""
import argparse
import base64
import contextlib
import datetime as dt
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import select
import shlex
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import time
import uuid

VERSION = '1'
PIN = 'cc66134584108f800717aa3cb337b3642508e5a2'
SLUG = re.compile(r'[a-z0-9][a-z0-9._-]{0,63}\Z', re.ASCII)
SHA = re.compile(r'[0-9a-f]{40}\Z', re.ASCII)
FILES = {'brief.md', 'launch.sh', 'run.json', 'run.log', 'result.md', 'exit.json', 'gates.json', 'review.json'}
REQUIRED = FILES - {'review.json'}
LEAD = {'init', 'brief-put', 'admit', 'decide', 'recover', 'export'}
READS = {'status', 'events', 'queue', 'brief-get', 'doctor'}

class Error(Exception):
    def __init__(self, message, code=1, detail=None):
        super().__init__(message)
        self.code, self.detail = code, detail

def require(ok, message, code=1):
    if not ok:
        raise Error(message, code)

def utc():
    return dt.datetime.now(dt.timezone.utc).isoformat().replace('+00:00', 'Z')

def clock():
    return time.clock_gettime(time.CLOCK_BOOTTIME)

def data(obj):
    return (json.dumps(obj, sort_keys=True, separators=(',', ':'), ensure_ascii=True) + '\n').encode()

def digest(b):
    return hashlib.sha256(b).hexdigest()

def load(path):
    return json.loads(Path(path).read_bytes())

def slug(s):
    require(isinstance(s, str) and SLUG.fullmatch(s), 'invalid ASCII identifier')
    require(s not in {'.', '..'}, 'invalid identifier')
    return s

def ident(s):
    require(isinstance(s, str) and str(uuid.UUID(s)) == s, 'expected canonical UUID')
    return s

def sha(s):
    require(isinstance(s, str) and SHA.fullmatch(s), 'expected full commit SHA')
    return s

def host(s):
    require(s in {'lab', 'vm1'}, 'host must be lab or vm1')
    return s

def safe(path):
    p = Path(path).absolute()
    for parent in [p, *p.parents]:
        require(not parent.is_symlink(), 'symlink path refused: ' + str(parent))
    return p

def replace(path, content, immutable=False):
    """Only durable file replacement helper; caller holds authority lock where shared."""
    path = safe(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    if immutable and path.exists():
        require(path.is_file() and path.read_bytes() == content, 'changed immutable record: ' + str(path), 3)
        return
    fd, temp = tempfile.mkstemp(prefix='.write-', dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as f:
            f.write(content)
            f.flush()
            os.fsync(f.fileno())
        os.replace(temp, path)
        dfd = os.open(path.parent, os.O_DIRECTORY)
        try:
            os.fsync(dfd)
        finally:
            os.close(dfd)
    finally:
        if os.path.exists(temp):
            os.unlink(temp)

def put(path, obj, immutable=False):
    replace(path, data(obj), immutable)

def process(argv, **kw):
    try:
        return subprocess.run(argv, capture_output=True, timeout=kw.pop('timeout', 25), **kw)
    except (OSError, subprocess.TimeoutExpired) as e:
        raise Error(str(e), 4) from e

def git(path, *args):
    r = process(['git', '-C', str(path), *args])
    require(r.returncode == 0, 'git inspection failed: ' + r.stderr.decode(errors='replace'))
    return r.stdout.decode().strip()

class Authority:
    def __init__(self, cfg):
        self.cfg = cfg
        self.root = safe(cfg['root'])
        self.coord = self.root / 'coord'
        self.current = None
        self.index = 0

    @contextlib.contextmanager
    def lock(self):
        self.coord.mkdir(parents=True, exist_ok=True)
        with open(safe(self.coord / 'operations.lock'), 'a') as f:
            until = clock() + 20
            while True:
                try:
                    fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    break
                except BlockingIOError:
                    require(clock() < until, 'authority operation lock timeout', 4)
                    time.sleep(.05)
            yield

    def ss(self, *args, actor='lead'):
        env = dict(os.environ, SSTATE_DIR=str(self.coord), SSTATE_PLAN=self.cfg.get('plan', 'dsa-ch456'), SSTATE_ACTOR=actor)
        if args[0] in {'events', 'init', 'plan'}:
            env.pop('SSTATE_PLAN', None)
        n = 2 if args[0] in {'plan', 'chunk'} else 1
        r = process([self.cfg.get('sstate', '/root/.local/bin/sstate'), *args[:n], '--json', *args[n:]], env=env)
        try:
            obj = json.loads(r.stdout)
        except ValueError:
            raise Error('sstate returned invalid JSON', r.returncode or 1, r.stderr.decode(errors='replace'))
        if r.returncode:
            raise Error('sstate failed', r.returncode, obj)
        return obj

    def watermark(self):
        if not (self.coord / 'state.db').exists():
            return 0
        events = self.ss('events', '--limit', '1')
        return events[-1]['id'] if events else 0

    def checkpoint(self, label):
        # Explicit fault injection for synthetic crash acceptance, never config defaults.
        if self.cfg.get('test_fault') == label:
            os._exit(86)

    def effect(self, argv, actor='lead'):
        """Journal each external transaction, inspect its event before retrying a lost response."""
        i = self.index
        self.index += 1
        j = self.current
        if len(j['steps']) <= i:
            j['steps'].append({'argv': list(argv), 'actor': actor, 'before': self.watermark() if argv[0] != 'init' else 0})
            self.save()
        step = j['steps'][i]
        require(step['argv'] == list(argv) and step['actor'] == actor, 'journal replay diverged; inspect request ' + j['id'], 5)
        if 'result' in step:
            return step['result']
        events = self.ss('events', '--after', str(step['before']), '--limit', '0') if (self.coord / 'state.db').exists() else []
        matched = [e for e in events if e['actor'] == actor]
        if matched:
            # Lock prevents interleaving; an unfinished step is the only possible writer.
            command = argv[0]
            if command == 'claim':
                c = self.ss('chunk', 'show', argv[-1])
                leases = [x for x in c['leases'] if x['holder'] == actor and x['released_at'] is None]
                require(len(leases) == 1, 'cannot reconcile claim; inspect request ' + j['id'], 5)
                result = {'lease': leases[0], 'chunk': c, 'recovered': True}
            elif command == 'heartbeat':
                result = self.ss('chunk', 'show', argv[-1])['lease']
            elif command == 'note':
                result = matched[-1]
            elif command in {'release', 'review', 'start', 'complete'}:
                result = self.ss('chunk', 'show', argv[-1])
            elif command == 'plan':
                result = next(p for p in self.ss('plan', 'list') if p['slug'] == argv[-1])
            elif command == 'chunk':
                result = self.ss('chunk', 'show', argv[-1])
            else:
                raise Error('uncertain transaction; inspect request ' + j['id'], 5)
        else:
            try:
                result = self.ss(*argv, actor=actor)
            except Error as e:
                step['error'] = {'error': str(e), 'exit': e.code, 'detail': e.detail}
                self.save()
                raise
        self.checkpoint('sstate-' + str(i))
        step['result'] = result
        self.save()
        return result

    def save(self):
        put(self.coord / 'requests' / (self.current['id'] + '.json'), self.current)

    def record(self, path, obj):
        put(path, obj, immutable=True)
        self.checkpoint('file-' + path.name)

    def attempt_path(self, a):
        return self.coord / 'attempts' / (ident(a) + '.json')

    def attempt(self, q, live=True):
        a = load(self.attempt_path(q['attempt']))
        require(a['chunk'] == q['chunk'] and (a['host'] == q['host'] or (q['op'] == 'recover' and q['host'] == 'vm1')), 'attempt scope/host conflict', 3)
        if 'lease' in q:
            require(str(a['lease']) == str(q['lease']), 'stale expected lease', 3)
        if live:
            lease = self.ss('chunk', 'show', q['chunk'])['lease']
            require(lease and lease['live'] and lease['id'] == a['lease'] and lease['holder'] == a['actor'], 'stale or expired attempt', 3)
        return a

    def active(self):
        return [load(p) for p in (self.coord / 'attempts').glob('*.json')]

    def slot_path(self, a):
        return self.coord / 'slots' / (ident(a) + '.json')

    def note(self, q, text, actor='lead'):
        args = ['note']
        if q.get('chunk'):
            args += ['--chunk', slug(q['chunk'])]
        return self.effect(args + [text], actor)

    def queue_entries(self):
        entries = []
        for p in sorted((self.root / 'queue').glob('*/*/request.json')):
            decision = p.with_name('decision.json')
            entries.append({'request': load(p), 'decision': load(decision) if decision.exists() else {'revision': 0, 'state': 'pending'}})
        return entries

    def reserved(self, chunk):
        return any(e['request']['chunk'] == chunk and e['decision']['state'] != 'rejected' for e in self.queue_entries())

    def handle(self, q):
        require(q['host'] in {'lab', 'vm1'}, 'unknown host')
        op = q['op']
        require(op not in LEAD or q['host'] == 'vm1', 'lead operation refused from lab', 3)
        if q.get('chunk'):
            slug(q['chunk'])
        with self.lock():
            if op == 'doctor':
                return self.doctor()
            # Reconcile incomplete requests before any subsequent access or mutation.
            for path in sorted((self.coord / 'requests').glob('*.json')):
                j = load(path)
                if j['state'] != 'done':
                    self.current, self.index = j, 0
                    try:
                        self.finish()
                    except Error as e:
                        raise Error('request ' + j['id'] + ' needs recovery: ' + str(e), 5, e.detail)
            if op in READS:
                return self.read(q)
            rid = ident(q['request_id'])
            path = self.coord / 'requests' / (rid + '.json')
            if path.exists():
                j = load(path)
                require(j['request'] == q, 'request UUID reused with different payload', 3)
                if j['state'] == 'done':
                    return j['response']
            else:
                j = {'id': rid, 'request': q, 'state': 'prepared', 'steps': [], 'created_at': utc()}
                put(path, j, immutable=True)
                self.current = j
                self.checkpoint('prepared')
            self.current, self.index = j, 0
            try:
                return self.finish()
            except Error as e:
                # No effects => rejected input is terminal, never blocks unrelated work.
                if not self.current['steps'] or all('error' in s for s in self.current['steps']):
                    self.current.update(state='done', response={'error': str(e), 'exit': e.code, 'detail': e.detail})
                    self.save()
                raise

    def finish(self):
        response = self.mutate(self.current['request'])
        self.current['state'] = 'applied'
        self.current['response'] = response
        self.save()
        self.checkpoint('applied')
        response.update(request_id=self.current['id'], authority_utc=utc(), event_watermark=self.watermark())
        self.current['state'] = 'done'
        self.save()
        self.checkpoint('done')
        return response

    def read(self, q):
        op = q['op']
        if op == 'status':
            return {**self.ss('status'), 'brief_ids': [p.name for p in (self.root / 'briefs').glob('*') if p.is_dir()], 'queue': self.queue_entries(), 'authority_utc': utc(), 'event_watermark': self.watermark(), 'age_seconds': 0}
        if op == 'events':
            return {'events': self.ss('events', '--after', str(int(q.get('after', 0))), '--limit', '0'), 'authority_utc': utc(), 'event_watermark': self.watermark()}
        if op == 'queue':
            return {'entries': self.queue_entries(), 'authority_utc': utc(), 'event_watermark': self.watermark()}
        if op == 'brief-get':
            p = self.root / 'briefs' / slug(q['id'])
            m, b = load(p / 'manifest.json'), (p / 'brief.md').read_bytes()
            require(digest(b) == m['sha256'], 'brief checksum mismatch', 5)
            return {'manifest': m, 'content': base64.b64encode(b).decode()}
        raise Error('unknown read operation', 2)

    def doctor(self):
        issues = []
        for p in (self.coord / 'requests').glob('*.json'):
            j = load(p)
            if j['state'] != 'done':
                issues.append({'request_id': j['id'], 'state': j['state'], 'recovery': 'retry the identical request; inspect steps if reconciliation fails closed'})
        for a in self.active():
            c = self.ss('chunk', 'show', a['chunk'])
            if not a.get('stopped') and (not c['lease'] or not c['lease']['live']):
                issues.append({'attempt': a['attempt'], 'recovery': 'recover with verified stop/poweroff evidence before takeover', 'quarantined': True})
        identity = {'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'wall': time.time(), 'boot': clock()}
        stamp = self.coord / 'clock.json'
        if stamp.exists():
            old = load(stamp)
            if old['boot_id'] != identity['boot_id'] or abs((identity['wall'] - old['wall']) - (identity['boot'] - old['boot'])) > 30:
                issues.append({'recovery': 'reconcile every non-stopped attempt after reboot/clock jump', 'clock_reconciliation': True})
        return {'schema': 1, 'issues': issues, 'authority_utc': utc(), 'event_watermark': self.watermark() if (self.coord / 'state.db').exists() else 0}

    def mutate(self, q):
        op = q['op']
        rid = q['request_id']
        if op == 'init':
            manifest = q['manifest']
            require(not (self.root / 'install.json').exists() or self.current['steps'], 'refusing to overwrite root', 3)
            require(not (self.coord / 'state.db').exists() or self.current['steps'], 'existing state refused', 3)
            require(manifest['plan'] == self.cfg.get('plan', 'dsa-ch456'), 'plan mismatch')
            self.effect(['init'])
            self.effect(['plan', 'create', manifest['plan']])
            for c in manifest['chunks']:
                args = ['chunk', 'add', '--title', c.get('title', slug(c['id']))]
                for dep in c.get('depends_on', []):
                    args += ['--dep', slug(dep)]
                self.effect(args + [slug(c['id'])])
            self.record(self.root / 'plan.json', manifest)
            self.record(self.root / 'install.json', {'schema': 1, 'tool': VERSION, 'sstate_revision': self.cfg['sstate_revision'], 'authority': 'vm1', 'created_request': rid})
            if not (self.coord / 'clock.json').exists():
                put(self.coord / 'clock.json', {'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'wall': time.time(), 'boot': clock()})
            return {'initialized': True}
        require((self.root / 'install.json').exists(), 'authority root is not initialized', 5)
        if op == 'brief-put':
            b = base64.b64decode(q['content'], validate=True)
            m = q['manifest']
            require(m['sha256'] == digest(b), 'brief hash mismatch')
            slug(m['chunk'])
            require(m['phase'] in {'build', 'review', 'repair'}, 'invalid phase')
            sha(m['base_sha'])
            for v in m.get('dependencies', {}).values():
                sha(v)
            p = self.root / 'briefs' / slug(q['id'])
            replace(p / 'brief.md', b, immutable=True)
            self.record(p / 'manifest.json', m)
            self.note(q, 'brief published ' + q['id'] + ' request ' + rid)
            return {'id': q['id'], 'manifest': m}
        if op == 'admit':
            require(q['phase'] in {'build', 'repair'}, 'invalid admission phase')
            host(q['target_host'])
            for k, v in q['deps'].items():
                slug(k)
                sha(v)
            admission = {'id': rid, 'chunk': q['chunk'], 'phase': q['phase'], 'host': q['target_host'], 'dependencies': q['deps']}
            self.record(self.coord / 'admissions' / (rid + '.json'), admission)
            self.note(q, 'admission ' + rid)
            return admission
        if op == 'claim':
            aid = ident(q['attempt'])
            path = self.attempt_path(aid)
            # Replays use the original identity; new request IDs cannot resurrect it.
            if path.exists():
                a = load(path)
                require(a['claim_request'] == rid, 'attempt already used; use a fresh attempt', 3)
                return {'attempt': aid, 'lease': a['lease'], 'actor': a['actor'], 'expires_at': a['expires_at'], 'ttl': self.cfg.get('ttl', 900)}
            require(not self.reserved(q['chunk']), 'reserved for landing', 3)
            require(not any(a['chunk'] == q['chunk'] and not a.get('stopped') for a in self.active()), 'chunk held or quarantined; record stop evidence before takeover', 3)
            require(not any(x.get('clock_reconciliation') for x in self.doctor()['issues']), 'clock/reboot reconciliation required', 5)
            admission = load(self.coord / 'admissions' / (ident(q['admission']) + '.json'))
            require(admission['chunk'] == q['chunk'] and admission['host'] == q['host'], 'admission mismatch', 3)
            used = self.coord / 'consumed' / (q['admission'] + '.json')
            require(not used.exists() or load(used)['attempt'] == aid, 'admission already consumed', 3)
            slots = [load(p) for p in (self.coord / 'slots').glob('*.json')]
            require(sum(s['active'] for s in slots if s['attempt'] != aid) < min(3, self.cfg.get('slot_cap', 3)), 'global build/repair budget exhausted', 3)
            require(Path(q['scope']).is_absolute(), 'absolute worktree scope required')
            actor = q['host'] + '-' + aid
            result = self.effect(['claim', '--ttl', str(self.cfg.get('ttl', 900)) + 's', '--scope', q['scope'], q['chunk']], actor)
            l = result['lease']
            a = {'attempt': aid, 'chunk': q['chunk'], 'host': q['host'], 'scope': q['scope'], 'actor': actor, 'lease': l['id'], 'expires_at': l['expires_at'], 'claim_request': rid, 'admission': admission, 'stopped': False}
            self.record(used, {'attempt': aid})
            self.record(self.slot_path(aid), {'attempt': aid, 'active': True, 'phase': admission['phase']})
            self.record(path, a)
            return {'attempt': aid, 'lease': l['id'], 'actor': actor, 'expires_at': l['expires_at'], 'ttl': self.cfg.get('ttl', 900)}
        if op == 'heartbeat':
            a = self.attempt(q)
            l = self.effect(['heartbeat', '--ttl', str(self.cfg.get('ttl', 900)) + 's', q['chunk']], a['actor'])
            return {'attempt': a['attempt'], 'lease': l['id'], 'expires_at': l['expires_at'], 'ttl': self.cfg.get('ttl', 900)}
        if op == 'note':
            require(len(q['text']) <= 8000, 'note too long')
            return {'event': self.note(q, q['host'] + ': ' + q['text'] + ' [request ' + rid + ']', q['host'])}
        if op == 'run-begin':
            a = self.attempt(q)
            require(q['scope'] == a['scope'] and a['attempt'][:8] in q['branch'], 'worktree/branch scope mismatch', 3)
            require(q['phase'] in {'build', 'repair', 'review'}, 'invalid phase')
            brief = self.read({'op': 'brief-get', 'id': q['brief']})['manifest']
            require(brief['chunk'] == q['chunk'] and brief['phase'] == q['phase'], 'brief binding mismatch')
            require(brief['base_sha'] == q['base_sha'] and brief.get('dependencies', {}) == a['admission']['dependencies'], 'base/dependency binding mismatch', 5)
            existing = [load(p) for p in (self.coord / 'runs').glob('*.json')]
            require(not any(r['attempt'] == q['attempt'] and not r.get('exited') and r['run_id'] != q['run_id'] for r in existing), 'attempt already has active worker', 3)
            slot = load(self.slot_path(q['attempt']))
            if q['phase'] != 'review':
                if not slot['active']:
                    admission = load(self.coord / 'admissions' / (ident(q.get('admission', '')) + '.json'))
                    require(admission['chunk'] == q['chunk'] and admission['host'] == q['host'] and admission['phase'] == q['phase'], 'fresh repair admission required', 3)
                    used = self.coord / 'consumed' / (admission['id'] + '.json')
                    require(not used.exists() or load(used)['request'] == rid, 'admission already used', 3)
                    require(sum(load(p)['active'] for p in (self.coord / 'slots').glob('*.json')) < min(3, self.cfg.get('slot_cap', 3)), 'global budget exhausted', 3)
                    self.record(used, {'request': rid})
                    put(self.slot_path(q['attempt']), {'attempt': q['attempt'], 'active': True, 'phase': q['phase']})
                else:
                    require(slot['phase'] == q['phase'], 'admission phase mismatch', 3)
            else:
                require(not slot['active'], 'build/repair must exit before review', 3)
            self.record(self.coord / 'runs' / (slug(q['run_id']) + '.json'), {**q, 'exited': False})
            self.note(q, 'run started ' + q['run_id'] + ' request ' + rid, a['actor'])
            return {'authorized': True, 'ttl': self.cfg.get('ttl', 900)}
        if op == 'run-exit':
            a = self.attempt(q, live=False)
            p = self.coord / 'runs' / (slug(q['run_id']) + '.json')
            run = load(p)
            require(run['attempt'] == q['attempt'] and q['group_empty'] is True, 'verified empty group required', 5)
            run.update(exited=True, exit_evidence=q['evidence'])
            put(p, run)
            put(self.slot_path(a['attempt']), {'attempt': a['attempt'], 'active': False})
            self.note(q, 'group stopped ' + q['run_id'] + ' request ' + rid, a['actor'])
            return {'stopped': True}
        if op in {'stop', 'recover'}:
            a = self.attempt(q, live=False)
            if op == 'recover':
                require(q['host'] == 'vm1', 'lead only', 3)
            evidence = q['evidence']
            require(evidence.get('verified') is True and evidence.get('kind') in {'group-empty', 'host-powered-off'}, 'verified group-empty or host-powered-off evidence required', 5)
            require(evidence.get('attempt') == a['attempt'] and evidence.get('host') == a['host'] and evidence.get('observed_at') and evidence.get('detail'), 'stop evidence binding incomplete', 5)
            require(q['reason'].strip(), 'reason required')
            self.note(q, op + ' ' + json.dumps(evidence, sort_keys=True) + ' reason ' + q['reason'] + ' request ' + rid)
            a.update(stopped=True, stop_evidence=evidence)
            put(self.attempt_path(a['attempt']), a)
            put(self.slot_path(a['attempt']), {'attempt': a['attempt'], 'active': False})
            if op == 'stop':
                l = self.ss('chunk', 'show', q['chunk'])['lease']
                if l and l['id'] == a['lease'] and l['released_at'] is None:
                    self.effect(['release', '--message', q['reason'], q['chunk']], a['actor'])
            # Recovery does not impersonate the old holder. Expiry must precede takeover.
            if op == 'recover' and all(x.get('stopped') for x in self.active()):
                put(self.coord / 'clock.json', {'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'wall': time.time(), 'boot': clock()})
            return {'stopped': True, 'attempt': a['attempt']}
        if op == 'snapshot':
            a = self.attempt(q, live=False)
            run = load(self.coord / 'runs' / (slug(q['run_id']) + '.json'))
            require(run['attempt'] == a['attempt'], 'run binding mismatch')
            require(isinstance(q['seq'], int) and q['seq'] >= 0, 'invalid snapshot sequence')
            p = self.root / 'runs' / a['host'] / a['attempt'] / q['run_id'] / 'snapshots' / str(q['seq'])
            require(len(q.get('tail', '').encode()) <= 65536, 'tail too large')
            self.record(p / 'status.json', q['status'])
            replace(p / 'tail.txt', q.get('tail', '').encode(), immutable=True)
            return {'seq': q['seq'], 'observation_utc': q['status']['observed_at']}
        if op == 'upload-prepare':
            p = safe(self.root / 'incoming' / host(q['host']) / ident(q['upload_id']))
            p.mkdir(parents=True, exist_ok=True)
            return {'incoming': str(p)}
        if op == 'upload':
            return self.upload(q)
        if op == 'enqueue':
            qp = self.root / 'queue' / q['chunk'] / ident(q['attempt']) / 'request.json'
            replay = qp.exists() and self.current['steps']
            a = self.attempt(q, live=not replay)
            r = q['request']
            for k in ['chunk', 'attempt', 'lease']:
                require(str(r[k]) == str(q[k]), 'queue identity mismatch', 5)
            require(r['host'] == a['host'] and r['actor'] == a['actor'], 'queue actor/host mismatch', 5)
            sha(r['head_sha']); sha(r['base_sha'])
            require(r['dependencies'] == a['admission']['dependencies'], 'dependency SHA mismatch', 5)
            require(r['schema'] == 1, 'queue schema mismatch', 5)
            brief = self.read({'op': 'brief-get', 'id': r['brief_id']})['manifest']
            require(brief['sha256'] == r['brief_sha256'] and brief['base_sha'] == r['base_sha'], 'queue brief mismatch', 5)
            repo = self.cfg.get('repository')
            require(repo and git(repo, 'rev-parse', '--verify', 'refs/heads/' + r['branch']) == r['head_sha'], 'branch tip mismatch or repository missing', 5)
            require(a['attempt'][:8] in r['branch'], 'attempt-specific branch required', 5)
            runs = {}
            for item in r['artifacts']:
                p = self.root / 'runs' / host(item['host']) / ident(item['attempt']) / slug(item['run_id']) / 'final'
                m = load(p / 'manifest.json')
                require(digest((p / 'manifest.json').read_bytes()) == item['manifest_sha256'], 'artifact manifest hash mismatch', 5)
                self.validate_final(p, m)
                meta, ex, gates = load(p / 'run.json'), load(p / 'exit.json'), load(p / 'gates.json')
                require(meta['attempt'] == a['attempt'] and meta['head_sha'] == r['head_sha'] and ex['code'] == 0, 'failed/wrong-SHA run evidence', 5)
                require(gates['tested_sha'] == r['head_sha'] and gates['commands'] and all(x['exit_code'] == 0 and x['command'] and x['log'] for x in gates['commands']), 'gates incomplete or failed', 5)
                runs[item['run_id']] = (p, meta)
            reviews = r['reviews']
            require(reviews and r['artifacts'], 'review evidence required', 5)
            for review in reviews:
                require(review['run_id'] in runs, 'review artifact missing', 5)
                p, meta = runs[review['run_id']]
                require(load(p / 'review.json') == review, 'structured review metadata mismatch', 5)
                require(review['reviewed_sha'] == r['head_sha'] and review['verdict'] == 'PASS', 'exact-SHA PASS required; resolve NITS in confirm review', 5)
                builder = r['builder_seat'].lower()
                require((builder == 'opus' and review['seat'].lower() == 'fable') or (builder != 'opus' and review['company'] != r['builder_company']), 'review pairing invalid', 5)
                require(meta['phase'] == 'review', 'review phase metadata invalid', 5)
            p = self.root / 'queue' / q['chunk'] / q['attempt']
            self.record(p / 'request.json', r)
            self.effect(['review', q['chunk']], a['actor'])
            # A recorded queue reservation wins over claims even across a crash here.
            self.effect(['release', '--message', 'reserved for landing ' + rid, q['chunk']], a['actor'])
            put(self.slot_path(a['attempt']), {'attempt': a['attempt'], 'active': False})
            return {'state': 'pending', 'attempt': a['attempt'], 'lease': a['lease']}
        if op == 'decide':
            p = self.root / 'queue' / q['chunk'] / ident(q['attempt'])
            r = load(p / 'request.json')
            dp = p / 'decision.json'
            old = load(dp) if dp.exists() else {'revision': 0, 'state': 'pending'}
            if old.get('request_id') == rid:
                return old
            require(old['revision'] == q['expected_revision'], 'decision revision conflict', 3)
            require(old['state'] != 'landed', 'landed decision is terminal', 3)
            require(q['state'] in {'pending', 'held', 'rejected', 'landed'} and q['reason'].strip(), 'invalid decision')
            if q['state'] == 'rejected':
                require(q.get('next_owner'), 'rejection requires next owner')
            if q['state'] == 'landed':
                sha(q['merge'])
                verification = q['verification']
                require(verification['origin_main_sha'] == q['merge'] and verification['verified_at'] and verification['evidence'], 'origin/main verification evidence required', 5)
                repo = self.cfg['repository']
                require(git(repo, 'rev-parse', 'refs/remotes/origin/main') == q['merge'], 'origin/main observation mismatch', 5)
                result = process(['git', '-C', repo, 'merge-base', '--is-ancestor', r['head_sha'], q['merge']])
                require(result.returncode == 0, 'submitted head is not in merge', 5)
                chunks = {c['slug']: c for c in self.ss('status')['chunks']}
                plan = load(self.root / 'plan.json')
                spec = next(c for c in plan['chunks'] if c['id'] == q['chunk'])
                for dep in set(spec.get('depends_on', []) + spec.get('landing_requires', [])):
                    require(chunks[dep]['status'] == 'done', 'landing dependency not landed: ' + dep, 5)
                actor = 'lead-' + rid
                self.effect(['claim', '--ttl', '15m', q['chunk']], actor)
                self.effect(['complete', '--message', 'landed ' + q['merge'], q['chunk']], actor)
            decision = {**q, 'revision': old['revision'] + 1, 'previous_revision': old['revision'], 'actor': 'lead', 'updated_at': self.current['created_at']}
            self.note(q, 'decision ' + q['state'] + ' revision ' + str(decision['revision']) + ' reason ' + q['reason'] + ' request ' + rid)
            put(dp, decision)
            self.checkpoint('file-decision.json')
            return decision
        if op == 'export':
            return self.export()
        raise Error('unknown operation: ' + op, 2)

    def validate_final(self, directory, m):
        require(m.get('schema') == 1 and isinstance(m.get('files'), dict), 'bad manifest', 5)
        names = set(m['files'])
        require(REQUIRED <= names <= FILES, 'artifact inventory incomplete or unexpected', 5)
        actual = {p.name for p in directory.iterdir()}
        require(actual <= names | {'manifest.json'} and names <= actual, 'unexpected or missing upload path', 5)
        for name, v in m['files'].items():
            p = safe(directory / name)
            require(p.is_file() and stat.S_ISREG(p.stat().st_mode), 'nonregular artifact', 5)
            require(p.stat().st_size <= 64 * 1024 * 1024, 'artifact exceeds 64 MiB limit', 5)
            b = p.read_bytes()
            require(b'DSA_FIXTURE_SECRET_' not in b, 'unsanitized fixture secret marker', 5)
            require(len(b) == v['bytes'] and digest(b) == v['sha256'], 'artifact checksum mismatch: ' + name, 5)
        require((directory / 'result.md').stat().st_size > 0, 'empty result report', 5)

    def upload(self, q):
        a = self.attempt(q, live=False)
        run_id = slug(q['run_id'])
        run = load(self.coord / 'runs' / (run_id + '.json'))
        require(run['attempt'] == a['attempt'], 'upload run mismatch', 5)
        incoming = self.root / 'incoming' / a['host'] / ident(q['upload_id'])
        final = self.root / 'runs' / a['host'] / a['attempt'] / run_id / 'final'
        if final.exists():
            require(load(final / 'manifest.json') == q['manifest'], 'changed duplicate upload', 3)
            self.validate_final(final, q['manifest'])
            return {'promoted': True, 'manifest_sha256': digest((final / 'manifest.json').read_bytes())}
        self.validate_final(incoming, q['manifest'])
        self.record(incoming / 'manifest.json', q['manifest'])
        final.parent.mkdir(parents=True, exist_ok=True)
        os.rename(incoming, final)
        fd = os.open(final.parent, os.O_DIRECTORY)
        os.fsync(fd); os.close(fd)
        self.checkpoint('file-final')
        self.note(q, 'artifacts promoted ' + run_id + ' request ' + q['request_id'], a['actor'])
        return {'promoted': True, 'manifest_sha256': digest((final / 'manifest.json').read_bytes())}

    def export(self):
        generation = str(uuid.uuid4())
        p = self.root / 'exports' / generation
        p.mkdir(parents=True)
        status = self.read({'op': 'status'})
        events = self.ss('events', '--limit', '0')
        replace(p / 'BOARD.md', ('# DSA board\n\nAuthority UTC: ' + status['authority_utc'] + '\nEvent watermark: ' + str(status['event_watermark']) + '\n\n' + '\n'.join(c['slug'] + ': ' + c['status'] + ('; ' + c['lease']['holder'] + '; expires ' + c['lease']['expires_at'] if c['lease'] else '') for c in status['chunks']) + '\n').encode())
        replace(p / 'QUEUE.md', ('# Landing queue\n\nAuthority UTC: ' + utc() + '\n\n' + '\n'.join(e['request']['chunk'] + ': ' + e['decision']['state'] + '; ' + e['request']['head_sha'] for e in self.queue_entries()) + '\n').encode())
        put(p / 'status.json', status)
        put(p / 'events.json', events)
        exports = self.root / 'exports'
        temp = exports / ('.current-' + generation)
        os.symlink(generation, temp)
        os.replace(temp, exports / 'current')
        fd = os.open(exports, os.O_DIRECTORY); os.fsync(fd); os.close(fd)
        return {'generation': generation, 'status': status, 'events': events, 'board': (p / 'BOARD.md').read_text(), 'queue': (p / 'QUEUE.md').read_text()}

class Client:
    def __init__(self, cfg):
        self.cfg = cfg
        self.local = Path(cfg.get('local_root', str(Path.home() / 'runs/dsa-ch456/shared-state')))

    def ssh(self):
        return ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=10', '-o', 'UserKnownHostsFile=' + os.path.expanduser(self.cfg['known_hosts']), self.cfg['destination']]

    def rpc(self, q):
        q = dict(q, host=self.cfg['host'])
        if q['op'] not in READS:
            q.setdefault('request_id', str(uuid.uuid4()))
            put(self.local / 'client-requests' / (q['request_id'] + '.json'), q, immutable=True)
        if self.cfg['host'] == 'vm1':
            result = Authority(self.cfg).handle(q)
        else:
            require(q['op'] not in LEAD, 'lead operation refused from lab', 3)
            # A fixed remote command; all user data is carried on stdin.
            r = process(self.ssh() + ['/root/.local/bin/dsa-state serve-stdio'], input=data(q), timeout=30)
            try:
                envelope = json.loads(r.stdout)
            except ValueError:
                raise Error('authority unavailable; request retained for retry', 4)
            if r.returncode:
                raise Error(envelope.get('error', 'authority unavailable'), envelope.get('exit', 4), envelope.get('detail'))
            result = envelope
        if isinstance(result, dict) and 'error' in result:
            raise Error(result['error'], result['exit'], result.get('detail'))
        return result

    def brief(self, name):
        result = self.rpc({'op': 'brief-get', 'id': name})
        b = base64.b64decode(result['content'], validate=True)
        require(digest(b) == result['manifest']['sha256'], 'transport brief hash mismatch', 5)
        p = self.local / 'cache' / 'briefs' / slug(name)
        replace(p / 'brief.md', b, immutable=True)
        put(p / 'manifest.json', result['manifest'], immutable=True)
        return p, result['manifest']

    def sync(self):
        results = []
        for p in sorted((self.local / 'outbox').glob('*/request.json')):
            q = load(p)
            if q['op'] == 'upload':
                self.transfer(p.parent / 'files', q['manifest'], q['upload_id'])
            results.append(self.rpc(q))
            # Keep an immutable receipt and remove retry intent only after response.
            put(p.with_name('receipt.json'), results[-1])
            p.unlink()
        status = self.rpc({'op': 'status'})
        for name in status.get('brief_ids', []):
            self.brief(name)
        events = self.rpc({'op': 'events', 'after': 0})
        generation = str(uuid.uuid4())
        p = self.local / 'cache' / generation
        put(p / 'status.json', status)
        put(p / 'events.json', events)
        board = '# Cached DSA board\n\nAuthority UTC: ' + status['authority_utc'] + '\nEvent watermark: ' + str(status['event_watermark']) + '\n\n'
        board += '\n'.join(c['slug'] + ': ' + c['status'] for c in status['chunks']) + '\n'
        replace(p / 'BOARD.md', board.encode())
        replace(p / 'QUEUE.md', ('# Cached queue\n\n' + json.dumps(status['queue'], indent=2) + '\n').encode())
        put(self.local / 'cache' / 'current.json', {'generation': generation, 'received_at': utc()})
        return {'synced': True, 'outbox_receipts': results, 'event_watermark': status['event_watermark'], 'authority_utc': status['authority_utc']}

    def cached(self):
        pointer = load(self.local / 'cache' / 'current.json')
        s = load(self.local / 'cache' / pointer['generation'] / 'status.json')
        age = (dt.datetime.now(dt.timezone.utc) - dt.datetime.fromisoformat(s['authority_utc'].replace('Z', '+00:00'))).total_seconds()
        return dict(s, cached=True, age_seconds=max(0, age), warning='Cached observation; never a grant or proof of liveness')

    def transfer(self, directory, manifest, upload_id):
        # Validate locally before any network write. No recursive scp, only allowlisted names.
        Authority(self.cfg).validate_final(directory, manifest)
        dest = Path(self.cfg['root']) / 'incoming' / self.cfg['host'] / ident(upload_id)
        if self.cfg['host'] == 'vm1':
            dest.mkdir(parents=True, exist_ok=True)
            for name in manifest['files']:
                replace(dest / name, (directory / name).read_bytes(), immutable=True)
            return
        # mkdir is a fixed RPC operation, not a shell interpolation.
        self.rpc({'op': 'upload-prepare', 'upload_id': upload_id})
        for name in manifest['files']:
            argv = ['scp', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=10', '-o', 'UserKnownHostsFile=' + os.path.expanduser(self.cfg['known_hosts']), str(directory / name), self.cfg['destination'] + ':' + str(dest / name)]
            r = process(argv, timeout=30)
            require(r.returncode == 0, 'artifact transfer interrupted; retry outbox', 4)

    def upload(self, q, directory):
        q.setdefault('upload_id', str(uuid.uuid4()))
        q.setdefault('request_id', str(uuid.uuid4()))
        outbox = self.local / 'outbox' / q['request_id']
        for name in q['manifest']['files']:
            require(name in FILES, 'unexpected artifact path', 5)
            source = safe(directory / name)
            replace(outbox / 'files' / name, source.read_bytes(), immutable=True)
        put(outbox / 'request.json', q, immutable=True)
        self.transfer(outbox / 'files', q['manifest'], q['upload_id'])
        result = self.rpc(q)
        put(outbox / 'receipt.json', result)
        (outbox / 'request.json').unlink()
        return result

    def deferred(self, q):
        q.setdefault('request_id', str(uuid.uuid4()))
        p = self.local / 'outbox' / q['request_id'] / 'request.json'
        put(p, q, immutable=True)
        try:
            result = self.rpc(q)
            put(p.with_name('receipt.json'), result)
            p.unlink()
            return result
        except Error:
            return {'retained_in_outbox': True}


def empty_group(pgid):
    """Only live processes count; guardian reaps adopted children before reporting."""
    for p in Path('/proc').glob('[0-9]*/stat'):
        try:
            text = p.read_text()
            fields = text[text.rfind(')') + 2:].split()
            if int(fields[2]) == pgid and fields[0] != 'Z':
                return False
        except (OSError, ValueError, IndexError):
            continue
    return True


def reap():
    while True:
        try:
            pid, _ = os.waitpid(-1, os.WNOHANG)
            if pid == 0:
                break
        except ChildProcessError:
            break


def kill_group(pgid):
    for sig, delay in [(signal.SIGTERM, .3), (signal.SIGKILL, 2)]:
        with contextlib.suppress(ProcessLookupError):
            os.killpg(pgid, sig)
        until = clock() + delay
        while clock() < until:
            reap()
            if empty_group(pgid):
                return True
            time.sleep(.02)
    reap()
    return empty_group(pgid)


def guardian(read_fd, write_fd, argv, cwd, directory, deadline, cleanup=None):
    """Finite watchdog, parent of the entire worker tree. EOF means supervisor died."""
    import ctypes
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
        os._exit(5)
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    started = utc()
    reason, code, child = 'supervisor-died', 1, None
    try:
        with open(directory / 'run.log', 'wb') as log:
            worker_env = dict(os.environ, DSA_STATE_RUN_DIR=str(directory))
            child = subprocess.Popen(argv, cwd=cwd, stdout=log, stderr=subprocess.STDOUT, start_new_session=True, close_fds=True, env=worker_env)
            statline = Path('/proc/' + str(child.pid) + '/stat').read_text()
            identity = {'pid': child.pid, 'pgid': child.pid, 'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'start_ticks': statline[statline.rfind(')') + 2:].split()[19], 'host': os.uname().nodename, 'cwd': str(cwd)}
            os.write(write_fd, data({'started': identity}))
            pending = b''
            while True:
                result = child.poll()
                if result is not None:
                    code, reason = result, 'child-exit'
                    break
                if clock() >= deadline:
                    reason = 'safe-deadline'
                    break
                readable, _, _ = select.select([read_fd], [], [], min(.1, max(0, deadline - clock())))
                if readable:
                    b = os.read(read_fd, 65536)
                    if not b:
                        reason = 'supervisor-died'
                        break
                    pending += b
                    while b'\n' in pending:
                        line, pending = pending.split(b'\n', 1)
                        message = json.loads(line)
                        if 'deadline' in message:
                            # Supervisor supplies send-time BOOTTIME deadline, never receipt time.
                            deadline = message['deadline']
                        if message.get('stop'):
                            reason = message['stop']
                            raise InterruptedError
    except InterruptedError:
        pass
    except BaseException as e:
        reason = 'watchdog-error:' + type(e).__name__
    finally:
        clean = kill_group(child.pid) if child else True
        if child:
            with contextlib.suppress(ChildProcessError):
                child.wait(timeout=2)
        reap()
        ex = {'code': code, 'reason': reason, 'started_at': started, 'ended_at': utc(), 'group_empty': clean}
        put(directory / 'exit.json', ex)
        if (directory / 'run.json').exists():
            meta = load(directory / 'run.json')
            try:
                meta['head_sha'] = git(cwd, 'rev-parse', 'HEAD')
                meta['branch'] = git(cwd, 'symbolic-ref', '--short', 'HEAD')
                meta['ended_at'] = ex['ended_at']
                put(directory / 'run.json', meta)
            except Error:
                ex['metadata_incomplete'] = True
                put(directory / 'exit.json', ex)
        if not (directory / 'result.md').exists():
            replace(directory / 'result.md', ('Run finished: ' + reason + '; exit ' + str(code) + '. Worker did not supply a report.\n').encode())
        if not (directory / 'gates.json').exists():
            put(directory / 'gates.json', {'tested_sha': '', 'commands': [], 'incomplete': True})
        if cleanup and clean:
            common = cleanup['common']
            evidence = {'kind': 'group-empty', 'verified': True, 'attempt': common['attempt'], 'host': cleanup['host'], 'observed_at': ex['ended_at'], 'detail': {'exit': ex, 'identity': identity if child else None}}
            records = [{'op': 'run-exit', **common, 'run_id': cleanup['run_id'], 'group_empty': True, 'evidence': evidence, 'request_id': cleanup['exit_request']}]
            if reason != 'child-exit' or code != 0:
                records.append({'op': 'stop', **common, 'reason': reason, 'evidence': evidence, 'request_id': cleanup['stop_request']})
            for q in records:
                put(Path(cleanup['local']) / 'outbox' / q['request_id'] / 'request.json', q, immutable=True)
        with contextlib.suppress(OSError):
            os.write(write_fd, data({'finished': ex}))
        os.close(write_fd)
        os.close(read_fd)
        os._exit(0 if clean else 5)


def supervise(client, args):
    cfg = client.cfg
    require(sys.platform == 'linux' and hasattr(time, 'CLOCK_BOOTTIME'), 'Linux BOOTTIME and /proc required', 5)
    argv = args.argv
    if argv and argv[0] == '--':
        argv = argv[1:]
    require(argv, 'worker argv required', 2)
    attempt = ident(args.attempt)
    chunk, run_id = slug(args.chunk), slug(args.run_id)
    directory = client.local / 'local-runs' / run_id
    require(not directory.exists(), 'run ID already exists; supervisor restart starts stopped', 3)
    scope = Path.cwd().resolve()
    require((scope / '.git').is_file(), 'worker must run in its own git worktree', 5)
    branch = git(scope, 'symbolic-ref', '--short', 'HEAD')
    require(attempt[:8] in branch, 'branch must include attempt UUID prefix', 5)
    head = git(scope, 'rev-parse', 'HEAD')
    bp, manifest = client.brief(args.brief)
    base = manifest['base_sha']
    require(process(['git', '-C', str(scope), 'merge-base', '--is-ancestor', base, head]).returncode == 0, 'brief base is not ancestor of HEAD', 5)
    common = {'chunk': chunk, 'attempt': attempt, 'lease': args.lease}
    send = clock()
    renewal = client.rpc({'op': 'heartbeat', **common})
    ttl = renewal['ttl']
    margin = cfg.get('test_margin', 120)
    require(0 < margin < ttl, 'safety margin must be below TTL', 5)
    deadline = send + ttl - margin
    begin = client.rpc({'op': 'run-begin', **common, 'phase': args.phase, 'run_id': run_id, 'brief': args.brief, 'base_sha': base, 'head_sha': head, 'branch': branch, 'scope': str(scope), 'admission': args.admission})
    require(clock() < deadline and begin['authorized'], 'launch response arrived after safe deadline', 5)
    directory.mkdir(parents=True)
    replace(directory / 'brief.md', (bp / 'brief.md').read_bytes())
    # Launcher has explicit argv only. Environment is never captured.
    replace(directory / 'launch.sh', ('#!/bin/sh\ncd ' + shlex.quote(str(scope)) + '\nexec ' + shlex.join(argv) + '\n').encode())
    meta = {**common, 'run_id': run_id, 'host': cfg['host'], 'seat': args.seat, 'phase': args.phase, 'branch': branch, 'head_sha': head, 'base_sha': base, 'worktree': str(scope), 'brief_sha256': manifest['sha256'], 'started_at': utc()}
    put(directory / 'run.json', meta)
    # The watchdog and worker inherit no ambient secret-bearing environment overrides.
    read_control, write_control = os.pipe()
    read_reply, write_reply = os.pipe()
    cleanup = {'common': common, 'run_id': run_id, 'host': cfg['host'], 'local': str(client.local), 'exit_request': str(uuid.uuid4()), 'stop_request': str(uuid.uuid4())}
    pid = os.fork()
    if pid == 0:
        os.close(write_control); os.close(read_reply)
        guardian(read_control, write_reply, argv, scope, directory, deadline, cleanup)
    os.close(read_control); os.close(write_reply)
    stop_reason = []
    def stop_signal(sig, frame):
        stop_reason.append('signal-' + str(sig))
    previous = {sig: signal.signal(sig, stop_signal) for sig in (signal.SIGTERM, signal.SIGINT)}
    last, seq, buffer, finished = clock(), 0, b'', None
    identity = None
    failed = False
    try:
        while finished is None:
            if stop_reason:
                os.write(write_control, data({'stop': stop_reason[-1]}))
                stop_reason.clear()
            ready, _, _ = select.select([read_reply], [], [], .1)
            if ready:
                b = os.read(read_reply, 65536)
                if not b:
                    break
                buffer += b
                while b'\n' in buffer:
                    line, buffer = buffer.split(b'\n', 1)
                    result = json.loads(line)
                    if 'started' in result:
                        identity = result['started']
                        put(directory / 'identity.json', identity)
                    if 'finished' in result:
                        finished = result['finished']
            interval = cfg.get('renew_interval', 60)
            if finished is None and clock() - last >= interval:
                sent = clock()
                try:
                    reply = client.rpc({'op': 'heartbeat', **common})
                    if clock() >= deadline:
                        with contextlib.suppress(BrokenPipeError):
                            os.write(write_control, data({'stop': 'late-heartbeat-response'}))
                    else:
                        deadline = sent + reply['ttl'] - margin
                        os.write(write_control, data({'deadline': deadline}))
                        failed = False
                except Error:
                    # No new shared writes after a failed renewal; watchdog retains finite deadline.
                    failed = True
                last = clock()
                if not failed and clock() < deadline:
                    seq += 1
                    observation = {'observed_at': utc(), 'state': 'running', 'identity': identity, 'seq': seq}
                    put(directory / 'snapshots' / str(seq) / 'status.json', observation)
                    try:
                        client.rpc({'op': 'snapshot', **common, 'run_id': run_id, 'seq': seq, 'status': observation, 'tail': (directory / 'run.log').read_bytes()[-32768:].decode(errors='replace')})
                    except Error:
                        failed = True
    finally:
        os.close(write_control)
        os.close(read_reply)
        os.waitpid(pid, 0)
        for sig, handler in previous.items():
            signal.signal(sig, handler)
    require((directory / 'exit.json').exists(), 'watchdog exit evidence missing; attempt remains quarantined', 5)
    ex = load(directory / 'exit.json')
    require(ex['group_empty'], 'worker group uncertain; attempt remains quarantined', 5)
    evidence = {'kind': 'group-empty', 'verified': True, 'attempt': attempt, 'host': cfg['host'], 'observed_at': utc(), 'detail': {'identity': identity, 'exit': ex}}
    for key in ['exit_request', 'stop_request']:
        p = client.local / 'outbox' / cleanup[key] / 'request.json'
        if p.exists():
            client.deferred(load(p))
    return {'run_id': run_id, 'directory': str(directory), 'exit': ex}


def configuration(path):
    path = path or os.environ.get('DSA_STATE_CONFIG', str(Path.home() / '.config/dsa-state/config.json'))
    cfg = load(path)
    host(cfg['host'])
    safe(cfg['root'])
    require(Path(cfg['root']).is_absolute(), 'absolute authority root required')
    if cfg['host'] == 'lab':
        require(cfg['destination'] == 'root@100.104.41.44', 'unexpected authority SSH destination')
    return cfg


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--config')
    p.add_argument('--json', action='store_true')
    p.add_argument('--request-id')
    sub = p.add_subparsers(dest='command', required=True)
    sub.add_parser('serve-stdio')
    sub.add_parser('gate', help='serialize a heavy gate locally; worker argv follows --')
    s = sub.add_parser('init'); s.add_argument('--plan-file', required=True)
    b = sub.add_parser('brief').add_subparsers(dest='brief_command', required=True)
    s = b.add_parser('put'); s.add_argument('--id', required=True); s.add_argument('--file', required=True); s.add_argument('--manifest', required=True)
    s = b.add_parser('get'); s.add_argument('id')
    s = sub.add_parser('admit'); s.add_argument('--chunk', required=True); s.add_argument('--phase', required=True, choices=['build', 'repair']); s.add_argument('--host', required=True, dest='target_host'); s.add_argument('--deps', required=True)
    for op in ['claim', 'heartbeat', 'run', 'enqueue', 'stop', 'recover', 'decide']:
        s = sub.add_parser(op)
        s.add_argument('chunk'); s.add_argument('--attempt', required=True)
        if op in {'heartbeat', 'run', 'enqueue'}:
            s.add_argument('--lease', required=True)
        if op == 'claim':
            s.add_argument('--admission', required=True); s.add_argument('--scope', required=True)
        if op == 'run':
            s.add_argument('--phase', choices=['build', 'review', 'repair'], required=True); s.add_argument('--run-id', required=True); s.add_argument('--brief', required=True); s.add_argument('--admission'); s.add_argument('--seat', default='unspecified')
            # Worker argv is split before argparse so options after CHUNK still parse normally.
        if op == 'enqueue':
            s.add_argument('--request', required=True)
        if op in {'stop', 'recover'}:
            s.add_argument('--reason', required=True); s.add_argument('--evidence', help='verified stop evidence; stop inspects local run when omitted')
        if op == 'decide':
            s.add_argument('--expected-revision', type=int, required=True); s.add_argument('--state', required=True); s.add_argument('--reason', required=True); s.add_argument('--merge'); s.add_argument('--verification'); s.add_argument('--next-owner')
    for op in ['snapshot', 'upload']:
        s = sub.add_parser(op); s.add_argument('--run-id', required=True); s.add_argument('--manifest')
    s = sub.add_parser('note'); s.add_argument('--chunk'); s.add_argument('--text', required=True)
    s = sub.add_parser('status'); s.add_argument('--cached', action='store_true')
    s = sub.add_parser('events'); s.add_argument('--after', type=int, default=0)
    for op in ['queue', 'sync', 'export', 'doctor']:
        sub.add_parser(op)
    return p


def main():
    try:
        raw = sys.argv[1:]
        # Shared flags work in every position before worker argv.
        worker = []
        if '--' in raw:
            index = raw.index('--'); worker = raw[index + 1:]; raw = raw[:index]
        prefix = []
        for flag in ['--config', '--request-id', '--json']:
            while flag in raw:
                index = raw.index(flag); count = 1 if flag == '--json' else 2
                prefix += raw[index:index + count]; del raw[index:index + count]
        args = parser().parse_args(prefix + raw)
        cfg = configuration(args.config)
        if args.command == 'serve-stdio':
            require(cfg['host'] == 'vm1', 'authority-only handler', 3)
            content = sys.stdin.buffer.read(2 * 1024 * 1024 + 1)
            require(len(content) <= 2 * 1024 * 1024, 'RPC payload exceeds limit')
            result = Authority(cfg).handle(json.loads(content))
        else:
            c = Client(cfg)
            q = vars(args).copy()
            op = q.pop('command')
            for k in ['config', 'json']:
                q.pop(k, None)
            if q.get('request_id') is None:
                q.pop('request_id', None)
            q['op'] = op
            if op == 'brief':
                q['op'] = 'brief-' + q.pop('brief_command')
                if q['op'] == 'brief-put':
                    q['content'] = base64.b64encode(Path(q.pop('file')).read_bytes()).decode()
                    q['manifest'] = load(q['manifest'])
                else:
                    p, m = c.brief(q['id'])
                    result = {'directory': str(p), 'manifest': m}
            if op == 'init':
                q['manifest'] = load(q.pop('plan_file'))
            if op == 'admit':
                q['deps'] = load(q['deps'])
            if op == 'enqueue':
                q['request'] = load(q['request'])
            if op in {'stop', 'recover'}:
                if q.get('evidence'):
                    q['evidence'] = load(q['evidence'])
                else:
                    require(op == 'stop', 'recover requires evidence', 2)
                    candidates = []
                    for path in (c.local / 'local-runs').glob('*/run.json'):
                        meta = load(path)
                        if meta['attempt'] == q['attempt']:
                            identity = load(path.with_name('identity.json'))
                            # Qualified identity prevents a reused local PID from being killed.
                            pidpath = Path('/proc') / str(identity['pid'])
                            if pidpath.exists():
                                text = (pidpath / 'stat').read_text()
                                current_start = text[text.rfind(')') + 2:].split()[19]
                                require(identity['boot_id'] == Path('/proc/sys/kernel/random/boot_id').read_text().strip() and current_start == identity['start_ticks'] and str((pidpath / 'cwd').resolve()) == identity['cwd'], 'process identity mismatch; manual recovery needed', 5)
                                require(kill_group(identity['pgid']), 'group cleanup uncertain', 5)
                            require(empty_group(identity['pgid']), 'group is not empty', 5)
                            candidates.append(identity)
                    require(candidates, 'no verified local run; supply evidence', 5)
                    q['evidence'] = {'kind': 'group-empty', 'verified': True, 'attempt': q['attempt'], 'host': cfg['host'], 'observed_at': utc(), 'detail': candidates}
            if op == 'decide' and q.get('verification'):
                q['verification'] = load(q['verification'])
            if op == 'gate':
                require(worker, 'gate command requires argv after --', 2)
                lockpath = safe(cfg.get('gates_lock', str(Path.home() / 'runs/dsa-ch456/gates.lock')))
                lockpath.parent.mkdir(parents=True, exist_ok=True)
                with open(lockpath, 'a') as lockfile:
                    fcntl.flock(lockfile, fcntl.LOCK_EX)
                    r = subprocess.run(worker)
                return r.returncode if r.returncode >= 0 else 1
            if op == 'run':
                args.argv = worker
                result = supervise(c, args)
            elif op == 'status' and q.pop('cached', False):
                result = c.cached()
            elif op == 'sync':
                result = c.sync()
            elif op in {'snapshot', 'upload'}:
                directory = c.local / 'local-runs' / slug(args.run_id)
                meta = load(directory / 'run.json')
                q.update({k: meta[k] for k in ['chunk', 'attempt', 'lease']})
                if op == 'upload':
                    require(args.manifest, 'upload requires producer-checked manifest', 2)
                    q['manifest'] = load(args.manifest)
                    result = c.upload(q, directory)
                else:
                    seq = max([int(p.name) for p in (directory / 'snapshots').glob('*')] + [0]) + 1
                    q.update(seq=seq, status={'observed_at': utc(), 'state': 'observation', 'seq': seq}, tail=(directory / 'run.log').read_bytes()[-32768:].decode(errors='replace'))
                    put(directory / 'snapshots' / str(seq) / 'status.json', q['status'])
                    result = c.rpc(q)
            elif not (op == 'brief' and args.brief_command == 'get'):
                result = c.rpc(q)
        if isinstance(result, dict) and 'error' in result:
            raise Error(result['error'], result['exit'], result.get('detail'))
        print(json.dumps(result, sort_keys=True) if args.json or args.command == 'serve-stdio' else json.dumps(result, indent=2, sort_keys=True))
        if args.command == 'run' and result['exit']['code'] != 0:
            return 1
        return 0
    except Error as e:
        print(json.dumps({'error': str(e), 'exit': e.code, 'detail': e.detail}))
        return e.code
    except (OSError, ValueError, KeyError, TypeError, StopIteration) as e:
        print(json.dumps({'error': str(e), 'exit': 1}))
        return 1

if __name__ == '__main__':
    sys.exit(main())
