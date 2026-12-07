#!/usr/bin/env python3
"""Install mstate and its compatibility alias without initializing a plan."""
import argparse
import hashlib
import importlib.util
import json
from pathlib import Path
import shutil


directory = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('mstate_install', directory / 'mstate.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--config-source', required=True)
    p.add_argument('--host', required=True)
    p.add_argument('--root')
    p.add_argument('--sstate-revision')
    p.add_argument('--repository')
    p.add_argument('--legacy', action='store_true', help='use the dsa-state config location')
    a = p.parse_args(argv)
    cfg = json.loads(Path(a.config_source).read_text())
    module.require(a.host in cfg.get('hosts', {}), 'unknown installation host: ' + a.host)
    cfg['host'] = a.host
    if a.root:
        cfg['root'] = a.root
    if a.sstate_revision:
        cfg['sstate_revision'] = a.sstate_revision
    if a.repository:
        cfg['repository'] = str(Path(a.repository).resolve())
    # Local paths belong to the installing user, authority root remains configured.
    cfg['local_root'] = str(Path.home() / 'runs' / cfg['plan'] / 'shared-state')
    cfg['sstate'] = str(Path.home() / '.local/bin/sstate')
    if a.host != cfg['authority']:
        cfg['hosts'][a.host]['known_hosts'] = str(Path.home() / '.ssh' / Path(cfg['hosts'][a.host]['known_hosts']).name)
    module.normalize(cfg)
    template_sources = [directory.parent / 'agent_work', directory / 'agent_work']
    templates = next((p for p in template_sources if (p / 'templates').is_dir()), None)
    module.require(templates is not None, 'agent_work templates missing from installation source')
    home = Path.home()
    dest = home / '.local/bin/mstate'
    dest.parent.mkdir(parents=True, exist_ok=True)
    share = home / '.local/share/mstate'; share.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(directory / 'examples/dsa-ch456/config.json', share / 'dsa-ch456.json')
    shutil.copytree(templates / 'templates', share / 'agent_work/templates', dirs_exist_ok=True)
    shutil.copyfile(templates / 'README.md', share / 'agent_work/README.md')
    shutil.copyfile(directory / 'mstate.py', dest); dest.chmod(0o755)
    alias = dest.with_name('dsa-state')
    alias.write_text('#!/usr/bin/env python3\nfrom pathlib import Path\n_source = Path(__file__).with_name("mstate")\n__file__ = str(_source)\nexec(compile(_source.read_bytes(), __file__, "exec"), globals())\n')
    alias.chmod(0o755)
    name = 'dsa-state' if a.legacy else 'mstate'
    config = home / '.config' / name / 'config.json'
    config.parent.mkdir(parents=True, exist_ok=True)
    if not config.exists():
        config.write_text(json.dumps(cfg, indent=2) + '\n')
    metadata = {'schema':1, 'host':a.host, 'sstate_revision':cfg['sstate_revision'], 'wrapper_sha256':hashlib.sha256(dest.read_bytes()).hexdigest(), 'binary':str(dest), 'config':str(config), 'alias':str(alias), 'alias_sha256':hashlib.sha256(alias.read_bytes()).hexdigest()}
    (share / 'install.json').write_text(json.dumps(metadata, indent=2) + '\n')
    if a.legacy:
        legacy_share = home / '.local/share/dsa-state'
        legacy_share.mkdir(parents=True, exist_ok=True)
        (legacy_share / 'install.json').write_text(json.dumps(metadata, indent=2) + '\n')
    print(json.dumps(metadata, indent=2))


if __name__ == '__main__':
    try:
        main()
    except (module.Error, OSError, ValueError, KeyError, TypeError, AttributeError) as e:
        code = getattr(e, 'code', 1)
        print(json.dumps({'error': str(e), 'exit': code}))
        raise SystemExit(code)
