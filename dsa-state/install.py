#!/usr/bin/env python3
"""Install a pinned standalone copy and inert config. Does not initialize any plan."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess

p = argparse.ArgumentParser(description=__doc__)
p.add_argument('--host', choices=['vm1', 'lab'], required=True)
p.add_argument('--root', default='/root/runs/dsa-ch456/shared-state')
p.add_argument('--sstate-revision', required=True)
p.add_argument('--repository')
a = p.parse_args()
home = Path.home()
source = Path(__file__).with_name('dsa-state.py')
dest = home / '.local/bin/dsa-state'
dest.parent.mkdir(parents=True, exist_ok=True)
shutil.copyfile(source, dest)
dest.chmod(0o755)
cfg = {'host': a.host, 'root': a.root, 'sstate_revision': a.sstate_revision, 'local_root': str(home / 'runs/dsa-ch456/shared-state')}
if a.host == 'vm1':
    cfg['sstate'] = str(home / '.local/bin/sstate')
    if a.repository:
        cfg['repository'] = str(Path(a.repository).resolve())
else:
    cfg.update(destination='root@100.104.41.44', known_hosts=str(home / '.ssh/known_hosts_vm1'))
p = home / '.config/dsa-state/config.json'
p.parent.mkdir(parents=True, exist_ok=True)
if not p.exists():
    p.write_text(json.dumps(cfg, indent=2) + '\n')
metadata = home / '.local/share/dsa-state/install.json'
metadata.parent.mkdir(parents=True, exist_ok=True)
metadata.write_text(json.dumps({'schema': 1, 'host': a.host, 'sstate_revision': a.sstate_revision, 'wrapper_sha256': hashlib.sha256(source.read_bytes()).hexdigest(), 'binary': str(dest), 'config': str(p)}, indent=2) + '\n')
print(metadata)
