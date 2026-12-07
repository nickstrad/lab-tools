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
    r = subprocess.run(argv, capture_output=True, timeout=120, **kw)
    if r.returncode:
        raise RuntimeError(str(argv) + ': ' + r.stderr.decode() + r.stdout.decode())
    return r.stdout.decode()

def uid():
    return str(uuid.uuid4())

def main():
    temp = Path(tempfile.mkdtemp(prefix='dsa-two-hosts-'))
    config = Path.home() / '.config/dsa-state/config.json'
    previous = config.read_bytes() if config.exists() else None
    session = uid()
    cfg = {'host': 'vm1', 'root': '/tmp/dsa-state-tests/' + session + '/authority', 'local_root': str(temp / 'vm-client'), 'sstate': '/root/.local/bin/sstate', 'sstate_revision': d.PIN, 'plan': 'fictional', 'ttl': 10, 'test_margin': 2, 'renew_interval': .3}
    a = d.Authority(cfg)
    def q(op, **kw):
        return a.handle(dict(op=op, host='vm1', request_id=uid(), **kw))
    labconfig = {'host': 'lab', 'root': cfg['root'], 'local_root': '/tmp/' + temp.name + '-lab', 'destination': 'root@100.104.41.44', 'known_hosts': '~/.ssh/known_hosts_vm1', 'test_session': session, 'test_margin': 2, 'renew_interval': .3}
    # Use a test-only config path on the lab, leaving its installed config alone.
    labfile = '/tmp/' + temp.name + '-config.json'
    run(SSH + ['python3 -c ' + __import__('shlex').quote('import json; open(' + repr(labfile) + ',"w").write(' + repr(json.dumps(labconfig)) + ')')])
    try:
        q('init', manifest={'plan': 'fictional', 'chunks': [{'id': 'race-' + str(i)} for i in range(4)] + [{'id': 'other'}, {'id': 'offline-worker'}] + [{'id': 'slot-' + str(i)} for i in range(4)]})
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
            requests[1]['start_at'] = start - (2 if i % 2 else 0)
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
            requests[1]['test_session'] = session
            winner = next(index for index, result in enumerate(results) if result['code'] == 0)
            if winner == 1:
                retried = json.loads(run(SSH + ['python3 ' + remote + ' ' + labfile], input=d.data(requests[winner])))
                assert retried['code'] == 0 and retried['result'] == results[winner]['result']
            else:
                assert d.Authority(cfg).handle(requests[winner]) == results[winner]['result']
            loser = requests[1 - winner]
            assert not any(d.load(p)['attempt'] == loser['attempt'] for p in (a.coord / 'runs').glob('*.json'))
            assert len(a.ss('chunk', 'show', chunk)['leases']) == 1
            w = requests[winner]
            a.handle(dict(op='stop', host=w['host'], chunk=chunk, attempt=w['attempt'], request_id=uid(), reason='never launched fictional fixture', evidence={'kind': 'group-empty', 'verified': True, 'attempt': w['attempt'], 'host': w['host'], 'observed_at': d.utc(), 'detail': 'No worker launched by either contender'}))
            outcomes.append({'chunk': chunk, 'vm1': results[0]['code'], 'lab': results[1]['code'], 'response_loss_retry': 'PASS'})
        assert {entry['vm1'] for entry in outcomes} == {0, 3}, 'both winner paths must run'
        # Four simultaneous reservations from both real hosts: exactly three fit.
        slot_requests = []
        for i, target in enumerate(['vm1', 'lab', 'vm1', 'lab']):
            adm = q('admit', chunk='slot-' + str(i), phase='build', target_host=target, deps={})
            slot_requests.append(dict(op='claim', host=target, request_id=uid(), chunk='slot-' + str(i), attempt=uid(), admission=adm['id'], scope='/tmp/fictional-slot'))
        start = time.time() + 3
        def slot_claim(request):
            if request['host'] == 'lab':
                return json.loads(run(SSH + ['python3 ' + remote + ' ' + labfile], input=d.data(dict(request, start_at=start))))
            while time.time() < start:
                time.sleep(.01)
            try:
                return {'code': 0, 'result': d.Authority(cfg).handle(request)}
            except d.Error as e:
                return {'code': e.code}
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            slot_results = list(pool.map(slot_claim, slot_requests))
        assert sorted(r['code'] for r in slot_results) == [0, 0, 0, 3], slot_results
        assert sum(d.load(p)['active'] for p in (a.coord / 'slots').glob('*.json')) == 3
        for request, result in zip(slot_requests, slot_results):
            if result['code'] == 0:
                a.handle(dict(op='stop', host=request['host'], chunk=request['chunk'], attempt=request['attempt'], request_id=uid(), reason='fixture never launched', evidence={'kind': 'group-empty', 'verified': True, 'attempt': request['attempt'], 'host': request['host'], 'observed_at': d.utc(), 'detail': 'No worker process launched'}))
        # Same lock path on separate machines remains local to each host.
        gatepath = '/tmp/' + temp.name + '-gate.lock'
        gate_script = "import fcntl; f=open(" + repr(gatepath) + ",'a'); fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB); print('local gate acquired')"
        import fcntl
        with open(gatepath, 'a') as localgate:
            fcntl.flock(localgate, fcntl.LOCK_EX)
            assert 'local gate acquired' in run(SSH + ['python3 -c ' + __import__('shlex').quote(gate_script)])
        # Real lab supervisor + actual SSH grant, then a client-only simulated partition.
        attempt = uid()
        labwork = '/tmp/' + temp.name + '-work'
        setup = "import pathlib,subprocess,json; p=pathlib.Path(" + repr(labwork) + "); p.mkdir(); subprocess.run(['git','init','-q',str(p/'repo')],check=True); subprocess.run(['git','-C',str(p/'repo'),'-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','--allow-empty','-qm','fixture'],check=True); subprocess.run(['git','-C',str(p/'repo'),'worktree','add','-qb'," + repr('work/' + attempt[:8]) + ",str(p/'worker')],check=True); print(subprocess.check_output(['git','-C',str(p/'worker'),'rev-parse','HEAD']).decode().strip())"
        head = run(SSH + ['python3 -c ' + __import__('shlex').quote(setup)]).strip()
        admission = q('admit', chunk='offline-worker', phase='build', target_host='lab', deps={})
        request = dict(op='claim', host='lab', request_id=uid(), chunk='offline-worker', attempt=attempt, admission=admission['id'], scope=labwork + '/worker')
        # Claim uses the real lab client and SSH before the partition is injected.
        local.write_text(race_script); run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        # The worker claims only after preparing its cache, preserving the short TTL for actual work.
        briefbytes = b'Fictional offline lab worker. Harmless child processes only.'
        q('brief-put', id='offline-brief', manifest={'chunk': 'offline-worker', 'phase': 'build', 'base_sha': head, 'dependencies': {}, 'sha256': d.digest(briefbytes)}, content=__import__('base64').b64encode(briefbytes).decode())
        worker_source = race_script[:race_script.index('q=json.load(sys.stdin)')] + """
import argparse,os
c.sync()
real=c.rpc
calls=[0]
def partition(q):
 if q['op']=='heartbeat': calls[0]+=1
 if calls[0]>1: raise m.Error('test-client-only transport partition',4)
 return real(q)
c.rpc=partition
q=json.load(sys.stdin)
receipt=real(q)
q['lease']=receipt['lease']
os.chdir(q['scope'])
args=argparse.Namespace(chunk=q['chunk'],attempt=q['attempt'],lease=q['lease'],phase='build',run_id='offline-real-lab',brief='offline-brief',admission=None,seat='fixture',company='fixture',argv=['python3','-c','import os,signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); os.fork(); time.sleep(60)'])
r=m.supervise(c,args)
assert r['exit']['group_empty'] and r['exit']['reason']=='safe-deadline',r
assert list((c.local/'outbox').glob('*/request.json'))
# Cache remains readable through the partition; it never grants work.
assert c.cached()['cached']
c.rpc=real
c.sync(); c.sync()
assert not list((c.local/'outbox').glob('*/request.json'))
for op in ['heartbeat','enqueue']:
 try:
  c.rpc(dict(op=op,chunk=q['chunk'],attempt=q['attempt'],lease=q['lease'],request={})); raise AssertionError('obsolete mutation accepted')
 except m.Error as e: assert e.code==3,(op,e.code)
# Failed-run evidence is archival and upload remains legal after lease loss.
p=__import__('pathlib').Path(r['directory'])
(p/'run.log').write_text('fictional sanitized log\\n'*50000)
manifest={'schema':1,'files':{name:{'bytes':(p/name).stat().st_size,'sha256':m.digest((p/name).read_bytes())} for name in m.REQUIRED}}
upload_id=str(__import__('uuid').uuid4())
c.rpc(dict(op='upload-prepare',upload_id=upload_id))
dest=__import__('pathlib').Path(c.cfg['root'])/'incoming'/'lab'/upload_id/'run.log'
scp=['scp','-l','64','-o','BatchMode=yes','-o','StrictHostKeyChecking=yes','-o','UserKnownHostsFile='+__import__('os').path.expanduser(c.cfg['known_hosts']),str(p/'run.log'),c.cfg['destination']+':'+str(dest)]
child=__import__('subprocess').Popen(scp,stdout=__import__('subprocess').DEVNULL,stderr=__import__('subprocess').DEVNULL)
time.sleep(1); child.kill(); child.wait(); time.sleep(.3)
assert child.returncode!=0
try:
 c.rpc(dict(op='upload',chunk=q['chunk'],attempt=q['attempt'],run_id='offline-real-lab',upload_id=upload_id,manifest=manifest)); raise AssertionError('partial scp promoted')
except m.Error as e: assert e.code==5
upload=dict(op='upload',chunk=q['chunk'],attempt=q['attempt'],run_id='offline-real-lab',upload_id=upload_id,manifest=manifest)
u=c.upload(upload,p)
assert u['promoted']
assert c.upload(upload,p)==u
print(json.dumps({'lab_partition_worker':'PASS','outbox_reconnect':'PASS','archival_upload':'PASS','interrupted_real_scp_retry':'PASS','exit':r['exit']}))
"""
        local.write_text(worker_source); run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            future = pool.submit(run, SSH + ['python3 ' + remote + ' ' + labfile], input=d.data(request))
            # Independent vm-1 work progresses while the lab client cannot renew.
            adm = q('admit', chunk='other', phase='build', target_host='vm1', deps={})
            q('claim', chunk='other', attempt=uid(), admission=adm['id'], scope='/tmp/fictional-independent')
            lab_partition = json.loads(future.result())
        # Cache visibility and offline grant refusal use real lab transport as well.
        source = race_script[:race_script.index('q=json.load(sys.stdin)')] + """c.sync(); print(json.dumps(c.cached()))
"""
        local.write_text(source); run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        cached = json.loads(run(SSH + ['python3 ' + remote + ' ' + labfile]))
        assert cached['cached'] and cached['age_seconds'] >= 0
        source = race_script[:race_script.index('q=json.load(sys.stdin)')] + """c.ssh=lambda: ['ssh','-o','BatchMode=yes','-o','ConnectTimeout=1','-p','1','root@100.104.41.44']
try:
 c.rpc({'op':'heartbeat','chunk':'race-0','attempt':'00000000-0000-0000-0000-000000000000','lease':1}); raise AssertionError('offline grant')
except m.Error as e: assert e.code==4
print(json.dumps({'offline':'PASS','cached':c.cached()['cached']}))
"""
        local.write_text(source); run(SCP + [str(local), 'nick@100.70.66.48:' + remote])
        offline = json.loads(run(SSH + ['python3 ' + remote + ' ' + labfile]))
        assert offline['offline'] == 'PASS'
        print(json.dumps({'two_actual_hosts': outcomes, 'global_slots': [r['code'] for r in slot_results], 'host_gate_isolation': 'PASS', 'lab_partition': lab_partition, 'offline_authority_no_grant': 'PASS', 'cache_age_visible': True, 'root': str(temp), 'lab_config': labfile}, indent=2))
    finally:
        # The fixed synthetic endpoint never opens the installed production config/root.
        assert (config.read_bytes() if config.exists() else None) == previous, 'production config changed'
        __import__('shutil').rmtree('/tmp/dsa-state-tests/' + session, ignore_errors=True)
        __import__('shutil').rmtree(temp, ignore_errors=True)
        cleanup = 'import shutil,pathlib; '
        cleanup += '; '.join('shutil.rmtree(' + repr(path) + ',ignore_errors=True)' for path in [labconfig['local_root'], '/tmp/' + temp.name + '-work'])
        cleanup += '; ' + '; '.join('pathlib.Path(' + repr(path) + ').unlink(missing_ok=True)' for path in [labfile, '/tmp/' + temp.name + '-rpc.py', '/tmp/' + temp.name + '-gate.lock'])
        run(SSH + ['python3 -c ' + __import__('shlex').quote(cleanup)])

if __name__ == '__main__':
    main()
