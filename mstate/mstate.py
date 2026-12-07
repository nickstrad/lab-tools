#!/usr/bin/env python3
"""Single-authority, lease-fenced multi-host coordination. Python standard library only."""
import argparse
import base64
import contextlib
import ctypes
import errno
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
SLUG = re.compile(r'[a-z0-9][a-z0-9._-]{0,63}\Z', re.ASCII)
SHA = re.compile(r'[0-9a-f]{40}\Z', re.ASCII)
# Legacy exports are loaded from the compatibility instance, never policy in code.
def instance_path():
    candidates = [Path(__file__).parent / 'examples/dsa-ch456/config.json',
                  Path.home() / '.local/share/mstate/dsa-ch456.json']
    return next((p for p in candidates if p.is_file()), candidates[0])

def legacy_instance():
    path = instance_path()
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError) as e:
        raise Error('DSA compatibility config unavailable: ' + str(path)) from e


def __getattr__(name):
    # Retain the old Python testing interface without loading a project at import.
    if name == 'PIN':
        return legacy_instance()['sstate_revision']
    if name in {'FILES', 'REQUIRED'}:
        key = 'allowed_files' if name == 'FILES' else 'required_files'
        return set(legacy_instance()['evidence'][key])
    raise AttributeError(name)


LEAD = {'init', 'brief-put', 'admit', 'decide', 'recover', 'export', 'resolve-request', 'reconcile-clock'}
READS = {'status', 'events', 'queue', 'brief-get', 'doctor'}

class Error(Exception):
    def __init__(self, message, code=1, detail=None, receipt=None):
        super().__init__(message)
        self.code, self.detail = code, detail
        self.receipt = receipt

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

def seat_family(value, cfg):
    value = value.lower().strip()
    for family, spec in cfg['evidence']['seats'].items():
        if any(re.fullmatch(pattern, value, re.ASCII) for pattern in spec['patterns']):
            return family
    raise Error('unknown producing seat family; archival evidence is allowed, queueing is not', 5)


def seat_company(family, cfg):
    return cfg['evidence']['seats'][family]['company']


def host(s, cfg):
    slug(s)
    require(s in cfg['hosts'], 'unknown host')
    return s


def chunk(s, cfg):
    slug(s)  # Filesystem and sstate identifiers must remain safe ASCII slugs.
    require(re.fullmatch(cfg['chunk_pattern'], s, re.ASCII), 'chunk does not match configured grammar')
    return s


def regex(pattern, label):
    require(isinstance(pattern, str) and pattern, 'nonempty regex required: ' + label)
    try:
        re.compile(pattern, re.ASCII)
    except re.error as e:
        raise Error('invalid regex for ' + label + ': ' + str(e)) from e


def transport(spec, worker, workers, cfg):
    destination = spec.get('destination')
    require(isinstance(destination, str) and re.fullmatch(r'[a-zA-Z0-9_.@:-]+', destination) and not destination.startswith('-'), 'invalid SSH destination for ' + worker)
    known_hosts = spec.get('known_hosts')
    require(isinstance(known_hosts, str) and known_hosts, 'pinned known-hosts file required for ' + worker)
    spec['known_hosts'] = os.path.expanduser(known_hosts)
    require(Path(spec['known_hosts']).is_absolute(), 'absolute pinned known-hosts file required for ' + worker)
    command = spec.get('remote_command')
    require(isinstance(command, list) and command and all(isinstance(x, str) and x for x in command) and Path(command[0]).is_absolute(), 'absolute remote command argv required for ' + worker)
    require('--' not in command, 'remote command must not contain the -- option terminator for ' + worker)
    bound = command[-2:] == ['--peer', worker] and command.count('--peer') == 1
    fallback = len(workers) == 1 and cfg.get('remote_peer') == worker and '--peer' not in command
    require(bound or fallback, 'remote command must bind --peer ' + worker)
    require('serve-stdio' in command, 'remote command must invoke serve-stdio for ' + worker)


def normalize(cfg):
    try:
        return normalize_fields(cfg)
    except (KeyError, TypeError, AttributeError) as e:
        raise Error('invalid configuration: ' + str(e)) from e


def normalize_fields(cfg):
    # Only unversioned compatibility configs inherit the original DSA policy.
    if 'config_version' not in cfg:
        legacy = legacy_instance()
        legacy.pop('repository', None)
        legacy['evidence']['agent_work']['required'] = False
        if type(cfg.get('slot_cap')) is int:
            cfg['slot_cap'] = min(cfg['slot_cap'], legacy['slot_cap'])
        for key, value in legacy.items():
            cfg.setdefault(key, value)
    require(type(cfg['config_version']) is int and cfg['config_version'] == 1, 'unsupported config version')
    slug(cfg['plan'])
    require(isinstance(cfg['hosts'], dict) and cfg['hosts'], 'host registry required')
    for name, spec in cfg['hosts'].items():
        slug(name)
        require(isinstance(spec, dict) and spec.get('role') in {'authority', 'worker'}, 'invalid host role')
    host(cfg['host'], cfg)
    require([h for h, spec in cfg['hosts'].items() if spec['role'] == 'authority'] == [cfg['authority']], 'exactly one authority required')
    workers = [h for h, spec in cfg['hosts'].items() if spec['role'] == 'worker']
    if cfg.get('remote_peer') is not None:
        require(cfg['remote_peer'] in workers, 'remote_peer must name a configured worker')
    for name in workers:
        transport(cfg['hosts'][name], name, workers, cfg)
    if cfg['host'] in workers:
        for key in ['destination', 'known_hosts', 'remote_command']:
            cfg.setdefault(key, cfg['hosts'][cfg['host']][key])
        transport(cfg, cfg['host'], workers, cfg)
    for key in ['ttl', 'control_ttl', 'slot_cap', 'safety_margin']:
        require(type(cfg[key]) is int and cfg[key] > 0, 'positive integer required: ' + key)
    margin = cfg.get('test_margin', cfg['safety_margin'])
    require(isinstance(margin, (int, float)) and 0 < margin < cfg['ttl'], 'safety margin must be positive and below TTL')
    regex(cfg['chunk_pattern'], 'chunk_pattern')
    for key in ['board_title', 'cache_title']:
        if key in cfg:
            require(isinstance(cfg[key], str) and cfg[key].strip() and '\n' not in cfg[key] and '\r' not in cfg[key], 'single-line title required: ' + key)
    ev = cfg['evidence']
    # Absent policy preserves existing plans; new templates explicitly enable it.
    deposit = ev.setdefault('agent_work', {'required': False, 'file': 'agent-work.json'})
    require(isinstance(deposit, dict) and type(deposit.get('required')) is bool, 'agent_work.required must be boolean')
    require(isinstance(deposit.get('file'), str), 'agent_work.file must be a filename')
    for key in ['allowed_files', 'required_files']:
        require(isinstance(ev[key], list) and all(isinstance(x, str) for x in ev[key]) and len(ev[key]) == len(set(ev[key])), 'unique filename list required: ' + key)
    allowed, required = set(ev['allowed_files']), set(ev['required_files'])
    core = {'brief.md', 'launch.sh', 'run.json', 'run.log', 'result.md', 'exit.json'}
    require(core <= required <= allowed, 'core proof artifacts must be required')
    for name in allowed:
        require(re.fullmatch(r'[a-z0-9][a-z0-9._-]{0,63}', name, re.ASCII) and name not in {'.', '..', 'manifest.json'}, 'unsafe artifact name')
    gate, review = ev['gates'], ev['review']
    require(gate['file'] in required and review['file'] in allowed, 'evidence files absent from inventory')
    require(gate['file'] != review['file'] and gate['file'] not in core and review['file'] not in core, 'gate/review files must be distinct from each other and core proof files')
    require(deposit['file'] not in core | {gate['file'], review['file']}, 'agent_work file must be distinct from other proof files')
    if deposit['required']:
        require(deposit['file'] in allowed, 'agent_work file absent from inventory')
    gate_fields = ['sha_field', 'commands_field', 'exit_field', 'command_field', 'log_field']
    for key in gate_fields:
        require(isinstance(gate[key], str) and gate[key].strip(), 'nonempty gate field required: ' + key)
    require(gate['sha_field'] != gate['commands_field'], 'gate SHA and command fields must differ')
    require(len({gate[k] for k in ['exit_field', 'command_field', 'log_field']}) == 3, 'gate command fields must differ')
    require(type(gate['success_exit']) is int and 0 <= gate['success_exit'] <= 255, 'gate success_exit must be an integer exit code')
    for key in ['sha_field', 'verdict_field']:
        require(isinstance(review[key], str) and review[key].strip() and review[key] not in {'run_id', 'seat', 'company'}, 'invalid review field: ' + key)
    require(review['sha_field'] != review['verdict_field'], 'review SHA and verdict fields must differ')
    verdicts = review['accepted_verdicts']
    require(isinstance(verdicts, list) and verdicts and all(isinstance(v, str) and v.strip() for v in verdicts), 'accepted verdict strings required')
    seats = ev['seats']
    require(isinstance(seats, dict) and seats, 'seat policy required')
    for family, spec in seats.items():
        slug(family)
        require(isinstance(spec['company'], str) and spec['company'].strip(), 'seat company required')
        require(isinstance(spec['patterns'], list) and spec['patterns'], 'seat patterns required')
        for pattern in spec['patterns']:
            regex(pattern, 'seat ' + family)
    pairing = ev['review_pairing']
    require(type(pairing['different_company']) is bool and isinstance(pairing['exceptions'], dict), 'invalid review pairing policy')
    for family, reviewers in pairing['exceptions'].items():
        require(family in seats and isinstance(reviewers, list) and reviewers and all(isinstance(x, str) and x in seats for x in reviewers), 'pairing must reference configured seat families')
    if cfg.get('gates_lock'):
        cfg['gates_lock'] = os.path.expanduser(cfg['gates_lock'])
    safe(cfg['root']); safe(cfg['local_root'])
    require(Path(cfg['root']).is_absolute() and Path(cfg['local_root']).is_absolute(), 'absolute state roots required')
    require(isinstance(cfg['sstate'], str) and Path(cfg['sstate']).is_absolute(), 'absolute sstate path required')
    require(isinstance(cfg['sstate_revision'], str) and cfg['sstate_revision'].strip(), 'sstate revision required')
    return cfg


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
        self.cfg = normalize(cfg)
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
        env = dict(os.environ, SSTATE_DIR=str(self.coord), SSTATE_PLAN=self.cfg['plan'], SSTATE_ACTOR=actor)
        if args[0] in {'events', 'init', 'plan'}:
            env.pop('SSTATE_PLAN', None)
        n = 2 if args[0] in {'plan', 'chunk'} else 1
        r = process([self.cfg['sstate'], *args[:n], '--json', *args[n:]], env=env)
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
        if argv[0] == 'note':
            chunk = argv[argv.index('--chunk') + 1] if '--chunk' in argv else None
            matched = [e for e in matched if e['type'] == 'note'
                       and e['plan'] == self.cfg['plan']
                       and e['chunk'] == chunk and e['payload'].get('text') == argv[-1]]
        if j['request']['op'] == 'enqueue' and argv[0] in {'review', 'release'}:
            c = self.ss('chunk', 'show', j['request']['chunk'])
            l = c['lease']
            if argv[0] == 'review' and (c['status'] == 'review' or not l or not l['live'] or l['holder'] != actor):
                result = self.reconcile_queue_review(step, c)
                step['result'] = result
                self.save()
                return result
            if argv[0] == 'release' and c['status'] == 'review' and not l:
                step['result'] = c
                self.save()
                return c
        if j['request']['op'] == 'decide' and argv[0] == 'complete':
            c = self.ss('chunk', 'show', j['request']['chunk'])
            l = c['lease']
            if c['status'] == 'done':
                step['result'] = c
                self.save()
                return c
            if not l or not l['live'] or l['holder'] != actor:
                recovery = step.get('recovery_actor')
                if recovery is None:
                    recovery = 'finish-' + str(uuid.uuid4())
                    step['recovery_actor'] = recovery
                    self.save()
                require(not l or not l['live'] or l['holder'] == recovery, 'unexpected live landing lease', 5)
                if l and l['holder'] == recovery and not l['live']:
                    self.ss('release', j['request']['chunk'], actor=recovery)
                    recovery = 'finish-' + str(uuid.uuid4())
                    step['recovery_actor'] = recovery
                    self.save()
                    l = None
                if not l or l['holder'] != recovery:
                    self.ss('claim', '--ttl', str(self.cfg['control_ttl']) + 's', j['request']['chunk'], actor=recovery)
                result = self.ss(*argv, actor=recovery)
                step['result'] = result
                self.save()
                return result
        if matched:
            # Notes match exact request text and scope, even after unrelated work interleaves.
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

    def reconcile_queue_review(self, step, c):
        """Resume an already validated/reserved enqueue after its worker lease expired.

        A separate lead reconciliation actor can only repair status, never launch work.
        The original actor is never renewed or impersonated. Each boundary is recoverable
        from status and lease identity under the authority lock.
        """
        q = self.current['request']
        queued = self.root / 'queue' / q['chunk'] / q['attempt'] / 'request.json'
        require(queued.exists() and load(queued) == q['request'], 'enqueue reservation missing', 5)
        recovery = step.get('recovery_actor')
        if recovery is None:
            recovery = 'reconcile-' + self.current['id']
            step['recovery_actor'] = recovery
            self.save()
        l = c['lease']
        if c['status'] != 'review':
            if not l or l['holder'] != recovery or not l['live']:
                # A live different actor would mean out-of-protocol writes. Fail closed.
                require(not l or not l['live'], 'unexpected live lease during queue reconciliation', 5)
                if l and l['holder'] == recovery:
                    self.ss('release', '--message', 'expired status-repair lease', q['chunk'], actor=recovery)
                    recovery = 'reconcile-' + str(uuid.uuid4())
                    step['recovery_actor'] = recovery
                    self.save()
                self.ss('claim', '--ttl', str(self.cfg['control_ttl']) + 's', q['chunk'], actor=recovery)
            self.ss('review', q['chunk'], actor=recovery)
            c = self.ss('chunk', 'show', q['chunk'])
            l = c['lease']
        if l and l['holder'] == recovery:
            self.ss('release', '--message', 'queue reconciliation complete', q['chunk'], actor=recovery)
            c = self.ss('chunk', 'show', q['chunk'])
        return c

    def save(self):
        path = self.coord / 'requests' / (self.current['id'] + '.json')
        journal = self.current
        if journal['state'] == 'done' and journal['request']['op'] == 'snapshot' and 'request_digest' not in journal:
            original = journal['request']
            slim = dict(original)
            tail = slim.pop('tail', '')
            slim['tail_sha256'] = digest(tail.encode())
            journal = dict(journal, request=slim, request_digest=digest(data(original)))
        put(path, journal)
        if self.current['state'] == 'done':
            target = safe(self.coord / 'receipts' / path.name)
            target.parent.mkdir(parents=True, exist_ok=True)
            os.replace(path, target)
            for parent in (path.parent, target.parent):
                fd = os.open(parent, os.O_DIRECTORY)
                os.fsync(fd); os.close(fd)

    def reject(self, error):
        # Only publish terminality after the no-effect rejection is durable.
        response = {'error': str(error), 'exit': getattr(error, 'code', 1),
                    'detail': getattr(error, 'detail', None), 'request_state': 'rejected',
                    'request_id': self.current['id'],
                    'request_digest': digest(data(self.current['request']))}
        self.current.update(state='done', response=response)
        self.save()
        return response

    def file_effect(self):
        # Persist intent BEFORE a file mutation: a crash or failed audit may follow it.
        if not self.current.get('file_effects'):
            self.current['file_effects'] = True
            self.save()

    def terminal_failure(self, error):
        j = self.current
        return (not j.get('file_effects') and not (isinstance(error, OSError) and not isinstance(error, FileNotFoundError))
                and getattr(error, 'code', None) != 4
                and all('result' not in step and step.get('error', {}).get('exit') in {1, 2, 3, 5}
                        for step in j['steps']))

    def record(self, path, obj):
        path = safe(path)
        # A rejected immutable overwrite has no effect of its own.
        if path.exists():
            require(path.is_file() and path.read_bytes() == data(obj), 'changed immutable record: ' + str(path), 3)
        else:
            self.file_effect()
        put(path, obj, immutable=True)
        self.checkpoint('file-' + path.name)

    def attempt_path(self, a):
        return self.coord / 'attempts' / (ident(a) + '.json')

    def attempt(self, q, live=True):
        a = load(self.attempt_path(q['attempt']))
        require(a['chunk'] == q['chunk'] and (a['host'] == q['host'] or (q['op'] == 'recover' and q['host'] == self.cfg['authority']) or q['op'] in {'heartbeat', 'run-begin', 'run-exit', 'snapshot', 'upload', 'stop'}), 'attempt scope/host conflict', 3)
        if 'lease' in q:
            require(str(a['lease']) == str(q['lease']), 'stale expected lease', 3)
        if live:
            require(not a.get('stopped'), 'stopped attempt is fenced', 3)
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
            args += ['--chunk', chunk(q['chunk'], self.cfg)]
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
        require(q['host'] in self.cfg['hosts'], 'unknown host')
        op = q['op']
        require(op not in LEAD or q['host'] == self.cfg['authority'], 'lead operation refused from worker', 3)
        if q.get('chunk'):
            chunk(q['chunk'], self.cfg)
        with self.lock():
            if op == 'doctor':
                return self.doctor()
            if op in READS:
                result = self.read(q)
                result['incomplete_requests'] = [p.stem for p in (self.coord / 'requests').glob('*.json')]
                return result
            # Failed operations isolate their own chunk, never every heartbeat or read.
            paths = [] if op == 'resolve-request' else sorted((self.coord / 'requests').glob('*.json'))
            for path in paths:
                j = load(path)
                self.current, self.index = j, 0
                try:
                    self.finish()
                except (Error, OSError, ValueError, KeyError, TypeError, AttributeError, StopIteration) as e:
                    if self.terminal_failure(e):
                        self.reject(e)
                    elif j['request'].get('chunk') == q.get('chunk') or j['request']['op'] == 'init':
                        raise Error('request ' + j['id'] + ' needs recovery: ' + str(e), 5, getattr(e, 'detail', None))
            rid = ident(q['request_id'])
            path = self.coord / 'requests' / (rid + '.json')
            receipt = self.coord / 'receipts' / path.name
            if receipt.exists() or path.exists():
                j = load(receipt if receipt.exists() else path)
                require(j.get('request_digest', digest(data(j['request']))) == digest(data(q)), 'request UUID reused with different payload', 3)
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
                if self.terminal_failure(e):
                    e.receipt = self.reject(e)
                raise
            except (OSError, ValueError, KeyError, TypeError, AttributeError, StopIteration) as e:
                if self.terminal_failure(e):
                    raise Error(str(e), 1, receipt=self.reject(e)) from e
                raise Error('incomplete request ' + rid + ': ' + str(e), 5) from e

    def finish(self):
        if self.current['state'] in {'applied', 'done'}:
            response = self.current['response']
            response.setdefault('request_id', self.current['id'])
            response.setdefault('authority_utc', self.current['created_at'])
            if 'error' not in response:
                response.setdefault('event_watermark', self.watermark())
            self.current['state'] = 'done'
            self.save()
            return response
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
            observations = []
            for run in (self.root / 'runs').glob('*/*/*'):
                snapshots = [p for p in (run / 'snapshots').glob('[0-9]*') if p.is_dir()]
                if snapshots:
                    newest = max(snapshots, key=lambda p: int(p.name))
                    value = load(newest / 'status.json')
                    observed = dt.datetime.fromisoformat(value['observed_at'].replace('Z', '+00:00'))
                    observations.append({'run_id': run.name, 'seq': int(newest.name), 'status': value, 'observation_age_seconds': max(0, (dt.datetime.now(dt.timezone.utc) - observed).total_seconds()), 'liveness': 'unverified observation'})
            return {**self.ss('status'), 'observations': observations, 'brief_ids': [p.name for p in (self.root / 'briefs').glob('*') if p.is_dir()], 'queue': self.queue_entries(), 'authority_utc': utc(), 'event_watermark': self.watermark(), 'age_seconds': 0}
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
                issues.append({'request_id': j['id'], 'state': j['state'], 'request_path': str(p), 'recovery': 'retry identical request, or lead: mstate doctor --resolve ' + j['id'] + ' --evidence FILE --reason TEXT after verifying all workers stopped; landed/init requests must reconcile rather than abort'})
        for a in self.active():
            c = self.ss('chunk', 'show', a['chunk'])
            if not a.get('stopped') and (not c['lease'] or not c['lease']['live']):
                issues.append({'attempt': a['attempt'], 'recovery': 'recover with verified stop/poweroff evidence before takeover', 'quarantined': True})
        if (self.coord / 'state.db').exists():
            version = self.ss('query', '--sql', 'SELECT COALESCE(MAX(version),0) AS version FROM schema_migrations')
            if not version or version[0]['version'] != 1:
                issues.append({'recovery': 'restore the tested sstate schema revision', 'schema_mismatch': True})
        if (self.root / 'install.json').exists():
            installation = load(self.root / 'install.json')
            if installation.get('schema') != 1 or installation.get('sstate_revision') != self.cfg.get('sstate_revision'):
                issues.append({'recovery': 'restore matching pinned wrapper/sstate installation metadata', 'schema_or_revision_mismatch': True})
        for p in (self.root / 'runs').glob('*/*/*/final'):
            try:
                self.validate_final(p, load(p / 'manifest.json'))
            except (Error, OSError, ValueError) as e:
                issues.append({'artifact': str(p), 'recovery': 'retain invalid final as evidence; upload a correction under a new run ID', 'error': str(e)})
        if self.clock_changed():
            issues.append({'recovery': 'verify stop of every non-stopped attempt, then lead reconcile-clock --reason TEXT', 'clock_reconciliation': True})
        return {'schema': 1, 'issues': issues, 'authority_utc': utc(), 'event_watermark': self.watermark() if (self.coord / 'state.db').exists() else 0}

    def clock_changed(self):
        stamp = self.coord / 'clock.json'
        if not stamp.exists():
            return False
        old = load(stamp)
        boot_id = Path('/proc/sys/kernel/random/boot_id').read_text().strip()
        return old['boot_id'] != boot_id or abs((time.time() - old['wall']) - (clock() - old['boot'])) > 30

    def scaffold_agent_work(self):
        """Persist the original observation before publishing a complete skeleton."""
        if 'agent_work' not in self.current:
            repo = self.cfg.get('repository')
            if repo:
                repo = safe(repo)
                require(repo.is_dir(), 'project repository missing', 5)
                dest = safe(repo / 'agent_work')
                require(not dest.exists() or dest.is_dir(), 'agent_work must be a directory', 5)
                observation = {'path': str(dest), 'existed': dest.exists()}
            else:
                require(not self.cfg['evidence']['agent_work']['required'], 'repository required for agent_work initialization', 5)
                observation = {'path': None, 'existed': None}
            self.current['agent_work'] = observation
            self.save()
        observation = self.current['agent_work']
        if observation['path'] and not observation['existed']:
            dest = safe(observation['path'])
            if not dest.exists():
                sources = [Path(__file__).resolve().parent.parent / 'agent_work',
                           Path.home() / '.local/share/mstate/agent_work']
                source = next((p for p in sources if (p / 'templates').is_dir()), None)
                require(source is not None, 'agent_work templates unavailable; install the complete distribution', 5)
                self.file_effect()
                staging = dest.with_name('.mstate-agent-work-' + self.current['id'])
                if staging.exists():
                    shutil.rmtree(safe(staging))
                shutil.copytree(source / 'templates', staging)
                shutil.copyfile(source / 'README.md', staging / 'PROTOCOL.md')
                for path in staging.rglob('*'):
                    fd = os.open(path, os.O_RDONLY)
                    try:
                        os.fsync(fd)
                    finally:
                        os.close(fd)
                fd = os.open(staging, os.O_DIRECTORY)
                try:
                    os.fsync(fd)
                finally:
                    os.close(fd)
                # Linux atomic publish without replacing even an empty directory.
                libc = ctypes.CDLL(None, use_errno=True)
                result = libc.renameat2(-100, os.fsencode(staging), -100, os.fsencode(dest), 1)
                if result:
                    error = ctypes.get_errno()
                    if error != errno.EEXIST:
                        raise OSError(error, os.strerror(error), str(dest))
                    shutil.rmtree(staging)
                require(safe(dest).is_dir(), 'agent_work must be a directory', 5)
                fd = os.open(dest.parent, os.O_DIRECTORY)
                try:
                    os.fsync(fd)
                finally:
                    os.close(fd)
                self.checkpoint('agent-work-scaffold')
        return observation

    def validate_agent_work(self, directory, repo, head):
        policy = self.cfg['evidence']['agent_work']
        if not policy['required']:
            return
        path = directory / policy['file']
        require(path.is_file(), 'agent_work deposit evidence required for every run', 5)
        proof = load(path)
        require(isinstance(proof, dict), 'agent_work deposit evidence must be an object', 5)
        paths, note = proof.get('deposits'), proof.get('no_deposit')
        require(isinstance(paths, list) and all(isinstance(p, str) for p in paths), 'agent_work deposits must be a path list', 5)
        require((bool(paths) and note is None) or (not paths and isinstance(note, str) and note.strip()), 'agent_work deposit paths or explicit no-deposit note required', 5)
        for name in paths:
            parts = name.split('/')
            require(len(parts) >= 3 and parts[0] == 'agent_work' and parts[1] in {'scripts', 'pain-points', 'kb'} and all(p not in {'', '.', '..'} for p in parts), 'invalid agent_work deposit path', 5)
            entry = git(repo, 'ls-tree', head, '--', name).split('\t', 1)[0]
            require(entry.startswith(('100644 blob ', '100755 blob ')), 'agent_work deposit must be a committed regular file at submitted head', 5)

    def mutate(self, q):
        op = q['op']
        rid = q['request_id']
        if op == 'init':
            manifest = q['manifest']
            require(not (self.root / 'install.json').exists() or self.current['steps'], 'refusing to overwrite root', 3)
            require(not (self.coord / 'state.db').exists() or self.current['steps'], 'existing state refused', 3)
            require(manifest['plan'] == self.cfg['plan'], 'plan mismatch')
            agent_work = self.scaffold_agent_work()
            manifest = dict(manifest, agent_work=agent_work)
            self.effect(['init'])
            self.effect(['plan', 'create', manifest['plan']])
            for c in manifest['chunks']:
                args = ['chunk', 'add', '--title', c.get('title', chunk(c['id'], self.cfg))]
                for dep in c.get('depends_on', []):
                    args += ['--dep', chunk(dep, self.cfg)]
                self.effect(args + [chunk(c['id'], self.cfg)])
            self.record(self.root / 'plan.json', manifest)
            self.record(self.root / 'install.json', {'schema': 1, 'tool': VERSION, 'sstate_revision': self.cfg['sstate_revision'], 'authority': self.cfg['authority'], 'created_request': rid})
            if not (self.coord / 'clock.json').exists():
                put(self.coord / 'clock.json', {'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'wall': time.time(), 'boot': clock()})
            return {'initialized': True}
        require((self.root / 'install.json').exists(), 'authority root is not initialized', 5)
        if op == 'reconcile-clock':
            require(q['reason'].strip(), 'reason required')
            require(all(a.get('stopped') for a in self.active()), 'active or uncertain attempts still require verified stop evidence', 5)
            require(not any(p.stem != rid for p in (self.coord / 'requests').glob('*.json')), 'resolve incomplete requests before clock reconciliation', 5)
            # A retry must never bless a later boot/jump using an earlier audit.
            if 'clock_stamp' not in self.current:
                self.current['clock_stamp'] = {'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'wall': time.time(), 'boot': clock()}
                self.current['previous_clock_stamp'] = load(self.coord / 'clock.json')
                self.save()
            stamp = self.current['clock_stamp']
            self.note(q, 'clock reconciled empty active set ' + json.dumps({'previous': self.current['previous_clock_stamp'], 'new': stamp}, sort_keys=True) + ' reason ' + q['reason'] + ' request ' + rid)
            put(self.coord / 'clock.json', stamp)
            return {'reconciled': True, 'clock': stamp}
        if op == 'resolve-request':
            target_id = ident(q['target_request'])
            pending = self.coord / 'requests' / (target_id + '.json')
            archived = self.coord / 'receipts' / pending.name
            target = load(pending if pending.exists() else archived)
            if target.get('response', {}).get('aborted_by') == rid:
                return {'resolved': target_id, 'disposition': 'aborted'}
            require(target['state'] not in {'done', 'applied'}, 'completed/applied requests must finish from their stored response', 3)
            original = target['request']
            require(original['op'] not in {'init', 'resolve-request'} and not (original['op'] == 'decide' and original.get('state') == 'landed'), 'cannot abort initialization or a landed decision; reconcile its recorded authority evidence', 5)
            require(original.get('attempt') and original.get('chunk'), 'resolution requires an attempt-scoped request', 5)
            evidence = q['evidence']
            require(q['reason'].strip() and evidence.get('verified') is True and evidence.get('kind') in {'group-empty', 'host-powered-off'} and evidence.get('attempt') == original['attempt'] and evidence.get('observed_at') and evidence.get('detail'), 'verified stop evidence required to abort uncertain work', 5)
            runs = [load(p) for p in (self.coord / 'runs').glob('*.json') if load(p)['attempt'] == original['attempt']]
            expected_hosts = {r['host'] for r in runs if not r.get('exited')} or {original['host']}
            require(expected_hosts == {evidence.get('host')}, 'stop evidence must cover every active run host', 5)
            c = self.ss('chunk', 'show', original['chunk'])
            require(c['status'] != 'done', 'git/sstate completion cannot be aborted', 5)
            self.note({'chunk': original['chunk']}, 'abort request ' + target_id + ' after verified stop: ' + q['reason'] + ' resolution ' + rid)
            path = self.attempt_path(original['attempt'])
            if path.exists():
                a = load(path)
            else:
                lease = c['lease']
                a = {'attempt': original['attempt'], 'chunk': original['chunk'], 'host': original['host'], 'actor': original['host'] + '-' + original['attempt'], 'lease': lease['id'] if lease else 0, 'claim_request': target_id}
            a.update(stopped=True, stop_evidence=evidence)
            put(path, a)
            put(self.slot_path(original['attempt']), {'attempt': original['attempt'], 'active': False})
            for run in runs:
                run.update(exited=True, exit_evidence=evidence)
                put(self.coord / 'runs' / (run['run_id'] + '.json'), run)
            queue_path = self.root / 'queue' / original['chunk'] / original['attempt']
            if (queue_path / 'request.json').exists():
                dp = queue_path / 'decision.json'
                old = load(dp) if dp.exists() else {'revision': 0}
                if old.get('request_id') != rid:
                    put(dp, {'state': 'rejected', 'revision': old['revision'] + 1, 'previous_revision': old['revision'], 'request_id': rid, 'actor': 'lead', 'reason': q['reason'], 'next_owner': 'lead', 'updated_at': self.current['created_at']})
            target.update(state='done', response={'error': 'aborted after verified stop: ' + q['reason'], 'exit': 5, 'aborted_by': rid, 'request_id': target_id})
            current = self.current
            self.current = target
            self.save()
            self.current = current
            self.checkpoint('resolved')
            return {'resolved': target_id, 'disposition': 'aborted'}
        if op == 'brief-put':
            b = base64.b64decode(q['content'], validate=True)
            m = q['manifest']
            require(m['sha256'] == digest(b), 'brief hash mismatch')
            chunk(m['chunk'], self.cfg)
            require(m['phase'] in {'build', 'review', 'repair'}, 'invalid phase')
            sha(m['base_sha'])
            for v in m.get('dependencies', {}).values():
                sha(v)
            p = self.root / 'briefs' / slug(q['id'])
            if not (p / 'brief.md').exists():
                self.file_effect()
            replace(p / 'brief.md', b, immutable=True)
            self.record(p / 'manifest.json', m)
            self.note(q, 'brief published ' + q['id'] + ' request ' + rid)
            return {'id': q['id'], 'manifest': m}
        if op == 'admit':
            require(q['phase'] in {'build', 'repair'}, 'invalid admission phase')
            host(q['target_host'], self.cfg)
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
                return {'attempt': aid, 'lease': a['lease'], 'actor': a['actor'], 'expires_at': a['expires_at'], 'ttl': self.cfg['ttl']}
            require(not self.reserved(q['chunk']), 'reserved for landing', 3)
            require(not any(a['chunk'] == q['chunk'] and not a.get('stopped') for a in self.active()), 'chunk held or quarantined; record stop evidence before takeover', 3)
            require(not self.clock_changed(), 'clock/reboot reconciliation required', 5)
            admission = load(self.coord / 'admissions' / (ident(q['admission']) + '.json'))
            require(admission['chunk'] == q['chunk'] and admission['host'] == q['host'] and admission['phase'] in {'build', 'repair'}, 'admission mismatch', 3)
            used = self.coord / 'consumed' / (q['admission'] + '.json')
            require(not used.exists() or load(used)['attempt'] == aid, 'admission already consumed', 3)
            slots = [load(p) for p in (self.coord / 'slots').glob('*.json')]
            require(sum(s['active'] for s in slots if s['attempt'] != aid) < self.cfg['slot_cap'], 'global build/repair budget exhausted', 3)
            require(Path(q['scope']).is_absolute(), 'absolute worktree scope required')
            actor = q['host'] + '-' + aid
            result = self.effect(['claim', '--ttl', str(self.cfg['ttl']) + 's', '--scope', q['scope'], q['chunk']], actor)
            l = result['lease']
            a = {'attempt': aid, 'chunk': q['chunk'], 'host': q['host'], 'scope': q['scope'], 'actor': actor, 'lease': l['id'], 'expires_at': l['expires_at'], 'claim_request': rid, 'admission': admission, 'stopped': False}
            self.record(used, {'attempt': aid, 'request': rid})
            self.record(self.slot_path(aid), {'attempt': aid, 'active': True, 'phase': admission['phase']})
            self.record(path, a)
            return {'attempt': aid, 'lease': l['id'], 'actor': actor, 'expires_at': l['expires_at'], 'ttl': self.cfg['ttl']}
        if op == 'heartbeat':
            a = self.attempt(q, live=not self.current['steps'])
            l = self.effect(['heartbeat', '--ttl', str(self.cfg['ttl']) + 's', q['chunk']], a['actor'])
            return {'attempt': a['attempt'], 'lease': l['id'], 'expires_at': l['expires_at'], 'ttl': self.cfg['ttl']}
        if op == 'note':
            require(len(q['text']) <= 8000, 'note too long')
            return {'event': self.note(q, q['host'] + ': ' + q['text'] + ' [request ' + rid + ']', q['host'])}
        if op == 'run-begin':
            # An incomplete audit is not permission to launch after lease loss.
            a = self.attempt(q)
            require(Path(q['scope']).is_absolute() and a['attempt'][:8] in q['branch'], 'worktree/branch scope mismatch', 3)
            require(q['phase'] in {'build', 'repair', 'review'}, 'invalid phase')
            brief = self.read({'op': 'brief-get', 'id': q['brief']})['manifest']
            require(brief['chunk'] == q['chunk'] and brief['phase'] == q['phase'], 'brief binding mismatch')
            require(brief['base_sha'] == q['base_sha'] and brief.get('dependencies', {}) == a['admission']['dependencies'], 'base/dependency binding mismatch', 5)
            existing = [load(p) for p in (self.coord / 'runs').glob('*.json')]
            require(not any(r['attempt'] == q['attempt'] and not r.get('exited') and r['run_id'] != q['run_id'] for r in existing), 'attempt already has active worker', 3)
            require(not any(r.get('host') == q['host'] and r.get('scope') == q['scope'] and r['run_id'] != q['run_id'] for r in existing), 'each worker needs a fresh worktree', 3)
            if q['phase'] == a['admission']['phase'] and not any(r['attempt'] == q['attempt'] for r in existing):
                require(q['scope'] == a['scope'] and q['host'] == a['host'], 'initial admission scope/host mismatch', 3)
            slot = load(self.slot_path(q['attempt']))
            if q['phase'] != 'review':
                if not slot['active']:
                    admission = load(self.coord / 'admissions' / (ident(q.get('admission', '')) + '.json'))
                    require(admission['chunk'] == q['chunk'] and admission['host'] == q['host'] and admission['phase'] == q['phase'], 'fresh repair admission required', 3)
                    used = self.coord / 'consumed' / (admission['id'] + '.json')
                    require(not used.exists() or load(used).get('request') == rid, 'admission already used', 3)
                    require(sum(load(p)['active'] for p in (self.coord / 'slots').glob('*.json')) < self.cfg['slot_cap'], 'global budget exhausted', 3)
                    self.record(used, {'request': rid, 'attempt': q['attempt']})
                    put(self.slot_path(q['attempt']), {'attempt': q['attempt'], 'active': True, 'phase': q['phase']})
                else:
                    require(slot['phase'] == q['phase'], 'admission phase mismatch', 3)
            else:
                require(not slot['active'], 'build/repair must exit before review', 3)
            self.record(self.coord / 'runs' / (slug(q['run_id']) + '.json'), {**q, 'exited': False})
            self.note(q, 'run started ' + q['run_id'] + ' request ' + rid, a['actor'])
            return {'authorized': True, 'ttl': self.cfg['ttl']}
        if op == 'run-exit':
            a = self.attempt(q, live=False)
            p = self.coord / 'runs' / (slug(q['run_id']) + '.json')
            run = load(p)
            require(run['attempt'] == q['attempt'] and run['host'] == q['host'] and q['group_empty'] is True, 'verified empty group required', 5)
            self.file_effect()
            run.update(exited=True, exit_evidence=q['evidence'])
            put(p, run)
            put(self.slot_path(a['attempt']), {'attempt': a['attempt'], 'active': False})
            self.note(q, 'group stopped ' + q['run_id'] + ' request ' + rid, a['actor'])
            return {'stopped': True}
        if op in {'stop', 'recover'}:
            a = self.attempt(q, live=False)
            if op == 'recover':
                require(q['host'] == self.cfg['authority'], 'lead only', 3)
            evidence = q['evidence']
            require(evidence.get('verified') is True and evidence.get('kind') in {'group-empty', 'host-powered-off'}, 'verified group-empty or host-powered-off evidence required', 5)
            attempt_runs = [load(p) for p in (self.coord / 'runs').glob('*.json') if load(p)['attempt'] == a['attempt']]
            expected_hosts = {run['host'] for run in attempt_runs if not run.get('exited')} or {a['host']}
            if op == 'stop':
                require(all(run.get('exited') for run in attempt_runs), 'every worker exit must be observed before stopping the chain', 5)
                expected_hosts = {q['host']}
            require(evidence.get('attempt') == a['attempt'] and expected_hosts == {evidence.get('host')} and evidence.get('observed_at') and evidence.get('detail'), 'stop evidence binding incomplete', 5)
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
            return {'stopped': True, 'attempt': a['attempt']}
        if op == 'snapshot':
            a = self.attempt(q, live=False)
            run = load(self.coord / 'runs' / (slug(q['run_id']) + '.json'))
            require(run['attempt'] == a['attempt'], 'run binding mismatch')
            require(isinstance(q['seq'], int) and q['seq'] >= 0, 'invalid snapshot sequence')
            dt.datetime.fromisoformat(q['status']['observed_at'].replace('Z', '+00:00'))
            require(q['status']['seq'] == q['seq'], 'snapshot sequence binding mismatch')
            require(run['host'] == q['host'], 'run producing host mismatch', 3)
            p = self.root / 'runs' / q['host'] / a['attempt'] / q['run_id'] / 'snapshots' / str(q['seq'])
            existing = [int(x.name) for x in p.parent.glob('[0-9]*') if x.is_dir()]
            require(len(q.get('tail', '').encode()) <= 65536, 'tail too large')
            self.record(p / 'status.json', q['status'])
            replace(p / 'tail.txt', q.get('tail', '').encode(), immutable=True)
            return {'seq': q['seq'], 'observation_utc': q['status']['observed_at']}
        if op == 'upload-prepare':
            p = safe(self.root / 'incoming' / host(q['host'], self.cfg) / ident(q['upload_id']))
            p.mkdir(parents=True, exist_ok=True)
            return {'incoming': str(p)}
        if op == 'upload':
            return self.upload(q)
        if op == 'enqueue':
            qp = self.root / 'queue' / q['chunk'] / ident(q['attempt']) / 'request.json'
            replay = qp.exists() and load(qp) == q['request']
            a = self.attempt(q, live=not replay)
            r = q['request']
            registered = [load(p) for p in (self.coord / 'runs').glob('*.json') if load(p)['attempt'] == a['attempt']]
            require(registered and all(run.get('exited') is True for run in registered), 'every worker must have observed exit before enqueue', 5)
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
                p = self.root / 'runs' / host(item['host'], self.cfg) / ident(item['attempt']) / slug(item['run_id']) / 'final'
                m = load(p / 'manifest.json')
                require(digest((p / 'manifest.json').read_bytes()) == item['manifest_sha256'], 'artifact manifest hash mismatch', 5)
                self.validate_final(p, m)
                gate = self.cfg['evidence']['gates']
                meta, ex, gates = load(p / 'run.json'), load(p / 'exit.json'), load(p / gate['file'])
                self.validate_agent_work(p, repo, r['head_sha'])
                require(ex.get('group_empty') is True, 'empty worker group evidence required', 5)
                require(meta['attempt'] == a['attempt'] and meta['head_sha'] == r['head_sha'] and meta['base_sha'] == r['base_sha'] and ex['code'] == 0, 'failed/wrong-SHA run evidence', 5)
                require(gates[gate['sha_field']] == r['head_sha'] and gates[gate['commands_field']] and all(x[gate['exit_field']] == gate['success_exit'] and x[gate['command_field']] and x[gate['log_field']] for x in gates[gate['commands_field']]), 'gates incomplete or failed', 5)
                require(meta['run_id'] == item['run_id'] and meta['host'] == item['host'] and meta['chunk'] == q['chunk'], 'artifact run binding mismatch', 5)
                artifact_brief = self.read({'op': 'brief-get', 'id': meta['brief_id']})['manifest']
                require(artifact_brief['sha256'] == meta['brief_sha256'] and artifact_brief['chunk'] == q['chunk'] and artifact_brief['phase'] == meta['phase'] and artifact_brief['base_sha'] == r['base_sha'] and artifact_brief.get('dependencies', {}) == r['dependencies'], 'artifact brief phase/base/dependency mismatch', 5)
                require(digest((p / 'brief.md').read_bytes()) == meta['brief_sha256'], 'actual brief bytes mismatch', 5)
                for dep_sha in r['dependencies'].values():
                    sha(dep_sha)
                    require(process(['git', '-C', repo, 'merge-base', '--is-ancestor', dep_sha, r['head_sha']]).returncode == 0, 'pinned dependency absent from submitted head', 5)
                runs[item['run_id']] = (p, meta)
            if self.cfg['evidence']['agent_work']['required']:
                require({run['run_id'] for run in registered} <= set(runs), 'agent_work evidence required for every registered run', 5)
            require(any(meta['phase'] in {'build', 'repair'} for _, meta in runs.values()), 'successful build/repair artifact required', 5)
            build_meta = [meta for _, meta in runs.values() if meta['phase'] in {'build', 'repair'}]
            require(any(meta['brief_sha256'] == r['brief_sha256'] for meta in build_meta), 'submitted producing brief mismatch', 5)
            builder_family = seat_family(r['builder_seat'], self.cfg)
            require(r['builder_company'] == seat_company(builder_family, self.cfg), 'builder company/seat family mismatch', 5)
            require(all(seat_family(meta['seat'], self.cfg) == builder_family and meta['company'] == r['builder_company'] for meta in build_meta), 'builder seat/company evidence mismatch', 5)
            reviews = r['reviews']
            require(reviews and r['artifacts'], 'review evidence required', 5)
            for review in reviews:
                require(review['run_id'] in runs, 'review artifact missing', 5)
                p, meta = runs[review['run_id']]
                review_schema = self.cfg['evidence']['review']
                require(load(p / review_schema['file']) == review, 'structured review metadata mismatch', 5)
                require(review[review_schema['sha_field']] == r['head_sha'] and review[review_schema['verdict_field']] in review_schema['accepted_verdicts'], 'exact-SHA accepted review verdict required', 5)
                reviewer_family = seat_family(review['seat'], self.cfg)
                require(review['company'] == seat_company(reviewer_family, self.cfg), 'review company/seat family mismatch', 5)
                pairing = self.cfg['evidence']['review_pairing']
                exceptions = pairing['exceptions']
                require((reviewer_family in exceptions[builder_family]) if builder_family in exceptions else (not pairing['different_company'] or review['company'] != r['builder_company']), 'review pairing invalid', 5)
                require(seat_family(meta['seat'], self.cfg) == reviewer_family and meta['company'] == review['company'], 'review seat/company binding mismatch', 5)
                require(meta['phase'] == 'review', 'review phase metadata invalid', 5)
            p = self.root / 'queue' / q['chunk'] / q['attempt']
            self.record(p / 'request.json', r)
            self.effect(['review', q['chunk']], a['actor'])
            # A recorded queue reservation wins over claims even across a crash here.
            self.effect(['release', '--message', 'reserved for landing ' + rid, q['chunk']], a['actor'])
            put(self.slot_path(a['attempt']), {'attempt': a['attempt'], 'active': False})
            a.update(stopped=True, stop_evidence={'kind': 'all-runs-exited', 'run_ids': [run['run_id'] for run in registered], 'observed_at': self.current['created_at']})
            put(self.attempt_path(a['attempt']), a)
            return {'state': 'pending', 'attempt': a['attempt'], 'lease': a['lease']}
        if op == 'decide':
            p = self.root / 'queue' / q['chunk'] / ident(q['attempt'])
            r = load(p / 'request.json')
            dp = p / 'decision.json'
            old = load(dp) if dp.exists() else {'revision': 0, 'state': 'pending'}
            if old.get('request_id') == rid:
                return old
            require(old['revision'] == q['expected_revision'], 'decision revision conflict', 3)
            require(old['state'] not in {'landed', 'rejected'}, 'landed/rejected decisions are terminal; rework needs a fresh attempt', 3)
            require(q['state'] in {'pending', 'held', 'rejected', 'landed'} and q['reason'].strip(), 'invalid decision')
            if q['state'] == 'rejected':
                require(q.get('next_owner'), 'rejection requires next owner')
            if q['state'] == 'landed':
                sha(q['merge'])
                verification = q['verification']
                require(verification['origin_main_sha'] == q['merge'] and verification['verified_at'] and verification['evidence'], 'origin/main verification evidence required', 5)
                repo = self.cfg['repository']
                current_origin = git(repo, 'rev-parse', 'refs/remotes/origin/main')
                require(process(['git', '-C', repo, 'merge-base', '--is-ancestor', q['merge'], current_origin]).returncode == 0, 'merge is absent from observed origin/main', 5)
                result = process(['git', '-C', repo, 'merge-base', '--is-ancestor', r['head_sha'], q['merge']])
                require(result.returncode == 0, 'submitted head is not in merge', 5)
                chunks = {c['slug']: c for c in self.ss('status')['chunks']}
                plan = load(self.root / 'plan.json')
                spec = next(c for c in plan['chunks'] if c['id'] == q['chunk'])
                for dep in set(spec.get('depends_on', []) + spec.get('landing_requires', [])):
                    require(chunks[dep]['status'] == 'done', 'landing dependency not landed: ' + dep, 5)
                actor = 'lead-' + rid
                self.effect(['claim', '--ttl', str(self.cfg['control_ttl']) + 's', q['chunk']], actor)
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
        require(set(self.cfg['evidence']['required_files']) <= names <= set(self.cfg['evidence']['allowed_files']), 'artifact inventory incomplete or unexpected', 5)
        actual = {p.name for p in directory.iterdir()}
        require(actual <= names | {'manifest.json'} and names <= actual, 'unexpected or missing upload path', 5)
        for name, v in m['files'].items():
            p = safe(directory / name)
            require(p.is_file() and stat.S_ISREG(p.stat().st_mode), 'nonregular artifact', 5)
            require(p.stat().st_size <= 64 * 1024 * 1024, 'artifact exceeds 64 MiB limit', 5)
            b = p.read_bytes()
            require(b'DSA_FIXTURE_SECRET_' not in b and b'MSTATE_FIXTURE_SECRET_' not in b, 'unsanitized fixture secret marker', 5)
            require(len(b) == v['bytes'] and digest(b) == v['sha256'], 'artifact checksum mismatch: ' + name, 5)
        require((directory / 'result.md').stat().st_size > 0, 'empty result report', 5)

    def upload(self, q):
        a = self.attempt(q, live=False)
        run_id = slug(q['run_id'])
        run = load(self.coord / 'runs' / (run_id + '.json'))
        require(run['attempt'] == a['attempt'], 'upload run mismatch', 5)
        require(run['host'] == q['host'], 'upload producing host mismatch', 3)
        incoming = self.root / 'incoming' / q['host'] / ident(q['upload_id'])
        final = self.root / 'runs' / q['host'] / a['attempt'] / run_id / 'final'
        if final.exists():
            require(load(final / 'manifest.json') == q['manifest'], 'changed duplicate upload', 3)
            self.validate_final(final, q['manifest'])
            self.note(q, 'artifacts promoted ' + run_id + ' request ' + q['request_id'], a['actor'])
            return {'promoted': True, 'manifest_sha256': digest((final / 'manifest.json').read_bytes())}
        self.validate_final(incoming, q['manifest'])
        meta = load(incoming / 'run.json')
        require(meta['attempt'] == a['attempt'] and meta['run_id'] == run_id and meta['host'] == q['host'] and meta['chunk'] == a['chunk'], 'artifact run identity mismatch', 5)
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
        replace(p / 'BOARD.md', ('# ' + self.cfg.get('board_title', 'Work board') + '\n\nAuthority UTC: ' + status['authority_utc'] + '\nEvent watermark: ' + str(status['event_watermark']) + '\n\n' + '\n'.join(c['slug'] + ': ' + c['status'] + ('; ' + c['lease']['holder'] + '; expires ' + c['lease']['expires_at'] if c['lease'] else '') for c in status['chunks']) + '\n').encode())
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
        self.cfg = normalize(cfg)
        self.local = Path(cfg['local_root'])

    def ssh(self):
        return ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=10', '-o', 'UserKnownHostsFile=' + os.path.expanduser(self.cfg['known_hosts']), self.cfg['destination']]

    def rpc(self, q):
        q = dict(q, host=self.cfg['host'])
        if self.cfg.get('test_session'):
            q['test_session'] = ident(self.cfg['test_session'])
        if q['op'] not in READS:
            q.setdefault('request_id', str(uuid.uuid4()))
            put(self.local / 'client-requests' / (q['request_id'] + '.json'), q, immutable=True)
        try:
            return self.send(q)
        except Error as e:
            e.request_id = q.get('request_id')
            raise

    def send(self, q):
        if self.cfg['host'] == self.cfg['authority']:
            result = Authority(self.cfg).handle(q)
        else:
            require(q['op'] not in LEAD, 'lead operation refused from worker', 3)
            command = shlex.join(self.cfg['remote_command'])
            if self.cfg.get('test_session'):
                command = shlex.join([self.cfg['remote_command'][0], 'serve-test-stdio'])
            r = process(self.ssh() + [command], input=data(q), timeout=30)
            try:
                result = json.loads(r.stdout)
            except ValueError:
                raise Error('authority unavailable; request retained for retry', 4)
            if r.returncode:
                raise Error(result.get('error', 'authority unavailable'), result.get('exit', 4), result.get('detail'), receipt=result)
        if isinstance(result, dict) and 'error' in result:
            raise Error(result['error'], result['exit'], result.get('detail'), receipt=result)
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
        results, errors, blocked_attempts = [], [], set()
        def priority(path):
            try:
                return ({'run-exit': 0, 'stop': 1, 'upload': 2}.get(load(path)['op'], 3), path.name)
            except (OSError, ValueError, KeyError):
                return (3, path.name)
        for p in sorted((self.local / 'outbox').glob('*/request.json'), key=priority):
            q = {}
            try:
                q = load(p)
                if q['op'] == 'stop' and q.get('attempt') in blocked_attempts:
                    errors.append({'path': str(p), 'error': 'waiting for observed run exit', 'exit': 5})
                    continue
                if q['op'] == 'upload':
                    self.transfer(p.parent / 'files', q['manifest'], q['upload_id'])
                result = self.deliver(q)
                results.append(result)
            except (Error, OSError, ValueError, KeyError) as e:
                if q.get('op') == 'run-exit':
                    blocked_attempts.add(q.get('attempt'))
                errors.append({'path': str(p), 'error': str(e), 'exit': getattr(e, 'code', 1)})
        status = self.rpc({'op': 'status'})
        for name in status.get('brief_ids', []):
            self.brief(name)
        events = self.rpc({'op': 'events', 'after': 0})
        generation = str(uuid.uuid4())
        p = self.local / 'cache' / generation
        put(p / 'status.json', status)
        put(p / 'events.json', events)
        board = '# ' + self.cfg.get('cache_title', 'Cached work board') + '\n\nAuthority UTC: ' + status['authority_utc'] + '\nEvent watermark: ' + str(status['event_watermark']) + '\n\n'
        board += '\n'.join(c['slug'] + ': ' + c['status'] for c in status['chunks']) + '\n'
        replace(p / 'BOARD.md', board.encode())
        replace(p / 'QUEUE.md', ('# Cached queue\n\n' + json.dumps(status['queue'], indent=2) + '\n').encode())
        put(self.local / 'cache' / 'current.json', {'generation': generation, 'received_at': utc()})
        return {'synced': not errors, 'outbox_errors': errors, 'outbox_receipts': results, 'event_watermark': status['event_watermark'], 'authority_utc': status['authority_utc']}

    def cached(self):
        pointer = load(self.local / 'cache' / 'current.json')
        s = load(self.local / 'cache' / pointer['generation'] / 'status.json')
        age = (dt.datetime.now(dt.timezone.utc) - dt.datetime.fromisoformat(s['authority_utc'].replace('Z', '+00:00'))).total_seconds()
        return dict(s, cached=True, age_seconds=max(0, age), warning='Cached observation; never a grant or proof of liveness')

    def transfer(self, directory, manifest, upload_id):
        # Validate locally before any network write. No recursive scp, only allowlisted names.
        Authority(self.cfg).validate_final(directory, manifest)
        dest = Path(self.cfg['root']) / 'incoming' / self.cfg['host'] / ident(upload_id)
        if self.cfg['host'] == self.cfg['authority']:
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
            require(name in self.cfg['evidence']['allowed_files'], 'unexpected artifact path', 5)
            source = safe(directory / name)
            replace(outbox / 'files' / name, source.read_bytes(), immutable=True)
        put(outbox / 'request.json', q, immutable=True)
        self.transfer(outbox / 'files', q['manifest'], q['upload_id'])
        result = self.rpc(q)
        put(outbox / 'receipt.json', result)
        (outbox / 'request.json').unlink()
        return result

    def pending(self, q):
        q.setdefault('request_id', str(uuid.uuid4()))
        p = self.local / 'outbox' / q['request_id'] / 'request.json'
        put(p, q, immutable=True)
        return p

    def deliver(self, q):
        p = self.pending(q)
        try:
            result = self.rpc(q)
        except Error as e:
            receipt = e.receipt or {}
            # Match the actual wire payload, including host/test-session fields.
            wire = dict(q, host=self.cfg['host'])
            if self.cfg.get('test_session'):
                wire['test_session'] = ident(self.cfg['test_session'])
            if (receipt.get('request_state') == 'rejected'
                    and receipt.get('request_id') == q['request_id']
                    and receipt.get('request_digest') == digest(data(wire))):
                put(p.with_name('receipt.json'), {'request': wire, 'response': receipt})
                p.unlink(missing_ok=True)
            raise
        put(p.with_name('receipt.json'), result)
        p.unlink(missing_ok=True)
        return result

    def deferred(self, q):
        try:
            return self.deliver(q)
        except Error:
            return {'retained_in_outbox': (self.local / 'outbox' / q['request_id'] / 'request.json').exists()}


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


def descendants(parent):
    found = set()
    pending = [parent]
    while pending:
        pid = pending.pop()
        for task in Path('/proc', str(pid), 'task').glob('[0-9]*/children'):
            try:
                for value in task.read_text().split():
                    child = int(value)
                    if child not in found:
                        found.add(child)
                        pending.append(child)
            except OSError:
                pass
    return found


def kill_descendants(parent, pgid, deadline):
    # Subreaping preserves ancestry across double-fork and setsid. Re-scan after
    # TERM, KILL and adoption, until every child has exited and been reaped.
    grace = min(3, max(0, deadline - clock() - .1))
    until = clock() + grace
    while True:
        children = descendants(parent)
        if not children:
            return empty_group(pgid)
        sig = signal.SIGTERM if clock() < until else signal.SIGKILL
        for pid in children:
            with contextlib.suppress(ProcessLookupError):
                os.kill(pid, sig)
        reap()
        if not descendants(parent):
            return empty_group(pgid)
        if clock() > max(deadline, until) + 2:
            return False
        time.sleep(.02)


def observation(directory, state, identity=None):
    lock = safe(directory / '.snapshots.lock')
    with open(lock, 'a') as f:
        fcntl.flock(f, fcntl.LOCK_EX)
        seq = max([int(p.name) for p in (directory / 'snapshots').glob('[0-9]*')] + [0]) + 1
        status = {'observed_at': utc(), 'state': state, 'seq': seq, 'identity': identity}
        put(directory / 'snapshots' / str(seq) / 'status.json', status)
        return seq, status


def guardian(read_fd, write_fd, argv, cwd, directory, deadline, cleanup=None):
    """Finite watchdog, parent of the entire worker tree. EOF means supervisor died."""
    import ctypes
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
        os._exit(5)
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    started = utc()
    cleanup_window = min(5, max(.2, (deadline - clock()) / 3))
    reason, code, child = 'supervisor-died', 1, None
    def explicit_stop(sig, frame):
        nonlocal reason
        reason = 'explicit-stop'
        raise InterruptedError
    signal.signal(signal.SIGUSR1, explicit_stop)
    try:
        with open(directory / 'run.log', 'wb') as log:
            worker_env = dict(os.environ, MSTATE_RUN_DIR=str(directory), DSA_STATE_RUN_DIR=str(directory))
            child = subprocess.Popen(argv, cwd=cwd, stdout=log, stderr=subprocess.STDOUT, start_new_session=True, close_fds=True, env=worker_env, preexec_fn=lambda: signal.signal(signal.SIGTERM, signal.SIG_DFL))
            statline = Path('/proc/' + str(child.pid) + '/stat').read_text()
            guardian_stat = Path('/proc/self/stat').read_text()
            identity = {'guardian_pid': os.getpid(), 'guardian_start_ticks': guardian_stat[guardian_stat.rfind(')') + 2:].split()[19], 'pid': child.pid, 'pgid': child.pid, 'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(), 'start_ticks': statline[statline.rfind(')') + 2:].split()[19], 'host': os.uname().nodename, 'cwd': str(cwd)}
            try:
                os.write(write_fd, data({'started': identity}))
            except BrokenPipeError:
                raise InterruptedError
            pending = b''
            while True:
                result = child.poll()
                if result is not None:
                    code, reason = result, 'child-exit'
                    break
                if clock() >= deadline - cleanup_window:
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
        clean = kill_descendants(os.getpid(), child.pid, deadline) if child else True
        if child:
            with contextlib.suppress(ChildProcessError):
                child.wait(timeout=2)
        reap()
        ex = {'code': code, 'reason': reason, 'started_at': started, 'ended_at': utc(), 'group_empty': clean}
        if (directory / 'run.json').exists():
            meta = load(directory / 'run.json')
            try:
                meta['head_sha'] = git(cwd, 'rev-parse', 'HEAD')
                meta['branch'] = git(cwd, 'symbolic-ref', '--short', 'HEAD')
                meta['ended_at'] = ex['ended_at']
                put(directory / 'run.json', meta)
            except Error:
                ex['metadata_incomplete'] = True
        if not (directory / 'result.md').exists():
            replace(directory / 'result.md', ('Run finished: ' + reason + '; exit ' + str(code) + '. Worker did not supply a report.\n').encode())
        gate = cleanup['gate_schema'] if cleanup else load(instance_path())['evidence']['gates']
        if not (directory / gate['file']).exists():
            put(directory / gate['file'], {gate['sha_field']: '', gate['commands_field']: [], 'incomplete': True})
        records = []
        if cleanup and clean:
            common = cleanup['common']
            evidence = {'kind': 'group-empty', 'verified': True, 'attempt': common['attempt'], 'host': cleanup['host'], 'observed_at': ex['ended_at'], 'detail': {'exit': ex, 'identity': identity if child else None}}
            records = [{'op': 'run-exit', **common, 'run_id': cleanup['run_id'], 'group_empty': True, 'evidence': evidence, 'request_id': cleanup['exit_request']}]
            if reason != 'child-exit' or code != 0:
                records.append({'op': 'stop', **common, 'reason': reason, 'evidence': evidence, 'request_id': cleanup['stop_request']})
            # Publish the exact UUID/payload before exit.json becomes visible.
            put(directory / 'exit-request.json', records[0], immutable=True)
        put(directory / 'exit.json', ex)
        if records:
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
    chunk, run_id = globals()['chunk'](args.chunk, cfg), slug(args.run_id)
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
    margin = cfg.get('test_margin', cfg['safety_margin'])
    require(0 < margin < ttl, 'safety margin must be below TTL', 5)
    deadline = send + ttl - margin
    begin = client.rpc({'op': 'run-begin', **common, 'phase': args.phase, 'run_id': run_id, 'brief': args.brief, 'base_sha': base, 'head_sha': head, 'branch': branch, 'scope': str(scope), 'admission': args.admission})
    require(clock() < deadline and begin['authorized'], 'launch response arrived after safe deadline', 5)
    directory.mkdir(parents=True)
    replace(directory / 'brief.md', (bp / 'brief.md').read_bytes())
    # Launcher has explicit argv only. Environment is never captured.
    replace(directory / 'launch.sh', ('#!/bin/sh\ncd ' + shlex.quote(str(scope)) + '\nexec ' + shlex.join(argv) + '\n').encode())
    meta = {**common, 'run_id': run_id, 'host': cfg['host'], 'seat': args.seat, 'company': args.company, 'phase': args.phase, 'branch': branch, 'head_sha': head, 'base_sha': base, 'worktree': str(scope), 'brief_sha256': manifest['sha256'], 'brief_id': args.brief, 'started_at': utc()}
    put(directory / 'run.json', meta)
    # The watchdog and worker inherit no ambient secret-bearing environment overrides.
    read_control, write_control = os.pipe()
    read_reply, write_reply = os.pipe()
    cleanup = {'gate_schema': cfg['evidence']['gates'], 'common': common, 'run_id': run_id, 'host': cfg['host'], 'local': str(client.local), 'exit_request': str(uuid.uuid4()), 'stop_request': str(uuid.uuid4())}
    pid = os.fork()
    if pid == 0:
        os.close(write_control); os.close(read_reply)
        guardian(read_control, write_reply, argv, scope, directory, deadline, cleanup)
    os.close(read_control); os.close(write_reply)
    def control(message):
        try:
            os.write(write_control, data(message))
            return True
        except BrokenPipeError:
            return False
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
                control({'stop': stop_reason[-1]})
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
                        control({'stop': 'late-heartbeat-response'})
                    else:
                        deadline = sent + reply['ttl'] - margin
                        control({'deadline': deadline})
                        failed = False
                except Error:
                    # No new shared writes after a failed renewal; watchdog retains finite deadline.
                    failed = True
                last = clock()
                if not failed and clock() < deadline:
                    seq, observed = observation(directory, 'running', identity)
                    try:
                        client.rpc({'op': 'snapshot', **common, 'run_id': run_id, 'seq': seq, 'status': observed, 'tail': (directory / 'run.log').read_bytes()[-32768:].decode(errors='replace')})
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
            if key == 'stop_request' and (client.local / 'outbox' / cleanup['exit_request'] / 'request.json').exists():
                continue
            client.deferred(load(p))
    return {'run_id': run_id, 'directory': str(directory), 'exit': ex}


def configuration(path):
    default = Path.home() / '.config/mstate/config.json'
    if Path(sys.argv[0]).name.startswith('dsa-state'):
        default = Path.home() / '.config/dsa-state/config.json'
    path = path or os.environ.get('MSTATE_CONFIG') or os.environ.get('DSA_STATE_CONFIG', str(default))
    return normalize(load(path))


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--config')
    p.add_argument('--json', action='store_true')
    p.add_argument('--request-id')
    sub = p.add_subparsers(dest='command', required=True)
    server = sub.add_parser('serve-stdio')
    server.add_argument('--peer', help='worker identity bound by the configured SSH command')
    sub.add_parser('serve-test-stdio', help='isolated fictional /tmp endpoint; never production state')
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
            s.add_argument('--phase', choices=['build', 'review', 'repair'], required=True); s.add_argument('--run-id', required=True); s.add_argument('--brief', required=True); s.add_argument('--admission'); s.add_argument('--seat', default='unspecified'); s.add_argument('--company', default='unspecified')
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
    for op in ['queue', 'sync', 'export']:
        sub.add_parser(op)
    s = sub.add_parser('reconcile-clock'); s.add_argument('--reason', required=True)
    s = sub.add_parser('doctor'); s.add_argument('--resolve'); s.add_argument('--evidence'); s.add_argument('--reason')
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
        if args.command == 'serve-test-stdio':
            content = sys.stdin.buffer.read(2 * 1024 * 1024 + 1)
            require(len(content) <= 2 * 1024 * 1024, 'RPC payload exceeds limit')
            q = json.loads(content)
            session = ident(q['test_session'])
            cfg = {'host': 'vm1', 'root': '/tmp/dsa-state-tests/' + session + '/authority', 'plan': 'fictional', 'sstate': '/root/.local/bin/sstate', 'sstate_revision': legacy_instance()['sstate_revision'], 'ttl': 10, 'test_margin': 1}
            q['host'] = 'lab'
            result = Authority(cfg).handle(q)
        else:
            cfg = configuration(args.config)
        if args.command == 'serve-stdio':
            require(cfg['host'] == cfg['authority'], 'authority-only handler', 3)
            content = sys.stdin.buffer.read(2 * 1024 * 1024 + 1)
            require(len(content) <= 2 * 1024 * 1024, 'RPC payload exceeds limit')
            q = json.loads(content)
            workers = [h for h, spec in cfg['hosts'].items() if spec['role'] == 'worker']
            require(args.peer or len(workers) == 1, 'explicit --peer required with multiple workers', 3)
            peer = args.peer or cfg.get('remote_peer')
            require(peer != cfg['authority'] and peer in cfg['hosts'], 'configured worker peer required', 3)
            q['host'] = peer
            result = Authority(cfg).handle(q)
        elif args.command != 'serve-test-stdio':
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
            if op == 'doctor':
                if q.pop('resolve', None):
                    require(args.evidence and args.reason, 'doctor --resolve requires evidence and reason', 2)
                    q.update(op='resolve-request', target_request=args.resolve, evidence=load(args.evidence))
                else:
                    q.pop('evidence', None); q.pop('reason', None)
            if op == 'init':
                q['manifest'] = load(q.pop('plan_file'))
            if op == 'admit':
                q['deps'] = load(q['deps'])
            if op == 'enqueue':
                q['request'] = load(q['request'])
            local_exits = []
            if op in {'stop', 'recover'}:
                require(q['reason'].strip(), 'reason required', 2)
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
                            guardian_path = Path('/proc') / str(identity['guardian_pid'])
                            if not path.with_name('exit.json').exists() and guardian_path.exists():
                                text = (guardian_path / 'stat').read_text()
                                current_start = text[text.rfind(')') + 2:].split()[19]
                                require(identity['boot_id'] == Path('/proc/sys/kernel/random/boot_id').read_text().strip() and current_start == identity['guardian_start_ticks'] and str((guardian_path / 'cwd').resolve()) == identity['cwd'], 'watchdog identity mismatch; manual recovery needed', 5)
                                os.kill(identity['guardian_pid'], signal.SIGUSR1)
                                until = clock() + 5
                                while clock() < until and not path.with_name('exit.json').exists():
                                    time.sleep(.05)
                            require(path.with_name('exit.json').exists() and load(path.with_name('exit.json')).get('group_empty') is True, 'tracked descendant cleanup unverified; recover explicitly', 5)
                            require(empty_group(identity['pgid']), 'worker process group is not empty', 5)
                            # Older runs can already have the intent in the outbox.
                            intent = path.with_name('exit-request.json')
                            until = clock() + 5
                            while True:
                                exits = []
                                paths = [intent] if intent.exists() else (c.local / 'outbox').glob('*/request.json')
                                for candidate in paths:
                                    try:
                                        exits.append(load(candidate))
                                    except FileNotFoundError:
                                        # A concurrent sender may acknowledge and unlink it.
                                        continue
                                exits = [e for e in exits if e.get('op') == 'run-exit' and e.get('run_id') == meta['run_id'] and e.get('attempt') == meta['attempt']]
                                if exits or clock() >= until:
                                    break
                                time.sleep(.05)
                            require(len(exits) == 1, 'persisted worker exit intent missing; sync or recover explicitly', 5)
                            exit_q = exits[0]
                            evidence = exit_q.get('evidence', {})
                            require(all(exit_q.get(k) == meta[k] for k in ['chunk', 'attempt', 'lease', 'run_id']) and meta['chunk'] == q['chunk'] and meta['host'] == cfg['host'] and exit_q.get('group_empty') is True and evidence.get('host') == cfg['host'] and evidence.get('detail') == {'exit': load(path.with_name('exit.json')), 'identity': identity}, 'persisted worker exit binding mismatch', 5)
                            local_exits.append(exit_q)
                            candidates.append(identity)
                    require(candidates, 'no verified local run; supply evidence', 5)
                    q['evidence'] = {'kind': 'group-empty', 'verified': True, 'attempt': q['attempt'], 'host': cfg['host'], 'observed_at': utc(), 'detail': candidates}
            if local_exits:
                for exit_q in local_exits:
                    c.pending(exit_q)
                c.pending(q)
                for exit_q in local_exits:
                    c.deliver(exit_q)
            if op == 'decide' and q.get('verification'):
                q['verification'] = load(q['verification'])
            if op == 'gate':
                require(worker, 'gate command requires argv after --', 2)
                lockpath = safe(cfg.get('gates_lock', str(Path(cfg['local_root']) / 'gates.lock')))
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
                    seq, observed = observation(directory, 'observation')
                    q.update(seq=seq, status=observed, tail=(directory / 'run.log').read_bytes()[-32768:].decode(errors='replace'))
                    result = c.rpc(q)
            elif local_exits:
                result = c.deliver(q)
            elif not (op == 'brief' and args.brief_command == 'get'):
                result = c.rpc(q)
        if isinstance(result, dict) and 'error' in result:
            raise Error(result['error'], result['exit'], result.get('detail'), receipt=result)
        print(json.dumps(result, sort_keys=True) if args.json or args.command in {'serve-stdio', 'serve-test-stdio'} else json.dumps(result, indent=2, sort_keys=True))
        if args.command == 'sync' and not result['synced']:
            return 5
        if args.command == 'run' and result['exit']['code'] != 0:
            return 1
        return 0
    except Error as e:
        print(json.dumps(e.receipt or {'error': str(e), 'exit': e.code, 'detail': e.detail, 'request_id': getattr(e, 'request_id', None)}))
        return e.code
    except (OSError, ValueError, KeyError, TypeError, AttributeError, StopIteration) as e:
        print(json.dumps({'error': str(e), 'exit': 1}))
        return 1

if __name__ == '__main__':
    sys.exit(main())
