// Runs the Python tests of scripts/compact-db.py in the unit gate.
'use strict';
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const dir = path.resolve(__dirname, '../../scripts');
// On Windows "python3" can be a Microsoft Store stub that only prints a hint.
const python = ['python3', 'python'].find(p => spawnSync(p, ['-c', 'pass']).status === 0);
if (!python) {
  console.error('FAIL Python 3 not found');
  process.exit(1);
}
const r = spawnSync(python, ['-B', '-m', 'unittest', 'discover', '-s', dir, '-p', 'test_compact_db.py'], { stdio: 'inherit' });
process.exit(r.status === null ? 1 : r.status);
