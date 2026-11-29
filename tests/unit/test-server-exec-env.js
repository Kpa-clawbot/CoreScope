/* docker/server-exec.sh must pass every environment variable the server reads.
 *
 * On PostgreSQL the entrypoint sets CORESCOPE_SERVER_ENV_WHITELIST=1 and
 * server-exec.sh starts the server with only the variables it lists, so the
 * server never sees the ingestor's writer DSN. A variable the server reads
 * but the list lacks is silently empty on Postgres in Docker, and nothing
 * fails until someone notices the setting has no effect (four were missing
 * after the push relay, Pushover, SMTP and og:url settings arrived). This
 * checks the list against the variable names the server's Go code reads.
 */
'use strict';
const fs = require('fs');
const path = require('path');
const assert = require('assert');

let pass = 0, fail = 0;
function test(name, fn) {
  try { fn(); pass++; console.log('  ✅ ' + name); }
  catch (e) { fail++; console.log('  ❌ ' + name + ': ' + e.message); }
}

// Read by the server, but deliberately not passed (the server never gets them).
const NOT_PASSED = new Set([
  'DB_DSN_INGESTOR', // the writer DSN: the whole point of the list
]);

// serverEnvNames returns the quoted environment variable names in the
// server's non-test Go files and the internal modules it imports.
function serverEnvNames() {
  const dirs = ['cmd/server', ...fs.readdirSync('internal').map(m => path.join('internal', m))];
  const names = new Set();
  const re = /"((?:CORESCOPE|DB|CORS|ENABLE|PPROF)_[A-Z0-9_]+)"/g;
  for (const dir of dirs) {
    if (!fs.statSync(dir).isDirectory()) continue;
    for (const f of fs.readdirSync(dir)) {
      if (!f.endsWith('.go') || f.endsWith('_test.go')) continue;
      const src = fs.readFileSync(path.join(dir, f), 'utf8');
      for (const m of src.matchAll(re)) names.add(m[1]);
    }
  }
  return names;
}

function passedNames() {
  const sh = fs.readFileSync('docker/server-exec.sh', 'utf8');
  const loop = sh.match(/for _name in \\\n([\s\S]*?); do/);
  assert.ok(loop, 'server-exec.sh: the `for _name in … ; do` list was not found');
  return new Set(loop[1].split(/[\s\\]+/).filter(Boolean));
}

test('server-exec.sh lists every variable the server reads', () => {
  const passed = passedNames();
  const missing = [...serverEnvNames()].filter(n => !passed.has(n) && !NOT_PASSED.has(n)).sort();
  assert.deepStrictEqual(missing, [], 'add these to docker/server-exec.sh (or to NOT_PASSED with a reason)');
});

test('server-exec.sh never passes the ingestor writer DSN', () => {
  assert.ok(!passedNames().has('DB_DSN_INGESTOR'));
});

test('the scan finds the variables it must (guards the regex)', () => {
  const names = serverEnvNames();
  for (const n of ['DB_DSN', 'CORESCOPE_OBSERVER_KEY', 'CORESCOPE_ACCOUNTS_KEY']) assert.ok(names.has(n), n);
});

console.log(`\n${pass} passed, ${fail} failed`);
if (fail > 0) process.exit(1);
