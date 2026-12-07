#!/usr/bin/env python3
"""Compatibility entry point for the configured DSA instance of mstate."""
from pathlib import Path
_target = Path(__file__).resolve().parents[1] / 'mstate/mstate.py'
__file__ = str(_target)
exec(compile(_target.read_bytes(), __file__, 'exec'), globals())
