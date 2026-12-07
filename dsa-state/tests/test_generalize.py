"""The original DSA suite plus a complete differently configured plan lifecycle."""
import base64
import copy
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
from test_state import d, uid, SSTATE

EXAMPLES = Path(d.__file__).parent / 'examples'


class GeneralityTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='mstate-synthetic-')
        self.addCleanup(self.temp.cleanup)
        self.path = Path(self.temp.name)
        self.cfg = d.load(EXAMPLES / 'new-project/config.json')
        self.cfg.update(root=str(self.path / 'authority'), local_root=str(self.path / 'client'), sstate=SSTATE)
        self.a = d.Authority(self.cfg)

    def q(self, op, peer='lead', **kwargs):
        return self.a.handle(dict(op=op, host=peer, request_id=uid(), **kwargs))

    def init(self, manifest=None):
        self.q('init', manifest=manifest or d.load(EXAMPLES / 'new-project/plan.json'))

    def claim(self, chunk='task-001', peer='worker-a'):
        adm = self.q('admit', chunk=chunk, phase='build', target_host=peer, deps={})
        q = dict(chunk=chunk, attempt=uid(), admission=adm['id'], scope=str(self.path / 'work'))
        receipt = self.q('claim', peer=peer, **q)
        return q, receipt

    def test_template_claim_heartbeat_enqueue(self):
        self.init()
        repo = self.path / 'repo'; self.cfg['repository'] = str(repo)
        subprocess.run(['git', 'init', '-q', str(repo)], check=True)
        subprocess.run(['git', '-C', str(repo), '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '--allow-empty', '-qm', 'fixture'], check=True)
        head = d.git(repo, 'rev-parse', 'HEAD')
        q, receipt = self.claim()
        self.assertEqual(receipt['ttl'], 600)
        self.assertEqual(self.q('heartbeat', peer='worker-a', chunk=q['chunk'], attempt=q['attempt'], lease=receipt['lease'])['lease'], receipt['lease'])
        branch = 'work/' + q['attempt'][:8]
        subprocess.run(['git', '-C', str(repo), 'branch', branch], check=True)
        review = {'run_id':'check', 'seat':'checker', 'company':'independent', 'decision':'APPROVED', 'commit':head}
        artifacts=[]
        for phase, run_id, seat, company in [('build','make','maker','acme'),('review','check','checker','independent')]:
            body = (phase + ' fictional brief').encode()
            brief = dict(chunk=q['chunk'], phase=phase, base_sha=head, dependencies={}, sha256=d.digest(body))
            self.q('brief-put', id=run_id, manifest=brief, content=base64.b64encode(body).decode())
            p = self.a.root / 'incoming/worker-a' / uid(); p.mkdir(parents=True)
            for name in self.cfg['evidence']['required_files']:
                (p / name).write_text('fictional')
            (p / 'brief.md').write_bytes(body)
            meta = dict(chunk=q['chunk'], attempt=q['attempt'], run_id=run_id, host='worker-a', phase=phase, head_sha=head, base_sha=head, brief_id=run_id, brief_sha256=brief['sha256'], seat=seat, company=company)
            d.put(p / 'run.json', meta)
            d.put(p / 'exit.json', dict(code=0, group_empty=True))
            d.put(p / 'checks.json', dict(commit=head, checks=[dict(argv='true',status=0,output='run.log')]))
            if phase == 'review':
                d.put(p / 'review.json', review)
            manifest = dict(schema=1, files={f.name:dict(bytes=f.stat().st_size,sha256=d.digest(f.read_bytes())) for f in p.iterdir()})
            # Use the actual run registration/exit APIs; no lease or queue fixture edits.
            common = dict(chunk=q['chunk'], attempt=q['attempt'], lease=receipt['lease'])
            self.q('run-begin', peer='worker-a', **common, phase=phase, run_id=run_id, brief=run_id, base_sha=head, scope=q['scope'] if phase == 'build' else str(self.path / 'work-review'), branch=branch)
            self.q('run-exit', peer='worker-a', **common, run_id=run_id, group_empty=True, evidence={'fixture':'never launched'})
            upload = self.q('upload', peer='worker-a', chunk=q['chunk'], attempt=q['attempt'], run_id=run_id, upload_id=p.name, manifest=manifest)
            artifacts.append(dict(host='worker-a',attempt=q['attempt'],run_id=run_id,manifest_sha256=upload['manifest_sha256']))
        request=dict(schema=1,chunk=q['chunk'],attempt=q['attempt'],lease=receipt['lease'],actor=receipt['actor'],host='worker-a',head_sha=head,base_sha=head,dependencies={},branch=branch,brief_id='make',brief_sha256=d.digest(b'build fictional brief'),builder_seat='maker',builder_company='acme',artifacts=artifacts,reviews=[review])
        bad = copy.deepcopy(request); bad['reviews'][0]['decision']='PASS'
        with self.assertRaises(d.Error):
            self.q('enqueue', peer='worker-a', **common, request=bad)
        result=self.q('enqueue', peer='worker-a', **common, request=request)
        self.assertEqual(result['state'],'pending')
        self.assertEqual(self.q('queue')['entries'][0]['request']['chunk'], 'task-001')

    def test_more_than_three_slots_and_multiple_workers(self):
        for name in ['worker-b','worker-c']:
            self.cfg['hosts'][name] = copy.deepcopy(self.cfg['hosts']['worker-a'])
            self.cfg['hosts'][name]['remote_command'][-1] = name
        self.init(dict(plan=self.cfg['plan'],chunks=[dict(id='task-%03d' % i) for i in range(1,7)]))
        for i in range(1,6):
            self.claim('task-%03d' % i, ['worker-a','worker-b','worker-c'][i % 3])
        with self.assertRaises(d.Error) as e:
            self.claim('task-006')
        self.assertEqual(e.exception.code,3)
        with self.assertRaises(d.Error):
            self.q('export', peer='worker-b')
        with self.assertRaises(d.Error):
            self.q('admit', chunk='x', phase='build', target_host='worker-a', deps={})

    def test_dsa_instance_matches_legacy_defaults(self):
        legacy = {'host':'vm1','root':str(self.path/'old'),'local_root':str(self.path/'old-client'),'sstate':SSTATE}
        normalized = d.normalize(legacy)
        expected = d.load(EXAMPLES/'dsa-ch456/config.json')
        for key in ['plan','authority','hosts','chunk_pattern','slot_cap','ttl','control_ttl','safety_margin','evidence','remote_peer']:
            self.assertEqual(normalized[key], expected[key], key)
        for seat, family in [('claude-opus-5-5','opus'),('opus 5.5','opus'),('gpt-6.1-sol','sol'),('muse-wonder-full-1.0','wonder-full')]:
            self.assertEqual(d.seat_family(seat, normalized),family)

    def test_rpc_binds_each_worker_and_rejects_authority_peer(self):
        import io
        from types import SimpleNamespace
        self.cfg['hosts']['worker-b'] = copy.deepcopy(self.cfg['hosts']['worker-a'])
        self.cfg['hosts']['worker-b']['remote_command'][-1] = 'worker-b'
        self.init()
        config = self.path / 'server.json'; d.put(config, self.cfg)
        wire = dict(op='note', host='lead', chunk='task-001', text='synthetic RPC', request_id=uid())
        def invoke(peer, request):
            argv = ['mstate', '--config', str(config), 'serve-stdio'] + (['--peer', peer] if peer else [])
            with patch.object(d.sys, 'argv', argv), patch.object(d.sys, 'stdin', SimpleNamespace(buffer=io.BytesIO(d.data(request)))), patch.object(d.sys, 'stdout', io.StringIO()):
                return d.main()
        self.assertEqual(invoke('worker-b', wire), 0)
        events = self.a.ss('events', '--limit', '0')
        self.assertTrue(any(e['actor'] == 'worker-b' and 'synthetic RPC' in e['payload'].get('text','') for e in events))
        self.assertEqual(invoke('worker-b', dict(op='export',host='lead',request_id=uid())), 3)
        self.assertEqual(invoke('lead', wire), 3)
        self.assertEqual(invoke('unknown', wire), 3)
        self.assertEqual(invoke(None, wire), 3)

    def test_invalid_configuration_fails_before_state_creation(self):
        for field, value in [('slot_cap',0),('ttl',0),('authority','worker-a'),('chunk_pattern','[')]:
            cfg=copy.deepcopy(self.cfg); cfg[field]=value
            with self.assertRaises((d.Error, ValueError, __import__('re').error)):
                d.normalize(cfg)
        cfg=copy.deepcopy(self.cfg); cfg['evidence']['allowed_files'].append('../escape')
        with self.assertRaises(d.Error):
            d.normalize(cfg)
        self.assertFalse(self.a.coord.exists())

    def test_policy_validation_rejects_errors_before_writes(self):
        def bad_pattern(c): c['evidence']['seats']['maker']['patterns'] = ['[']
        def bad_company(c): c['evidence']['seats']['maker']['company'] = None
        def bad_pair(c): c['evidence']['review_pairing']['exceptions'] = {'maker':['missing']}
        def bad_peer(c): c['remote_peer'] = 'lead'
        def bad_exit(c): c['evidence']['gates']['success_exit'] = '0'
        def bad_files(c): c['evidence']['review']['file'] = c['evidence']['gates']['file']
        def bad_transport(c): c['hosts']['worker-a'].pop('destination')
        def bad_binding(c): c['hosts']['worker-a']['remote_command'][-1] = 'worker-b'
        def bad_field(c): c['evidence']['review']['sha_field'] = 4
        for mutate in [bad_pattern,bad_company,bad_pair,bad_peer,bad_exit,bad_files,bad_transport,bad_binding,bad_field]:
            with self.subTest(mutate=mutate.__name__):
                cfg=copy.deepcopy(self.cfg); mutate(cfg)
                with self.assertRaises(d.Error): d.normalize(cfg)
        cfg=copy.deepcopy(self.cfg)
        cfg['hosts']['worker-b']=copy.deepcopy(cfg['hosts']['worker-a'])
        cfg['hosts']['worker-b']['remote_command']=['/tmp/mstate','serve-stdio']
        with self.assertRaises(d.Error): d.normalize(cfg)
        self.assertFalse(self.a.coord.exists())

    def test_remote_option_terminator_rejected_before_writes(self):
        for local_host in ['lead', 'worker-a']:
            for index in [1, 2, 3]:
                with self.subTest(host=local_host, index=index):
                    cfg = copy.deepcopy(self.cfg)
                    cfg['host'] = local_host
                    cfg['hosts']['worker-a']['remote_command'].insert(index, '--')
                    with self.assertRaisesRegex(d.Error, 'option terminator'):
                        d.normalize(cfg)
        cfg = copy.deepcopy(self.cfg)
        cfg['host'] = 'worker-a'
        cfg['remote_command'] = ['/tmp/mstate', '--', 'serve-stdio', '--peer', 'worker-a']
        with self.assertRaisesRegex(d.Error, 'option terminator'):
            d.normalize(cfg)
        self.assertFalse(self.a.coord.exists())

    def test_legacy_tilde_transport_and_capacity_are_preserved(self):
        cfg = dict(host='lab', root=str(self.path/'old'), local_root=str(self.path/'old-client'), known_hosts='~/.ssh/pinned', slot_cap=8)
        d.normalize(cfg)
        self.assertEqual(cfg['slot_cap'],3)
        self.assertEqual(cfg['known_hosts'], str(Path.home()/'.ssh/pinned'))
        self.assertEqual(cfg['board_title'],'DSA board')
        self.assertEqual(cfg['cache_title'],'Cached DSA board')
        self.assertEqual(self.cfg['slot_cap'],5)

    def test_standalone_generic_source_needs_no_dsa_instance(self):
        tool = self.path/'standalone.py'; tool.write_bytes(Path(d.__file__).read_bytes())
        home=self.path/'isolated-home'; home.mkdir()
        env=dict(os.environ,HOME=str(home),PYTHONDONTWRITEBYTECODE='1')
        result=subprocess.run(['python3',str(tool),'--help'],env=env,capture_output=True)
        self.assertEqual(result.returncode,0,result.stderr)
        config=self.path/'standalone.json'; d.put(config,self.cfg)
        result=subprocess.run(['python3',str(tool),'--config',str(config),'init','--plan-file',str(EXAMPLES/'new-project/plan.json')],env=env,capture_output=True)
        self.assertEqual(result.returncode,0,result.stderr)
        legacy=self.path/'missing-legacy.json'; d.put(legacy,dict(host='vm1',root=str(self.path/'unused')))
        result=subprocess.run(['python3',str(tool),'--config',str(legacy),'status'],env=env,capture_output=True)
        self.assertEqual(result.returncode,1)
        self.assertNotIn(b'Traceback',result.stderr)
        self.assertIn('compatibility config unavailable',json.loads(result.stdout)['error'])

    def test_installer_unknown_host_is_clean_and_legacy_metadata_refreshes(self):
        import hashlib
        home=self.path/'install-home'; home.mkdir()
        env=dict(os.environ,HOME=str(home),PYTHONDONTWRITEBYTECODE='1')
        tool=Path(d.__file__).parent
        result=subprocess.run(['python3',str(tool/'install.py'),'--config-source',str(EXAMPLES/'new-project/config.json'),'--host','worker-q'],env=env,capture_output=True)
        self.assertEqual(result.returncode,1)
        self.assertNotIn(b'Traceback',result.stderr)
        self.assertIn('unknown installation host',json.loads(result.stdout)['error'])
        self.assertFalse((home/'.local').exists())
        old=home/'.local/share/dsa-state/install.json'; old.parent.mkdir(parents=True); old.write_text('{}')
        result=subprocess.run(['python3',str(tool.parent/'dsa-state/install.py'),'--host','lab','--root',str(self.path/'never-created'),'--sstate-revision','fixture-pin'],env=env,capture_output=True)
        self.assertEqual(result.returncode,0,result.stderr)
        meta=d.load(old)
        self.assertEqual(meta,d.load(home/'.local/share/mstate/install.json'))
        self.assertEqual(meta['alias_sha256'],hashlib.sha256((home/'.local/bin/dsa-state').read_bytes()).hexdigest())
        self.assertFalse((self.path/'never-created').exists())

    def test_install_and_compatibility_alias_are_inert(self):
        home = self.path/'home'; home.mkdir()
        tool = Path(d.__file__).parent
        env = dict(os.environ, HOME=str(home), PYTHONDONTWRITEBYTECODE='1')
        result=subprocess.run(['python3',str(tool/'install.py'),'--config-source',str(EXAMPLES/'new-project/config.json'),'--host','lead'],env=env,capture_output=True)
        self.assertEqual(result.returncode,0,result.stderr)
        self.assertFalse(Path(self.cfg['root']).exists())
        cfg=d.load(home/'.config/mstate/config.json'); cfg['sstate']=SSTATE; cfg['root']=str(self.path/'installed'); cfg['local_root']=str(self.path/'installed-client')
        d.put(home/'.config/mstate/config.json',cfg)
        result=subprocess.run([str(home/'.local/bin/mstate'),'init','--plan-file',str(EXAMPLES/'new-project/plan.json')],env=env,capture_output=True)
        self.assertEqual(result.returncode,0,result.stderr)
        # Alias must use its original config location, even though it executes mstate.
        legacy=home/'.config/dsa-state/config.json'; legacy.parent.mkdir(parents=True)
        d.put(legacy,dict(host='vm1',root=str(self.path/'legacy'),local_root=str(self.path/'legacy-client'),sstate=SSTATE))
        plan=self.path/'legacy-plan.json'; d.put(plan,dict(plan='dsa-ch456',chunks=[dict(id='4.a')]))
        result=subprocess.run([str(home/'.local/bin/dsa-state'),'init','--plan-file',str(plan)],env=env,capture_output=True)
        self.assertEqual(result.returncode,0,result.stderr)
        self.assertEqual(d.load(self.path/'legacy/plan.json')['plan'],'dsa-ch456')
