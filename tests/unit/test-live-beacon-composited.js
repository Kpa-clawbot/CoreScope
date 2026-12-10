/**
 * The Live header's connection beacon pulses forever. Animating box-shadow
 * repaints it on every frame, and each repaint also re-runs the blur of the
 * header panel behind it: on a software-rendered browser that kept the idle
 * Live page from ever settling. Only opacity and transform may animate, which
 * the compositor handles without repainting.
 */
'use strict';
const fs = require('fs');
const assert = require('assert');

const css = fs.readFileSync('public/live.css', 'utf8');
let passed = 0, failed = 0;
function test(name, fn) {
  try { fn(); passed++; console.log(`  ✅ ${name}`); }
  catch (e) { failed++; console.log(`  ❌ ${name}: ${e.message}`); }
}

// Body of the first block that opens right after `selector`, braces balanced.
function block(selector) {
  const start = css.indexOf(selector);
  assert.ok(start !== -1, `${selector} not found in live.css`);
  const open = css.indexOf('{', start);
  let depth = 0;
  for (let i = open; i < css.length; i++) {
    if (css[i] === '{') depth++;
    else if (css[i] === '}' && --depth === 0) return css.slice(open + 1, i);
  }
  throw new Error(`unbalanced braces after ${selector}`);
}

console.log('\n=== Live beacon: compositor-only animation ===');

test('beaconPulse keyframes animate only opacity and transform', () => {
  const frames = block('@keyframes beaconPulse');
  const props = new Set();
  for (const m of frames.matchAll(/([a-z-]+)\s*:/g)) props.add(m[1]);
  const extra = [...props].filter((p) => p !== 'opacity' && p !== 'transform');
  assert.deepStrictEqual(extra, [], `beaconPulse animates ${extra.join(', ')}, which repaints every frame`);
  assert.ok(props.has('opacity') || props.has('transform'), 'beaconPulse should still pulse');
});

test('.live-beacon still uses beaconPulse and keeps its glow', () => {
  const rule = block('.live-beacon {');
  assert.match(rule, /animation:\s*beaconPulse\b/);
  assert.match(rule, /box-shadow:/);
});

test('.live-beacon colours come from theme variables, not hex', () => {
  const rule = block('.live-beacon {');
  assert.doesNotMatch(rule, /#[0-9a-f]{3,8}\b/i, '.live-beacon hardcodes a hex colour');
  assert.doesNotMatch(block('@keyframes beaconPulse'), /#[0-9a-f]{3,8}\b/i, 'beaconPulse hardcodes a hex colour');
});

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
