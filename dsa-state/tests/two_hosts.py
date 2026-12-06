#!/usr/bin/env python3
"""Real SSH acceptance using only fresh /tmp roots and fictional chunks."""
import concurrent.futures
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import uuid

spec = importlib.util.spec_from_file_location('dsa', Path(__file__).resolve().parents[1] / 'dsa-state.py')
d = importlib.util.module_from_spec(spec); spec.loader.exec_module(d)
SSH = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'UserKnownHostsFile=/root/.ssh/known_hosts_lab', '-o', 'ConnectTimeout=10', 'nick@100.70.66.48']
SCP = ['scp', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'UserKnownHostsFile=/root/.ssh/known_hosts_lab']

def run(argv, **kw):
    r = subprocess.run(argv, capture_output=True, timeout=60, **kw)
    if r.returncode:
        raise RuntimeError(str(argv) + ': ' + r.stderr.decode() + r.stdout.decode())
    return r.stdout.decode()

def uid():
    return str(uuid.uuid4())

def main():
    temp = Path(tempfile.mkdtemp(prefix='dsa-two-hosts-'))
    config = Path.home() / '.config/dsa-state/config.json'
    config.parent.mkdir(parents=True, exist_ok=True)
    previous = config.read_bytes() if config.exists() else None
    cfg = {'host': 'vm1', 'root': str(temp / 'authority'), 'local_root': str(temp / 'vm-client'), 'sstate': '/root/.local/bin/sstate', 'sstate_revision': run(['git', 'rev-parse', 'HEAD']).strip(), 'plan': 'fictional', 'ttl': 10, 'test_margin': 2, 'renew_interval': .3}
    d.put(config, cfg)
    a = d.Authority(cfg)
    def q(op, **kw):
        return a.handle(dict(op=op, host='vm1', request_id=uid(), **kw))
    labconfig = {'host': 'lab', 'root': cfg['root'], 'local_root': '/tmp/' + temp.name + '-lab', 'destination': 'root@100.104.41.44', 'known_hosts': '~/.ssh/known_hosts_vm1', 'test_margin': 2, 'renew_interval': .3}
    # Use a test-only config path on the lab, leaving its installed config alone.
    labfile = '/tmp/' + temp.name + '-config.json'
    run(SSH + ['python3 -c ' + __import__('shlex').quote('import json; open(' + repr(labfile) + ',"w").write(' + repr(json.dumps(labconfig)) + ')')])
    try:
        q('init', manifest={'plan': 'fictional', 'chunks': [{'id': 'race-' + str(i)} for i in range(4)] + [{'id': 'other'}]})
        race_script = '''import importlib.util,json,sys,time
spec=importlib.util.spec_from_file_location('d','/home/nick/.local/bin/dsa-state'); m=importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
c=m.Client(json.load(open(sys.argv[1])))
q=json.load(sys.stdin)
start=q.pop('start_at',0)
while time.time()<start: time.sleep(.01)
try:
 r=c.rpc(q); print(json.dumps({'code':0,'result':r}))
except m.Error as e:
 print(json.dumps({'code':e.code,'error':str(e)}))
'''.replace("spec_from_file_location('d','/home/nick/.local/bin/dsa-state')", "spec_from_file_location('d','/home/nick/.local/bin/dsa-state', loader=__import__('importlib.machinery',fromlist=['SourceFileLoader']).SourceFileLoader('d','/home/nick/.local/bin/dsa-state'))")
        remote = '/tmp/' + temp.name + '-rpc.py'
        local = temp / 'rpc.py'; local.write_text(race_script)
        run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        outcomes = []
        for i in range(4):
            chunk = 'race-' + str(i)
            requests = []
            for target in ['vm1', 'lab']:
                adm = q('admit', chunk=chunk, phase='build', target_host=target, deps={})
                requests.append(dict(op='claim', host=target, request_id=uid(), chunk=chunk, attempt=uid(), admission=adm['id'], scope='/tmp/fictional'))
            start = time.time() + 3
            requests[1]['start_at'] = start
            def local_claim():
                while time.time() < start:
                    time.sleep(.01)
                try:
                    return {'code': 0, 'result': d.Authority(cfg).handle(requests[0])}
                except d.Error as e:
                    return {'code': e.code}
            with concurrent.futures.ThreadPoolExecutor(2) as pool:
                remote_future = pool.submit(run, SSH + ['python3 ' + remote + ' ' + labfile], input=d.data(requests[1]))
                local_future = pool.submit(local_claim)
                results = [local_future.result(), json.loads(remote_future.result())]
            assert sorted(r['code'] for r in results) == [0, 3], results
            requests[1].pop('start_at', None)
            winner = next(index for index, result in enumerate(results) if result['code'] == 0)
            assert d.Authority(cfg).handle(requests[winner]) == results[winner]['result']  # response loss retry
            assert len(a.ss('chunk', 'show', chunk)['leases']) == 1
            w = requests[winner]
            a.handle(dict(op='stop', host=w['host'], chunk=chunk, attempt=w['attempt'], request_id=uid(), reason='never launched fictional fixture', evidence={'kind': 'group-empty', 'verified': True, 'attempt': w['attempt'], 'host': w['host'], 'observed_at': d.utc(), 'detail': 'No worker launched by either contender'}))
            outcomes.append({'chunk': chunk, 'vm1': results[0]['code'], 'lab': results[1]['code'], 'response_loss_retry': 'PASS'})
        # Cache visibility and authority failure are exercised by the actual lab client.
        source = race_script[:race_script.index('q=json.load(sys.stdin)')] + '''c.sync(); print(json.dumps(c.cached()))
'''
        local.write_text(source); run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        cached = json.loads(run(SSH + ['python3 ' + remote + ' ' + labfile]))
        assert cached['cached'] and cached['age_seconds'] >= 0
        # Block only this test client by a nonexistent pinned-host file and destination port.
        source = race_script[:race_script.index('q=json.load(sys.stdin)')] + '''c.cfg['known_hosts']='/tmp/no-dsa-test-known-hosts'
c.ssh=lambda: ['ssh','-o','BatchMode=yes','-o','ConnectTimeout=1','-p','1','root@100.104.41.44']
try:
 c.rpc({'op':'heartbeat','chunk':'race-0','attempt':'00000000-0000-0000-0000-000000000000','lease':1}); raise AssertionError('offline grant')
except m.Error as e:
 assert e.code==4
print(json.dumps({'offline':'PASS','cached':c.cached()['cached']}))
'''
        local.write_text(source); run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        offline = json.loads(run(SSH + ['python3 ' + remote + ' ' + labfile]))
        assert offline['offline'] == 'PASS'
        q('admit', chunk='other', phase='build', target_host='vm1', deps={})
        print(json.dumps({'two_actual_hosts': outcomes, 'offline_authority_no_grant': 'PASS', 'cache_age_visible': True, 'root': str(temp), 'lab_config': labfile}, indent=2))
    finally:
        if previous is None:
            config.unlink()
        else:
            d.replace(config, previous)

if __name__ == '__main__':
    main()
