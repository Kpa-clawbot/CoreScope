/* docker/entrypoint-go.sh and a data directory that changes database:
 *   - a PostgreSQL start leaves /app/data/.corescope-postgres, and a later
 *     SQLite start is refused on it unless
 *     CORESCOPE_ALLOW_SQLITE_AFTER_POSTGRES=true;
 *   - users.db follows the mode: into /app/data/shared on PostgreSQL, back to
 *     /app/data on SQLite, with -wal/-shm, backups and the push relay files.
 *
 * The real script runs with /app/data and /app/config.json pointed into a temp
 * dir, its two external hooks replaced as in test-entrypoint-accounts-dsn.js,
 * and the commands that need root (accounts, chown, su) replaced by stubs on
 * PATH. chown records its arguments.
 */
'use strict';
const fs = require('fs');
const os = require('os');
const path = require('path');
const assert = require('assert');
const { spawnSync } = require('child_process');

let pass = 0, fail = 0;
const root = path.join(__dirname, '..', '..');
const src = fs.readFileSync(path.join(root, 'docker', 'entrypoint-go.sh'), 'utf8');
const isRoot = process.getuid && process.getuid() === 0;

function sandbox() {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'entrypoint-marker-'));
  const data = path.join(tmp, 'data');
  const bin = path.join(tmp, 'bin');
  fs.mkdirSync(data);
  fs.mkdirSync(bin);
  const stub = (name, body) => fs.writeFileSync(path.join(bin, name), '#!/bin/sh\n' + body + '\n', { mode: 0o755 });
  fs.writeFileSync(path.join(tmp, 'select.sh'),
    'prepare_service_user() { CORESCOPE_SERVICE_USER=$(id -un); export CORESCOPE_SERVICE_USER; }\n');
  stub('supervisord', 'echo "SUPERVISORD $*"');
  stub('getent', 'exit 2');
  stub('addgroup', ':');
  stub('adduser', ':');
  stub('chgrp', ':');
  stub('chown', `printf '%s\\n' "$*" >> '${tmp}/chown.log'`);
  // The server account: its only group is the share group; it cannot write
  // the data directory.
  stub('id', `case "$*" in
  '-g corescope-server' | '-G corescope-server') echo 61001 ;;
  *) PATH='${process.env.PATH}' exec id "$@" ;;
esac`);
  stub('su', `for cmd; do :; done
[ "$cmd" != 'test -w ${data}' ] || exit 1
exec sh -c "$cmd"`);
  fs.writeFileSync(path.join(tmp, 'entrypoint.sh'), src
    .replace('. /select-service-user.sh', '. ' + path.join(tmp, 'select.sh'))
    .replace('/usr/bin/supervisord', path.join(bin, 'supervisord'))
    .split('/app/data').join(data)
    .split('/app/config.json').join(path.join(tmp, 'config.json')));
  const run = env => spawnSync('sh', [path.join(tmp, 'entrypoint.sh')], {
    env: Object.assign({ PATH: bin + path.delimiter + process.env.PATH, DISABLE_CADDY: 'true' }, env),
    encoding: 'utf8',
  });
  return {
    tmp, data, shared: path.join(data, 'shared'), marker: path.join(data, '.corescope-postgres'),
    postgres: env => run(Object.assign({ DB_DRIVER: 'postgres', DISABLE_INGESTOR: 'true',
      DB_DSN_SERVER: 'postgres://reader@db.example.org/corescope' }, env)),
    sqlite: env => run(Object.assign({}, env)),
    chowns: () => { try { return fs.readFileSync(path.join(tmp, 'chown.log'), 'utf8'); } catch (e) { return ''; } },
  };
}

function test(name, fn) {
  const box = sandbox();
  try { fn(box); pass++; console.log('  ✅ ' + name); }
  catch (e) { fail++; console.log('  ❌ ' + name + ': ' + e.message); }
  finally {
    try { fs.chmodSync(box.data, 0o755); } catch (e) { /* gone */ }
    fs.rmSync(box.tmp, { recursive: true, force: true });
  }
}
const started = r => /SUPERVISORD/.test(r.stdout);
const put = (file, text) => { fs.mkdirSync(path.dirname(file), { recursive: true }); fs.writeFileSync(file, text); };
const read = file => fs.readFileSync(file, 'utf8');
// With the names the server renames them to once imported (*.json.imported).
const RELAY = ['users.db.push-relay.json', 'users.db.push-relay-lifecycle.json', 'users.db.push-relay-pending-ab12.json',
  'users.db.push-relay.json.imported', 'users.db.push-relay-pending-ab12.json.imported'];
const USERS = ['users.db', 'users.db-wal', 'users.db-shm'];

test('a PostgreSQL start writes the marker, once', box => {
  let r = box.postgres();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.ok(started(r), r.stdout);
  const first = read(box.marker);
  assert.ok(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ\n$/.test(first), JSON.stringify(first));
  fs.writeFileSync(box.marker, 'earlier\n');
  r = box.postgres();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.strictEqual(read(box.marker), 'earlier\n', 'marker rewritten');
});

test('a marker that is a dangling symlink is not written through', box => {
  fs.symlinkSync(path.join(box.tmp, 'elsewhere'), box.marker);
  const r = box.postgres();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.ok(!fs.existsSync(path.join(box.tmp, 'elsewhere')), 'wrote through the symlink');
});

test('a marker that cannot be written is logged, and the start goes on', box => {
  if (isRoot) return; // root writes a read-only directory
  fs.mkdirSync(path.join(box.shared, 'backups'), { recursive: true });
  fs.chmodSync(box.data, 0o555);
  const r = box.postgres();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.ok(started(r), r.stdout);
  assert.ok(/WARNING: cannot write .*\.corescope-postgres/.test(r.stderr), r.stderr);
  assert.ok(!fs.existsSync(box.marker));
});

test('a SQLite start without the marker starts, and writes none', box => {
  const r = box.sqlite();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.ok(started(r), r.stdout);
  assert.ok(!fs.existsSync(box.marker));
});

test('a SQLite start after PostgreSQL is refused, and moves nothing', box => {
  assert.strictEqual(box.postgres().status, 0);
  put(path.join(box.shared, 'users.db'), 'accounts');
  const r = box.sqlite();
  assert.strictEqual(r.status, 1, r.stdout);
  assert.ok(!started(r), 'supervisord was started');
  assert.ok(r.stderr.includes(box.marker), r.stderr);
  assert.ok(/docker-compose\.postgres\.yml/.test(r.stderr) && /DB_DSN/.test(r.stderr), r.stderr);
  assert.ok(/CORESCOPE_ALLOW_SQLITE_AFTER_POSTGRES=true/.test(r.stderr), r.stderr);
  assert.strictEqual(read(path.join(box.shared, 'users.db')), 'accounts');
  assert.ok(!fs.existsSync(path.join(box.data, 'users.db')), 'users.db moved on a refused start');
});

test('only the value true overrides', box => {
  assert.strictEqual(box.postgres().status, 0);
  for (const v of ['', 'false', '1', 'yes']) {
    const r = box.sqlite({ CORESCOPE_ALLOW_SQLITE_AFTER_POSTGRES: v });
    assert.strictEqual(r.status, 1, JSON.stringify(v) + ' was accepted');
  }
});

test('the override starts on SQLite with a warning and moves users.db back', box => {
  assert.strictEqual(box.postgres().status, 0);
  for (const f of USERS.concat(RELAY)) put(path.join(box.shared, f), 'shared ' + f);
  put(path.join(box.shared, 'backups', 'users-20260101.db'), 'backup');
  put(path.join(box.shared, 'backups', 'other.txt'), 'not a backup');
  const r = box.sqlite({ CORESCOPE_ALLOW_SQLITE_AFTER_POSTGRES: 'true' });
  assert.strictEqual(r.status, 0, r.stderr);
  assert.ok(started(r), r.stdout);
  assert.ok(/WARNING: .*PostgreSQL/.test(r.stderr) && r.stderr.includes(box.marker), r.stderr);
  assert.ok(/moved users\.db .* back to /.test(r.stderr), r.stderr);
  for (const f of USERS.concat(RELAY)) {
    assert.strictEqual(read(path.join(box.data, f)), 'shared ' + f);
    assert.ok(!fs.existsSync(path.join(box.shared, f)), f + ' left in shared');
  }
  assert.strictEqual(read(path.join(box.data, 'backups', 'users-20260101.db')), 'backup');
  assert.ok(!fs.existsSync(path.join(box.shared, 'backups', 'users-20260101.db')));
  assert.ok(fs.existsSync(path.join(box.shared, 'backups', 'other.txt')), 'moved a file that is not a backup');
  // Handed to the account the SQLite services run as.
  const owner = process.getuid() + ':' + process.getgid();
  const chowns = box.chowns().split('\n').filter(l => l.startsWith(owner + ' '));
  for (const f of USERS.concat(RELAY, ['backups/users-20260101.db'])) {
    assert.ok(chowns.some(l => l.split(' ').includes(path.join(box.data, f))), f + ' not given to the service user');
  }
});

test('with the marker removed, users.db moves back without the override', box => {
  put(path.join(box.shared, 'users.db'), 'accounts');
  const r = box.sqlite();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.strictEqual(read(path.join(box.data, 'users.db')), 'accounts');
});

test('a users.db already in /app/data is kept; nothing moves back', box => {
  put(path.join(box.data, 'users.db'), 'local');
  put(path.join(box.shared, 'users.db'), 'shared');
  put(path.join(box.shared, RELAY[0]), 'relay');
  const r = box.sqlite();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.strictEqual(read(path.join(box.data, 'users.db')), 'local');
  assert.strictEqual(read(path.join(box.shared, 'users.db')), 'shared');
  assert.ok(fs.existsSync(path.join(box.shared, RELAY[0])));
});

test('a symlinked users.db in shared is not moved back', box => {
  put(path.join(box.tmp, 'target.db'), 'target');
  fs.mkdirSync(box.shared);
  fs.symlinkSync(path.join(box.tmp, 'target.db'), path.join(box.shared, 'users.db'));
  put(path.join(box.shared, 'users.db-wal'), 'wal');
  put(path.join(box.shared, RELAY[0]), 'relay');
  const r = box.sqlite();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.ok(/is a symlink; not moved back/.test(r.stderr), r.stderr);
  assert.ok(fs.lstatSync(path.join(box.shared, 'users.db')).isSymbolicLink());
  for (const f of ['users.db', 'users.db-wal', RELAY[0]]) {
    assert.ok(!fs.existsSync(path.join(box.data, f)), f + ' was moved');
  }
});

test('symlinked -wal, backups and relay files in shared stay where they are', box => {
  put(path.join(box.tmp, 'target'), 'target');
  put(path.join(box.shared, 'users.db'), 'accounts');
  fs.symlinkSync(path.join(box.tmp, 'target'), path.join(box.shared, 'users.db-wal'));
  fs.symlinkSync(path.join(box.tmp, 'target'), path.join(box.shared, RELAY[0]));
  fs.mkdirSync(path.join(box.shared, 'backups'));
  fs.symlinkSync(path.join(box.tmp, 'target'), path.join(box.shared, 'backups', 'users-1.db'));
  const r = box.sqlite();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.strictEqual(read(path.join(box.data, 'users.db')), 'accounts');
  for (const f of ['users.db-wal', RELAY[0], path.join('backups', 'users-1.db')]) {
    assert.ok(!fs.existsSync(path.join(box.data, f)), f + ' was moved');
  }
  assert.ok(!box.chowns().includes(path.join(box.tmp, 'target')), 'chown reached a symlink target');
});

test('a -wal left in /app/data without a users.db is set aside, not paired with the one moved in', box => {
  put(path.join(box.data, 'users.db-wal'), 'stale');
  put(path.join(box.shared, 'users.db'), 'accounts');
  const r = box.sqlite();
  assert.strictEqual(r.status, 0, r.stderr);
  assert.strictEqual(read(path.join(box.data, 'users.db')), 'accounts');
  assert.ok(!fs.existsSync(path.join(box.data, 'users.db-wal')));
  assert.strictEqual(read(path.join(box.data, 'users.db-wal.orphaned')), 'stale');
});

test('the move to shared on PostgreSQL takes the push relay files along', box => {
  for (const f of USERS.concat(RELAY)) put(path.join(box.data, f), 'local ' + f);
  put(path.join(box.data, 'backups', 'users-20260101.db'), 'backup');
  put(path.join(box.tmp, 'target'), 'target');
  fs.symlinkSync(path.join(box.tmp, 'target'), path.join(box.data, 'users.db.push-relay-pending-link.json'));
  const r = box.postgres();
  assert.strictEqual(r.status, 0, r.stderr);
  for (const f of USERS.concat(RELAY)) {
    assert.strictEqual(read(path.join(box.shared, f)), 'local ' + f);
    assert.ok(!fs.existsSync(path.join(box.data, f)), f + ' left in the data directory');
  }
  assert.strictEqual(read(path.join(box.shared, 'backups', 'users-20260101.db')), 'backup');
  assert.ok(!fs.existsSync(path.join(box.shared, 'users.db.push-relay-pending-link.json')), 'moved a symlink');
  // The server has to own them to delete them from the sticky directory.
  const chowns = box.chowns().split('\n').filter(l => l.startsWith('corescope-server:corescope-share '));
  for (const f of RELAY) {
    assert.ok(chowns.some(l => l.split(' ').includes(path.join(box.shared, f))), f + ' not given to the server');
  }
});

test('PostgreSQL, SQLite with the override, PostgreSQL again: users.db follows each time', box => {
  put(path.join(box.data, 'users.db'), 'accounts');
  put(path.join(box.data, RELAY[0]), 'relay');
  assert.strictEqual(box.postgres().status, 0);
  assert.strictEqual(read(path.join(box.shared, 'users.db')), 'accounts');
  assert.strictEqual(box.sqlite({ CORESCOPE_ALLOW_SQLITE_AFTER_POSTGRES: 'true' }).status, 0);
  assert.strictEqual(read(path.join(box.data, 'users.db')), 'accounts');
  assert.strictEqual(read(path.join(box.data, RELAY[0])), 'relay');
  assert.strictEqual(box.postgres().status, 0);
  assert.strictEqual(read(path.join(box.shared, 'users.db')), 'accounts');
  assert.strictEqual(read(path.join(box.shared, RELAY[0])), 'relay');
});

console.log(`\n${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
