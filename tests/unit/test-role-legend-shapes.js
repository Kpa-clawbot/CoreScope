/**
 * Role legends draw the same shape as the map markers.
 *
 * The map markers take their shape from ROLE_SHAPES (roles.js, #1293):
 * repeater circle, companion square, room hexagon, sensor triangle,
 * observer diamond. The Map page "Node Types" legend and the customizer's
 * node colour rows kept their own Phosphor glyph tables with the shapes
 * from before #1293 (repeater diamond, companion circle, room square,
 * observer star), so the legend no longer matched the map.
 *
 * Both now draw the glyph with window.makeRoleMarkerSVG, the helper the
 * Live legend and markers use.
 */
'use strict';
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const { loadApiBase } = require('./api-base-sandbox');

const REPO_ROOT = path.resolve(__dirname, '..', '..');
const read = rel => fs.readFileSync(path.join(REPO_ROOT, rel), 'utf8');

let passed = 0, failed = 0;
function assert(cond, msg) {
  if (cond) { passed++; console.log('  ✓ ' + msg); }
  else { failed++; console.error('  ✗ ' + msg); }
}

// Slice a function body out of a source file: from its declaration to the
// first line that closes it at the declaration's indentation.
function functionBody(src, decl) {
  const start = src.indexOf(decl);
  if (start < 0) return '';
  const lineStart = src.lastIndexOf('\n', start) + 1;
  const indent = src.slice(lineStart, start).match(/^\s*/)[0];
  const end = src.indexOf('\n' + indent + '}', start);
  return end < 0 ? '' : src.slice(start, end);
}

const PHOSPHOR_SHAPES = /ph-diamond|ph-circle-fill|ph-square-fill|ph-triangle|ph-star-fill|ph:diamond|ph:circle-fill|ph:square-fill|ph:triangle|ph:star-fill/;

console.log('\n=== makeRoleMarkerSVG draws the ROLE_SHAPES shape per role ===');
{
  const document = {
    readyState: 'loading',
    addEventListener() {},
    documentElement: { style: {}, getAttribute() { return null; } },
    getElementById() { return null; },
    querySelector() { return null; },
    createElement() { return { style: {} }; },
    head: { appendChild() {} },
  };
  const sandbox = { window: {}, document, console, fetch: () => new Promise(() => {}) };
  sandbox.window.window = sandbox.window;
  sandbox.window.document = sandbox.document;
  loadApiBase(sandbox);
  vm.runInContext(read('public/roles.js'), sandbox);
  const w = sandbox.window;
  assert(typeof w.makeRoleMarkerSVG === 'function', 'roles.js exposes makeRoleMarkerSVG');
  const element = { circle: '<circle', square: '<rect', triangle: '<polygon', diamond: '<polygon', hexagon: '<polygon' };
  const points = svg => ((svg.match(/points="([^"]*)"/) || [])[1] || '').trim().split(/\s+/).filter(Boolean).length;
  const pointCount = { triangle: 3, diamond: 4, hexagon: 6 };
  for (const role of ['repeater', 'companion', 'room', 'sensor', 'observer']) {
    const shape = w.ROLE_SHAPES && w.ROLE_SHAPES[role];
    const svg = typeof w.makeRoleMarkerSVG === 'function' ? w.makeRoleMarkerSVG(role, null, 14) : '';
    const ok = shape && svg.includes(element[shape]) &&
      (pointCount[shape] == null || points(svg) === pointCount[shape]);
    assert(ok, `${role}: SVG is a ${shape}`);
  }
}

console.log('\n=== Map page Node Types legend uses the marker helper ===');
{
  const body = functionBody(read('public/map.js'), 'function buildRoleChecks');
  assert(body.length > 0, 'map.js buildRoleChecks located');
  assert(/makeRoleMarkerSVG\(\s*role\b/.test(body), 'buildRoleChecks draws each glyph with makeRoleMarkerSVG(role, ...)');
  assert(!PHOSPHOR_SHAPES.test(body), 'buildRoleChecks has no hardcoded Phosphor shape glyphs');
}

console.log('\n=== Customizer node colour rows use the marker helper ===');
for (const file of ['public/customize.js', 'public/customize-v2.js']) {
  const src = read(file);
  assert(!/NODE_EMOJI/.test(src), `${file} has no NODE_EMOJI glyph table`);
  assert(/makeRoleMarkerSVG\(\s*key\b/.test(src), `${file} draws node rows with makeRoleMarkerSVG(key, ...)`);
}

console.log(`\n${passed} passed, ${failed} failed`);
process.exit(failed ? 1 : 0);
