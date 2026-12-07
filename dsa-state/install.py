#!/usr/bin/env python3
"""Compatibility installer; original DSA flags remain supported."""
from pathlib import Path
import runpy
import sys
source = Path(__file__).resolve().parents[1] / 'mstate'
sys.argv[1:1] = ['--config-source', str(source / 'examples/dsa-ch456/config.json'), '--legacy']
runpy.run_path(str(source / 'install.py'), run_name='__main__')
