/* Scope Audit: a verdict needs evidence.
 *
 * /api/scope-audit splits the declared regions a repeater was not seen
 * forwarding into notObserved (a finding) and noEvidence (the window says
 * nothing: nobody carried the region, or the repeater was credited with no
 * packet). The page must show noEvidence as neither green nor grey-missing,
 * and a row with attributedPackets below 2 as "no evidence", never "agrees".
 *
 * Loads the real public/app.js and public/scope-audit.js in a vm sandbox, with
 * deployment.js and api-base.js first (tests/unit/api-base-sandbox.js).
 */
'use strict';
const vm = require('vm');
const fs = require('fs');
const assert = require('assert');
const { loadApiBase } = require('./api-base-sandbox');

let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log('  ✓ ' + name); }
  catch (e) { failed++; console.log('  ✗ ' + name + ': ' + e.message); }
}

function makeSandbox() {
  const ctx = {
    document: {
      readyState: 'complete', documentElement: {}, head: { appendChild() {} },
      addEventListener() {}, removeEventListener() {},
      getElementById() { return null; }, querySelector() { return null; }, querySelectorAll() { return []; },
      createElement() { return { style: {}, addEventListener() {}, setAttribute() {} }; },
    },
    console, Date, Math, Array, Object, String, Number, JSON, RegExp, Error, TypeError,
    parseInt, parseFloat, isFinite, isNaN, Map, Set, Promise, URLSearchParams, encodeURIComponent, decodeURIComponent,
    setTimeout: () => 0, clearTimeout: () => {}, setInterval: () => 0, clearInterval: () => {},
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { hash: '', pathname: '/', search: '', href: 'http://localhost/' },
    navigator: { userAgent: 'node' },
    history: { replaceState() {}, pushState() {} },
    getComputedStyle: () => ({ getPropertyValue: () => '' }),
    matchMedia: () => ({ matches: false, addEventListener() {}, addListener() {} }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    requestAnimationFrame: () => 0,
    fetch: () => new Promise(() => {}),
  };
  ctx.window = ctx;
  vm.createContext(ctx);
  loadApiBase(ctx);
  vm.runInContext(fs.readFileSync('public/app.js', 'utf8'), ctx);
  ctx.registerPage = () => {};
  vm.runInContext(fs.readFileSync('public/scope-audit.js', 'utf8'), ctx);
  return ctx;
}

const sa = makeSandbox().__meshcoreScopeAuditInternals;

function row(over) {
  return Object.assign({
    publicKey: 'aa'.repeat(32), declaredRegions: [], declaredWildcard: false,
    notObserved: [], noEvidence: [], undeclaredObserved: [], wildcardContradiction: false,
    attributedPackets: 5, regionEvidence: {},
  }, over);
}

console.log('\n=== scope-audit.js: config states match the server ===');

// The page indexes CONFIG_STATES by the server's configState, so a value the
// page has no entry for throws and the table never renders. Read the values
// from the Go constants rather than a copy, so a rename on one side fails here.
const goStates = [...fs.readFileSync('cmd/server/scope_audit.go', 'utf8')
  .matchAll(/^\s*ScopeConfig\w+\s*=\s*"([^"]+)"/gm)].map((m) => m[1]);

test('the Go source declares the four audit config states', () => {
  assert.deepStrictEqual(goStates.slice().sort(), ['empty', 'full', 'no-scopes', 'no-unscoped']);
});

test('every server config state renders a badge and a summary count', () => {
  for (const state of goStates) {
    const h = sa.configStateHtml(row({ configState: state }));
    assert.ok(/class="ns-decl /.test(h), state + ': ' + h);
  }
  const summary = sa.configStateSummaryHtml(goStates.map((s) => row({ configState: s })));
  assert.strictEqual((summary.match(/>1<\/span>/g) || []).length, 4, summary);
});

test('an empty answer reads as "Empty answer", not as a configuration', () => {
  const h = sa.configStateHtml(row({ configState: 'empty' }));
  assert.ok(/>Empty answer</.test(h), h);
  assert.ok(!/nothing is flood-allowed by this repeater/i.test(h), h);
});

console.log('\n=== scope-audit.js: no-evidence state ===');

test('a noEvidence region renders neither observed nor unobserved', () => {
  const h = sa.mergedScopeChips(row({ declaredRegions: ['be', 'bx'], noEvidence: ['bx'] }));
  assert.strictEqual((h.match(/sa-chip-noevidence/g) || []).length, 1, h);
  assert.strictEqual((h.match(/sa-chip-observed/g) || []).length, 1, 'be stays observed');
  assert.ok(!h.includes('sa-chip-unobserved'), 'bx must not read as declared but not observed');
  assert.ok(/no evidence/i.test(h), 'the chip says why in its title');
});

test('a noEvidence chip states its state in visible text, not only in a title', () => {
  const h = sa.mergedScopeChips(row({ declaredRegions: ['bx'], noEvidence: ['bx'] }));
  const visible = h.replace(/title="[^"]*"/g, '').replace(/<[^>]+>/g, '');
  assert.ok(/no data/.test(visible), visible);
});

test('the noEvidence chip differs from the unobserved chip by more than its border', () => {
  const css = fs.readFileSync('public/scope-audit.css', 'utf8');
  const rule = (sel) => {
    const m = css.match(new RegExp('\\.' + sel + '\\s*\\{([^}]*)\\}'));
    assert.ok(m, 'no rule for .' + sel);
    return m[1];
  };
  const noEv = rule('sa-chip-noevidence');
  assert.ok(/font-style:\s*italic/.test(noEv), 'italic text: ' + noEv);
  assert.ok(/border:[^;]*dashed[^;]*var\(--text-muted\)/.test(noEv), 'dashed --text-muted border: ' + noEv);
  assert.ok(!/#[0-9a-f]{3,6}\b|rgb\(/i.test(noEv), 'CSS variables only: ' + noEv);
  assert.ok(!/italic/.test(rule('sa-chip-unobserved')), 'the unobserved chip stays upright');
});

test('a one-hit region without evidence still says why one hit is not enough', () => {
  const h = sa.mergedScopeChips(row({ declaredRegions: ['fm-112'], noEvidence: ['fm-112'], regionEvidence: { 'fm-112': 1 } }));
  assert.ok(h.includes('sa-chip-noevidence'));
  assert.ok(/one match/i.test(h));
});

test('a row credited with no packet says "no evidence", not "agrees"', () => {
  const h = sa.statusHtml(row({ declaredRegions: [], declaredWildcard: true, attributedPackets: 0 }));
  assert.ok(/>no evidence</.test(h), h);
  assert.ok(!h.includes('agrees'));
});

test('a row credited with one packet still says "no evidence"', () => {
  const h = sa.statusHtml(row({ declaredRegions: ['be'], attributedPackets: 1 }));
  assert.ok(/>no evidence</.test(h), h);
});

test('the "not observed" badge says both the region and the repeater had traffic', () => {
  const h = sa.statusHtml(row({ declaredRegions: ['be'], notObserved: ['be'], attributedPackets: 4 }));
  assert.ok(/both the region and this repeater had traffic/.test(h), h);
});

test('a row with evidence and nothing missing still agrees', () => {
  const h = sa.statusHtml(row({ declaredRegions: ['be'], attributedPackets: 2 }));
  assert.ok(/>agrees</.test(h), h);
});

test('an older server without attributedPackets keeps the old verdict', () => {
  const r = row({});
  delete r.attributedPackets;
  assert.ok(/>agrees</.test(sa.statusHtml(r)));
});

test('a real finding outranks the no-evidence badge', () => {
  const h = sa.statusHtml(row({ declaredRegions: ['be'], notObserved: ['be'], attributedPackets: 0 }));
  assert.ok(/1 not observed/.test(h), h);
});

test('transport declared cell shows noEvidence and the declaration age', () => {
  const h = sa.declaredCellHtml({ asked: true, declaredRegions: ['be', 'bx'], notObserved: ['be'], noEvidence: ['bx'], declaredAt: '2026-01-01T00:00:00Z' });
  assert.ok(h.includes('sa-chip-noevidence') && h.includes('sa-chip-unobserved'), h);
  assert.ok(h.includes('Declared regions answer captured 2026-01-01T00:00:00Z'), 'age with the timestamp in its title');
});

test('the search query is kept in the URL hash', () => {
  assert.strictEqual(sa.buildHash('24h', 'declared', '', 'bru'), '#/scope-audit?window=24h&q=bru');
  assert.strictEqual(sa.buildHash('7d', 'transport', 'be', ' a b '), '#/scope-audit?window=7d&mode=transport&scope=be&q=a%20b');
  assert.strictEqual(sa.buildHash('24h', 'declared', '', '  '), '#/scope-audit?window=24h', 'blank search adds nothing');
});

test('the observer region filter is kept in the URL hash', () => {
  assert.strictEqual(sa.buildHash('24h', 'declared', '', '', 'BRU,ANR'), '#/scope-audit?window=24h&region=BRU%2CANR');
  assert.strictEqual(sa.buildHash('1h', 'declared', '', 'x', ''), '#/scope-audit?window=1h&q=x', 'no selection, no parameter');
});

console.log('\n' + passed + ' passed, ' + failed + ' failed');
if (failed) process.exit(1);
