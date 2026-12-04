// Exercise the actual CI request parser and shell guard; no network or benchmarks.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');
const root = path.resolve(__dirname, '../..');
const workflow = fs.readFileSync(path.join(root, '.github/workflows/sqlite-benchmark.yml'), 'utf8').replace(/\r/g, '');
function block(source, key, indent) {
  const lines = source.split('\n');
  const start = lines.findIndex(line => line.startsWith(' '.repeat(indent) + key + ':'));
  if (start < 0) return '';
  let end = start + 1;
  while (end < lines.length && (!lines[end].trim() || lines[end].search(/\S/) > indent)) end++;
  return lines.slice(start, end).join('\n');
}
function value(source, key, indent) {
  const lines = block(source, key, indent).split('\n');
  if (!lines[0]) return '';
  const first = lines[0].slice(indent + key.length + 1).trim();
  return ['|', '>'].includes(first) ? lines.slice(1).map(line => line.slice(indent + 2)).join('\n') : first;
}
const step = name => workflow.split(/(?=^      - name:)/m).find(part => value(part, '- name', 6) === name) || '';
assert.equal(value(block(workflow, 'permissions', 0), 'contents', 2), 'read');
assert(!/^\s*(secrets:|environment:|packages:|id-token:)/m.test(workflow), 'benchmark gains secrets or write permissions');
const dispatch = block(workflow, 'workflow_dispatch', 2);
assert(dispatch, 'benchmark needs its own manual dispatch');
const inputs = block(dispatch, 'inputs', 4);
const profileInput = block(inputs, 'profile', 6);
assert.equal(value(profileInput, 'default', 8), 'smoke');
assert.equal(value(profileInput, 'type', 8), 'choice');
assert.equal(value(profileInput, 'options', 8), '[smoke, primary, diagnostic]');
const parserEnv = block(step('Parse benchmark request'), 'env', 8);
assert.equal(value(parserEnv, 'INPUT_PROFILE', 10), '${{ inputs.profile }}');
for (const name of ['baseline_sha', 'candidate_sha', 'harness_sha']) {
  assert.equal(value(block(inputs, name, 6), 'type', 8), 'string', 'missing manual input ' + name);
  const envKey = 'INPUT_' + name.slice(0, -4).toUpperCase();
  assert.equal(value(parserEnv, envKey, 10), '${{ inputs.' + name + ' }}');
}
assert.deepEqual(block(block(workflow, 'pull_request', 2), 'paths', 4).trim().split('\n').slice(1).map(line => line.trim()), [
  "- 'scripts/sqlite-benchmark/**'", "- '.github/workflows/sqlite-benchmark.yml'", "- 'tests/unit/test-sqlite-benchmark-ci.js'",
]);

const parser = value(step('Parse benchmark request'), 'run', 8).split("python3 - <<'PY'\n")[1]?.split('\nPY')[0];
assert(parser, 'missing executable Python request parser');
assert(parser.includes('GITHUB_EVENT_PATH'), 'PR body must be parsed from the raw event, not inserted into shell source');
assert(!parser.includes('${{'), 'request parser must not interpolate untrusted expressions');
const A = 'a'.repeat(40), B = 'b'.repeat(40), H = 'c'.repeat(40);
const dispatchBaseline = '2df9ac7a70bcc6757c5caaf5e5ddafcad7374e2d';
const prBase = 'd'.repeat(40), head = 'e'.repeat(40);
const checked = '- [x] Run SQLite benchmark (primary)';
const body = `${checked}\nsqlite-baseline-sha: ${A}\nsqlite-candidate-sha: ${B}\nsqlite-harness-sha: ${H}`;
function request(text = '', { action = 'synchronize', previous, changes, event = 'pull_request', base = prBase, inputs = {} } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'corescope-ci-request-'));
  const eventFile = path.join(dir, 'event.json'), output = path.join(dir, 'output');
  fs.writeFileSync(eventFile, JSON.stringify(event === 'pull_request' ? {
    action, pull_request: { body: text, base: { sha: base }, head: { sha: head } },
    changes: changes || (previous === undefined ? {} : { body: { from: previous } }),
  } : { inputs }));
  fs.writeFileSync(output, '');
  try {
    const result = spawnSync(process.platform === 'win32' ? 'python' : 'python3', ['-c', parser], {
      encoding: 'utf8', env: { ...process.env, GITHUB_EVENT_PATH: eventFile, GITHUB_OUTPUT: output,
        EVENT_NAME: event, EVENT_SHA: head, SOURCE_REPOSITORY: 'contributor/project',
        INPUT_PROFILE: inputs.profile || '', INPUT_BASELINE: inputs.baseline || '',
        INPUT_CANDIDATE: inputs.candidate || '', INPUT_HARNESS: inputs.harness || '' },
    });
    return { status: result.status, error: result.stderr, values: Object.fromEntries(fs.readFileSync(output, 'utf8').trim().split(/\r?\n/).filter(Boolean).map(line => {
      const at = line.indexOf('='); return [line.slice(0, at), line.slice(at + 1)];
    })) };
  } finally { fs.rmSync(dir, { recursive: true, force: true }); }
}
const smoke = request();
assert.equal(smoke.status, 0, smoke.error);
test('automatic S qualifies the PR head against itself even after the base advances', () => {
  assert.deepEqual(smoke.values, { profile: 'smoke', baseline_sha: head, candidate_sha: head, harness_sha: head, repository: 'contributor/project' });
  assert.deepEqual(request('', { base: B }).values, smoke.values);
});
const unchecked = request(body.replace('[x]', '[ ]'));
assert.equal(unchecked.status, 0, unchecked.error);
assert.deepEqual(unchecked.values, smoke.values, 'inactive historical comparison markers changed the smoke qualification');
const dispatchedSmoke = request('', { event: 'workflow_dispatch' });
assert.equal(dispatchedSmoke.status, 0, dispatchedSmoke.error);
assert.deepEqual(dispatchedSmoke.values, { profile: 'smoke', baseline_sha: dispatchBaseline, candidate_sha: head, harness_sha: head, repository: 'contributor/project' });
test('requested comparisons follow the event base and preserve each independent override', () => {
  for (const profile of ['primary', 'diagnostic']) {
    const selected = checked.replace('primary', profile);
    const expected = { profile, baseline_sha: prBase, candidate_sha: head, harness_sha: head, repository: 'contributor/project' };
    assert.deepEqual(request(selected).values, expected);
    assert.deepEqual(request(selected, { base: B }).values, { ...expected, baseline_sha: B });
    for (const [name, sha] of Object.entries({ baseline: A, candidate: B, harness: H })) {
      assert.deepEqual(request(selected + '\nsqlite-' + name + '-sha: ' + sha).values,
        { ...expected, [name + '_sha']: sha });
      assert.deepEqual(request('', { event: 'workflow_dispatch', inputs: { profile, [name]: sha } }).values,
        { ...expected, baseline_sha: dispatchBaseline, [name + '_sha']: sha });
    }
  }
  assert.notEqual(request(checked, { base: 'master' }).status, 0, 'mutable PR base accepted as a default');
});
const primary = request(body);
assert.equal(primary.status, 0, primary.error);
assert.deepEqual(primary.values, { profile: 'primary', baseline_sha: A, candidate_sha: B, harness_sha: H, repository: 'contributor/project' });
assert.equal(request(body.replace('(primary)', '(diagnostic)')).values.profile, 'diagnostic');
for (const text of ['', '- [ ] Run SQLite benchmark (primary)', '```\n' + body + '\n```', '````\n```\n' + body + '\n````', '~~~text\n' + body + '\n~~~']) {
  assert.equal(request(text, { action: 'edited', previous: body }).values.profile, 'off', 'unchecked/code-fenced body started a benchmark');
}
assert.equal(request(body + '\nUnrelated prose.', { action: 'edited', previous: body }).values.profile, 'off');
assert.equal(request(body, { action: 'edited', changes: { title: { from: 'old' } } }).values.profile, 'off');
assert.equal(request(body, { action: 'edited', previous: '' }).values.profile, 'primary');
assert.equal(request(body.replace(B, 'd'.repeat(40)), { action: 'edited', previous: body }).values.profile, 'primary');
assert.equal(request(body, { action: 'edited', previous: body.replace(B, 'master') }).values.profile, 'primary');
for (const bad of [body.replace(B, 'master'), body.replace(B, '$(' + 'echo unsafe)'), body + `\nsqlite-candidate-sha: ${A}`,
  body + '\n- [x] Run SQLite benchmark (diagnostic)']) {
  assert.notEqual(request(bad).status, 0, 'ambiguous or mutable request accepted');
}
for (const profile of ['smoke', 'primary', 'diagnostic']) {
  const result = request('', { event: 'workflow_dispatch', inputs: { profile, baseline: A, candidate: B, harness: H } });
  assert.equal(result.status, 0, result.error);
  assert.deepEqual(result.values, { profile, baseline_sha: A, candidate_sha: B, harness_sha: H, repository: 'contributor/project' });
}
assert.notEqual(request('', { event: 'workflow_dispatch', inputs: { profile: 'primary;echo unsafe' } }).status, 0);
console.log('PASS raw PR requests, edit gating, immutable independent refs, and explicit profiles');

test('only real measurements publish the benchmark check name', () => {
  const job = block(workflow, 'jobs', 0).split(/(?=^  [\w-]+:$)/m)
    .find(part => part.includes('      - name: Run bounded smoke and selected profile\n'));
  const id = job.trimStart().split(':')[0];
  const label = value(job, 'name', 4) || id;
  const expression = label.match(/^\$\{\{ (.*) \}\}$/);
  for (const [profile, measured] of [['smoke', true], ['primary', true], ['diagnostic', true], ['off', false], ['', false]]) {
    const context = { needs: { request: { outputs: { profile } } } };
    const name = expression ? vm.runInNewContext(expression[1], context) : label;
    assert.equal(Boolean(vm.runInNewContext(value(job, 'if', 4), context)), measured);
    assert.equal(name, measured ? 'benchmark' : 'benchmark (no measurement)', 'check name for profile ' + JSON.stringify(profile));
  }
  assert.notEqual(id, 'benchmark', 'the fallback job ID would mask the last measured check');
});

const checkout = step('Checkout the event source');
assert.equal(value(checkout, 'persist-credentials', 10), 'false');
assert.equal(value(checkout, 'fetch-depth', 10), '0');
const guard = value(step('Verify exact refs and workflow source'), 'run', 8);
assert(guard.includes('WORKFLOW_SHA') && guard.includes('EVENT_SHA') && guard.includes('git diff --quiet'), 'executed workflow is not pinned');
let bash = process.env.BASH_PATH || 'bash';
if (process.platform === 'win32' && !process.env.BASH_PATH) {
  const git = spawnSync('git', ['--exec-path'], { encoding: 'utf8' });
  const found = path.resolve(git.stdout.trim(), '../../../bin/bash.exe');
  if (fs.existsSync(found)) bash = found;
}
function git(cwd, ...args) {
  const result = spawnSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid',
    '-c', 'commit.gpgsign=false', '-C', cwd, ...args], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  return result.stdout.trim();
}

test('fork and upstream can each supply independent exact source refs', () => {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'corescope-ci-refs-'));
  try {
    const source = path.join(base, 'source');
    fs.mkdirSync(source);
    git(source, 'init', '-q');
    for (const remote of ['fork', 'upstream']) git(base, 'init', '-q', '--bare', remote + '.git');
    const workflowFile = '.github/workflows/sqlite-benchmark.yml';
    fs.mkdirSync(path.dirname(path.join(source, workflowFile)), { recursive: true });
    fs.writeFileSync(path.join(source, workflowFile), 'reviewed workflow\n');
    git(source, 'add', '--', workflowFile);
    git(source, 'commit', '-qm', 'event');
    const event = git(source, 'rev-parse', 'HEAD');
    git(source, 'push', '-q', '../fork.git', 'HEAD:refs/heads/event');
    function publish(remote, label, changedWorkflow = false) {
      git(source, 'checkout', '-q', '--detach', event);
      if (changedWorkflow) {
        fs.writeFileSync(path.join(source, workflowFile), 'different workflow\n');
        git(source, 'add', '--', workflowFile);
      }
      git(source, 'commit', '-q', '--allow-empty', '-m', label);
      const sha = git(source, 'rev-parse', 'HEAD');
      git(source, 'push', '-q', '../' + remote + '.git', 'HEAD:refs/heads/' + label);
      return sha;
    }
    const upstream = ['base', 'candidate', 'harness'].map(s => publish('upstream', s));
    const fork = ['base', 'candidate', 'harness'].map(s => publish('fork', 'fork-' + s));
    const workflowSha = publish('upstream', 'merge');
    const badWorkflow = publish('upstream', 'different', true);
    const remoteURL = require('node:url').pathToFileURL(base).href;
    let attempts = 0;
    function runGuard(refs, expectedWorkflow = workflowSha, wrongCheckout = false) {
      const local = path.join(base, 'checkout-' + ++attempts);
      git(base, 'clone', '-q', '--no-local', '--single-branch', '--branch', 'event', 'fork.git', local);
      git(local, 'checkout', '-q', '--detach', event);
      if (wrongCheckout) git(local, 'commit', '-q', '--allow-empty', '-m', 'unexpected checkout');
      const result = spawnSync(bash, ['--noprofile', '--norc'], { cwd: local, input: guard,
        encoding: 'utf8', env: { ...process.env, BASELINE_SHA: refs[0], CANDIDATE_SHA: refs[1],
          HARNESS_SHA: refs[2], EVENT_SHA: event, WORKFLOW_SHA: expectedWorkflow,
          GITHUB_SERVER_URL: remoteURL, GITHUB_REPOSITORY: 'upstream' } });
      if (result.status === 0) {
        assert.equal(git(local, 'rev-parse', 'HEAD'), refs[2], 'benchmark must execute the exact harness');
        for (const sha of refs) assert.equal(git(local, 'rev-parse', sha + '^{commit}'), sha);
      }
      return result;
    }
    for (const refs of [upstream, fork, [upstream[0], fork[1], upstream[2]]]) {
      const result = runGuard(refs);
      assert.equal(result.status, 0, result.stderr);
    }
    assert.notEqual(runGuard(fork, workflowSha, true).status, 0, 'wrong event checkout accepted');
    assert.notEqual(runGuard(fork, badWorkflow).status, 0, 'mismatched workflow accepted');
    assert.notEqual(runGuard([fork[0], 'master', fork[2]]).status, 0, 'mutable candidate accepted');
    assert.notEqual(runGuard([fork[0], '0'.repeat(40), fork[2]]).status, 0, 'unavailable candidate accepted');
    assert.equal(value(checkout, 'ref', 10), '${{ github.event.pull_request.head.sha || github.sha }}');
  } finally { fs.rmSync(base, { recursive: true, force: true }); }
});

const run = value(step('Run bounded smoke and selected profile'), 'run', 8);
for (const flag of ['--baseline-sha "$BASELINE_SHA"', '--candidate-sha "$CANDIDATE_SHA"', '--harness-sha "$HARNESS_SHA"']) assert(run.includes(flag), 'missing independent ref ' + flag);
assert(run.includes('--corpus S --profile smoke --pairs 1'), 'mandatory S smoke missing');
assert(run.includes('--corpus B --profile primary --pairs 5'), 'paired B comparison missing');
assert(run.includes('--corpus B --profile diagnostic --pairs 1'), 'separate diagnostics missing');
assert(run.includes('cpu memory io') && run.includes('cgroup.subtree_control'), 'required cgroup delegation missing');
assert(workflow.includes('python3 -m unittest discover -s scripts/sqlite-benchmark'), 'cheap harness controls missing');
assert(workflow.includes("go-version: '1.27.2'") && workflow.includes("CGO_ENABLED: '1'"), 'native compiler configuration changed');
const artifacts = value(step('Upload only sanitized public evidence'), 'path', 10).trim().split('\n');
assert(artifacts.length > 0 && artifacts.every(file => file.endsWith('/public/')), 'private database/profile files may be uploaded');
assert(value(step('Remove only the owned cgroup'), 'run', 8).includes('realpath'), 'owned cleanup guard missing');
for (const name of ['Validate runner capacity', 'Verify exact refs and workflow source', 'Run bounded smoke and selected profile', 'Remove only the owned cgroup']) {
  const result = spawnSync(bash, ['-n'], { input: value(step(name), 'run', 8), encoding: 'utf8' });
  assert.equal(result.status, 0, `${name}: ${result.stderr}`);
}
for (const profile of ['smoke', 'primary', 'diagnostic']) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'corescope-ci-run-'));
  try {
    const log = path.join(dir, 'commands');
    fs.writeFileSync(log, '');
    // Replace privileged host setup and the workload with command capture only.
    // Execute the actual workflow shell and assert exactly what it would run.
    const stubs = `
      sudo(){ case "$1" in mkdir|chown) return 0;; tee) cat >/dev/null;; *) return 99;; esac; }
      grep(){ [ "$1" = -qw ] && [[ "$2" =~ ^(cpu|memory|io)$ ]]; }
      python3(){ node -e 'require("fs").appendFileSync(process.env.COMMAND_LOG, JSON.stringify(process.argv.slice(1))+"\\n")' "$@"; }
    `;
    const result = spawnSync(bash, ['--noprofile', '--norc'], { input: stubs + run, encoding: 'utf8',
      env: { ...process.env, PROFILE: profile, BASELINE_SHA: A, CANDIDATE_SHA: B, HARNESS_SHA: H,
        GITHUB_RUN_ID: 'unit-' + process.pid, GITHUB_RUN_ATTEMPT: '1', COMMAND_LOG: log,
        SMOKE_OUTPUT: '/tmp/corescope-bench-smoke', BENCH_OUTPUT: '/tmp/corescope-bench-selected' } });
    assert.equal(result.status, 0, result.stderr);
    const commands = fs.readFileSync(log, 'utf8').trim().split('\n').map(line => JSON.parse(line));
    assert.equal(commands.length, profile === 'smoke' ? 1 : 2);
    for (const [index, args] of commands.entries()) {
      const option = name => args[args.indexOf(name) + 1];
      assert.equal(args[0], 'scripts/sqlite-benchmark/run.py');
      assert.equal(option('--baseline-sha'), A);
      assert.equal(option('--candidate-sha'), B);
      assert.equal(option('--harness-sha'), H);
      assert.equal(option('--corpus'), index === 0 ? 'S' : 'B');
      assert.equal(option('--profile'), index === 0 ? 'smoke' : profile);
      assert.equal(option('--pairs'), index === 1 && profile === 'primary' ? '5' : '1');
      assert.equal(option('--ingest-rate'), '50');
      assert.equal(option('--http-rate'), '20');
    }
  } finally { fs.rmSync(dir, { recursive: true, force: true }); }
}
console.log('PASS bounded native smoke, separate optional profiles, and public-only evidence');
