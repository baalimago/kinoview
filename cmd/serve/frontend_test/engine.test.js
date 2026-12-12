// ── The Troupe Engine harness (Node only, not shipped) ───────────────────
//
// Drives engine.js headless in Node with a DOM/AudioContext stub, so the
// phase-2 subsystems — the bone-div rig, closed-form IK, keyframes +
// oscillation, the deterministic expander, selectors, clip/gag/play
// sequencing, tween resolution and the formant/effect audio — can be
// asserted at the JS seams. The repo has no JS test framework; this is a
// plain Node script:
//
//   node cmd/serve/frontend_test/engine.test.js
//
// The engine is ES5 for webOS; the harness stubs just enough of the DOM for
// mount/step to run end to end: real style objects, a recording AudioContext
// and a deterministic external clock (the engine runs in auto:false and the
// test steps the timeline explicitly). Assertions inspect DATA the engine
// sets (transforms, opacity, data-path attributes, scheduled oscillators),
// never painted pixels.
//
// Fixture resolved plays are hand-resolved in this phase (the phase-3
// resolver does not exist yet): the conformance story and a procedural
// garden under lab/fixtures/. Small subsystem plays are constructed inline.

'use strict';

var fs = require('fs');
var path = require('path');
var assert = require('assert');

var ENGINE = path.join(__dirname, '..', 'frontend', 'engine.js');
var FIXTURES = path.join(__dirname, '..', '..', '..', 'lab', 'fixtures');

// ── DOM stub ─────────────────────────────────────────────────────────────
// One element factory for every node the engine touches: a plain-object
// style (the engine writes transform/opacity/size/colour directly), children,
// parent links and data-* attributes.
function makeEl() {
  var el = {
    style: {},
    children: [],
    parentNode: null,
    attrs: {},
    clientWidth: 0,
    clientHeight: 0,
    setAttribute: function(k, v) { this.attrs[k] = String(v); },
    getAttribute: function(k) { return this.attrs[k] === undefined ? null : this.attrs[k]; },
    appendChild: function(c) {
      // A real DOM moves the node — remove it from its current parent first,
      // so re-parenting a bone under its parent's div never leaves a copy
      // behind in the container.
      if (c.parentNode) {
        var old = c.parentNode.children.indexOf(c);
        if (old >= 0) c.parentNode.children.splice(old, 1);
      }
      this.children.push(c); c.parentNode = this; return c;
    },
    removeChild: function(c) {
      var i = this.children.indexOf(c);
      if (i >= 0) this.children.splice(i, 1);
      c.parentNode = null;
      return c;
    }
  };
  return el;
}

function makeDocument() {
  return {
    readyState: 'complete',
    getElementById: function() { return null; },
    createElement: function() { return makeEl(); },
    addEventListener: function() {}
  };
}

// ── Recording AudioContext ───────────────────────────────────────────────
// Every node the synth creates is retained so the tests can assert the
// scheduled voice/sound structure and its determinism across runs.
function makeRecordingContext() {
  var rec = { oscs: [], sources: [], filters: [], gains: [], buffers: [] };
  function param() {
    return {
      value: 0,
      vals: [],
      setValueAtTime: function(v) { this.vals.push(v); },
      linearRampToValueAtTime: function(v) { this.vals.push(v); },
      exponentialRampToValueAtTime: function(v) { this.vals.push(v); }
    };
  }
  var ctx = {
    state: 'running',
    currentTime: 0,
    sampleRate: 44100,
    destination: {},
    createOscillator: function() {
      var o = { type: '', frequency: param(), connect: function() {}, start: function(t) { o.startT = t; }, stop: function(t) { o.stopT = t; } };
      rec.oscs.push(o);
      return o;
    },
    createGain: function() {
      var g = { gain: param(), connect: function() {} };
      rec.gains.push(g);
      return g;
    },
    createBiquadFilter: function() {
      var f = { type: '', Q: param(), frequency: param(), connect: function() {} };
      rec.filters.push(f);
      return f;
    },
    createBuffer: function(ch, len) {
      var b = { getChannelData: function() { return new Float32Array(len); } };
      rec.buffers.push(b);
      return b;
    },
    createBufferSource: function() {
      var s = { buffer: null, connect: function() {}, start: function(t) { s.startT = t; }, stop: function() {} };
      rec.sources.push(s);
      return s;
    },
    resume: function() { return { then: function(cb) { cb(); } }; },
    close: function() {}
  };
  return { ctx: ctx, rec: rec };
}

// A stable summary of the recorded audio — two runs must produce identical
// summaries (the play is deterministic).
function audioSummary(rec) {
  var out = [];
  for (var i = 0; i < rec.oscs.length; i++) {
    var o = rec.oscs[i];
    out.push('osc ' + o.type + ' @' + o.startT + ' f0=' + (o.frequency.vals[0] || 0));
  }
  for (var j = 0; j < rec.sources.length; j++) {
    out.push('src @' + rec.sources[j].startT + ' buf=' + (rec.sources[j].buffer ? 'y' : 'n'));
  }
  return out.join(';');
}

// ── Engine loading + mounting ────────────────────────────────────────────
function loadEngine() {
  var src = fs.readFileSync(ENGINE, 'utf8');
  var windowStub = {
    document: makeDocument(),
    performance: { now: function() { return 0; } },
    TROUPE_PLAY: undefined
  };
  var run = new Function('window', src);
  run(windowStub);
  return { engine: windowStub.TroupeEngine, window: windowStub };
}

// Mount a resolved play with a steppable clock. clockT is the test's notion
// of "now"; the engine reads it for audio lead computation.
function mount(engine, play, opts) {
  opts = opts || {};
  var mountEl = makeEl();
  mountEl.clientWidth = 640;
  mountEl.clientHeight = 360;
  var state = { t: 0 };
  var clock = function() { return state.t; };
  var audio = null;
  if (opts.audio) audio = opts.audio;
  var handle = engine.mount(mountEl, play, {
    size: { w: 640, h: 360 },
    auto: false,
    clock: clock,
    audio: audio
  });
  return { mountEl: mountEl, handle: handle, state: state };
}

function step(run, t) {
  run.state.t = t;
  run.handle.step(t);
}

// ── DOM query helpers ────────────────────────────────────────────────────
function walk(el, fn) {
  fn(el);
  for (var i = 0; i < el.children.length; i++) walk(el.children[i], fn);
}

function findAll(el, pred) {
  var out = [];
  walk(el, function(n) { if (pred(n)) out.push(n); });
  return out;
}

function findOne(el, pred) {
  var out = findAll(el, pred);
  assert.ok(out.length > 0, 'expected one matching element, found ' + out.length);
  return out[0];
}

function byPath(el, dataPath) {
  return findOne(el, function(n) { return n.getAttribute('data-path') === dataPath; });
}

function parseTransform(style) {
  var m = (style.transform || '').match(
    /translate\((-?[0-9.]+)px,(-?[0-9.]+)px\) rotate\((-?[0-9.]+)deg\) scale\((-?[0-9.]+),(-?[0-9.]+)\)/
  );
  if (!m) return { tx: 0, ty: 0, rot: 0, sx: 1, sy: 1 };
  return { tx: +m[1], ty: +m[2], rot: +m[3], sx: +m[4], sy: +m[5] };
}

// World point: compose the transform chain from the mount root down to the
// element, then map the local point (px) through it. The rig's DOM nesting
// is exactly the transform hierarchy, so this mirrors the engine's FK.
function worldPoint(mountEl, el, lx, ly) {
  var chain = [];
  var n = el;
  while (n && n !== mountEl) { chain.push(n); n = n.parentNode; }
  var a = 1, b = 0, c = 0, d = 1, e = 0, f = 0;
  for (var i = chain.length - 1; i >= 0; i--) {
    var t = parseTransform(chain[i].style);
    var r = t.rot * Math.PI / 180;
    var cos = Math.cos(r), sin = Math.sin(r);
    // M = M · T(tx,ty)·R·S(sx,sy)
    var nA = a * (t.sx * cos) + c * (t.sx * sin);
    var nB = b * (t.sx * cos) + d * (t.sx * sin);
    var nC = a * (-t.sy * sin) + c * (t.sy * cos);
    var nD = b * (-t.sy * sin) + d * (t.sy * cos);
    var nE = a * t.tx + c * t.ty + e;
    var nF = b * t.tx + d * t.ty + f;
    a = nA; b = nB; c = nC; d = nD; e = nE; f = nF;
  }
  return { x: a * lx + c * ly + e, y: b * lx + d * ly + f };
}

function serialize(el) {
  var tag = el.getAttribute('data-instance') || el.getAttribute('data-path') ||
    el.getAttribute('data-bone') || el.getAttribute('data-slot') || '';
  var s = tag + '|' + (el.style.transform || '') + '|' + (el.style.opacity || '') +
    '|' + (el.style.width || '') + '|' + (el.style.height || '');
  for (var i = 0; i < el.children.length; i++) s += '[' + serialize(el.children[i]) + ']';
  return s;
}

// Generated node containers: elements that carry a data-path and are not a
// bone or attachment div (those echo their node's path too).
function nodeEls(el, pathRe) {
  return findAll(el, function(n) {
    return pathRe.test(n.getAttribute('data-path') || '') &&
      !n.getAttribute('data-bone') && !n.getAttribute('data-slot');
  });
}

// World scale: the compounded scale at a point, extracted from the same
// transform chain worldPoint walks (the DOM nesting multiplies node scales).
function worldScale(mountEl, el) {
  var chain = [];
  var n = el;
  while (n && n !== mountEl) { chain.push(n); n = n.parentNode; }
  var a = 1, b = 0, c = 0, d = 1, e = 0, f = 0;
  for (var i = chain.length - 1; i >= 0; i--) {
    var t = parseTransform(chain[i].style);
    var r = t.rot * Math.PI / 180;
    var cos = Math.cos(r), sin = Math.sin(r);
    var nA = a * (t.sx * cos) + c * (t.sx * sin);
    var nB = b * (t.sx * cos) + d * (t.sx * sin);
    var nC = a * (-t.sy * sin) + c * (t.sy * cos);
    var nD = b * (-t.sy * sin) + d * (t.sy * cos);
    var nE = a * t.tx + c * t.ty + e;
    var nF = b * t.tx + d * t.ty + f;
    a = nA; b = nB; c = nC; d = nD; e = nE; f = nF;
  }
  return Math.sqrt(a * a + b * b);
}

function approx(actual, expected, eps, msg) {
  eps = eps === undefined ? 0.01 : eps;
  assert.ok(Math.abs(actual - expected) <= eps,
    (msg || 'approx') + ': expected ' + expected + ' ±' + eps + ', got ' + actual);
}

// ── Fixture resolved plays ───────────────────────────────────────────────
function readFixture(name) {
  return JSON.parse(fs.readFileSync(path.join(FIXTURES, name), 'utf8'));
}

// A one-instance play builder for the subsystem tests. The instance sits at
// stage (0.5, 0.5) with scale 1, so model-frame targets map 1:1 onto px via
// u = stageH/10 = 36 (plus the 320/180 stage offset).
function playWith(modelSpec, clipSpec, timeline, modelRef) {
  return {
    play: {
      kind: 'play', id: 'test_20260821T000000Z', status: 'submitted', author: 'test', provenance: 'test',
      spec: {
        instances: [{ id: 'a', model: modelRef || 'a@1', role: 'actor', scale: 1, x: 0.5, y: 0.5 }],
        timeline: timeline || [{ at: 0, on: 'a', clip: 'c@1' }]
      }
    },
    assets: {
      models: { 'a@1': { kind: 'model', id: 'a', version: 1, status: 'draft', author: 'test', provenance: 'test', spec: modelSpec } },
      voices: {},
      sounds: {},
      clips: { 'c@1': { kind: 'clip', id: 'c', version: 1, status: 'draft', author: 'test', provenance: 'test', spec: clipSpec } },
      gags: {}
    }
  };
}

function armModel() {
  return {
    bones: [
      { id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 },
      { id: 'upper', parent: 'root', x: 0, y: 0, rot: 0, length: 3 },
      { id: 'hand', parent: 'upper', x: 0, y: 0, rot: 0, length: 2 }
    ]
  };
}

// ── Tests ────────────────────────────────────────────────────────────────
var tests = [];
function test(name, fn) { tests.push({ name: name, fn: fn }); }

test('mount builds the bone-div rig with rigid skinning', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'));
  var mountEl = run.mountEl;
  var instances = findAll(mountEl, function(n) { return n.getAttribute('data-instance'); });
  assert.deepStrictEqual(instances.map(function(n) { return n.getAttribute('data-instance'); }).sort(),
    ['cat', 'dog', 'forest']);

  var cat = findOne(mountEl, function(n) { return n.getAttribute('data-instance') === 'cat'; });
  var catBones = findAll(cat, function(n) { return n.getAttribute('data-bone'); });
  assert.deepStrictEqual(catBones.map(function(n) { return n.getAttribute('data-bone'); }).sort(),
    ['backLeg', 'frontLeg', 'root', 'spine']);

  // The rig is the DOM nesting: spine under root, legs under spine. (findAll
  // includes the queried element itself, so the legs query excludes spine.)
  var root = findOne(cat, function(n) { return n.getAttribute('data-bone') === 'root'; });
  var spine = findOne(cat, function(n) { return n.getAttribute('data-bone') === 'spine'; });
  assert.strictEqual(spine.parentNode, root, 'spine must nest under root');
  var legs = findAll(spine, function(n) { return n.getAttribute('data-bone') && n !== spine; });
  assert.deepStrictEqual(legs.map(function(n) { return n.getAttribute('data-bone'); }).sort(),
    ['backLeg', 'frontLeg']);

  // Rigid skinning: the body attachment is a div child of the spine bone div.
  var body = findOne(cat, function(n) { return n.getAttribute('data-slot') === 'main'; });
  assert.strictEqual(body.parentNode, spine, 'the attachment must bind to exactly one bone');
  assert.strictEqual(body.style.background, '#c89b6a');
  assert.strictEqual(body.style.width, (3 * 36) + 'px');
  assert.strictEqual(body.style.borderRadius, '50%');
});

test('the deterministic expander scatters distinct, reproducible instances', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('garden_20260821T090000Z.resolved.json'));
  var trees = nodeEls(run.mountEl, /^garden\/tree#\d+$/);
  assert.strictEqual(trees.length, 3);
  for (var i = 0; i < 3; i++) byPath(run.mountEl, 'garden/tree#' + i);

  // Distinct: no two trees share a position.
  var positions = trees.map(function(n) { return parseTransform(n.style).tx + ',' + parseTransform(n.style).ty; });
  assert.strictEqual(new Set(positions).size, 3, 'scatter must not clone positions');

  // Reproducible: a second mount produces the identical layout.
  var run2 = mount(env.engine, readFixture('garden_20260821T090000Z.resolved.json'));
  assert.strictEqual(serialize(run.mountEl), serialize(run2.mountEl));
});

test('recurse honours depth/branch/decay and terminates', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('garden_20260821T090000Z.resolved.json'));
  // tree#0 attaches branch#0 (attach is singular); the branch recurses
  // depth 2, branch 2: 2 + 4 branch nodes, then 8 leaf tips.
  var branchCount = nodeEls(run.mountEl, /^garden\/tree#0\/branch#0\/(branch#\d+\/)*branch#\d+$/).length;
  assert.strictEqual(branchCount, 6, '2 level-1 + 4 level-2 branches under tree#0');

  var leafCount = nodeEls(run.mountEl, /^garden\/tree#0\/branch#0\/.*\/leaf#\d+$/).length;
  assert.strictEqual(leafCount, 8, '2^3 = 8 leaf tips under tree#0');

  // Scale compounds through the DOM nesting: a leaf is decay^3 of its tree
  // (the ratio removes the tree's own scatter-jitter scale).
  var leaf = byPath(run.mountEl, 'garden/tree#0/branch#0/branch#0/branch#0/leaf#0');
  var tree = byPath(run.mountEl, 'garden/tree#0');
  approx(worldScale(run.mountEl, leaf) / worldScale(run.mountEl, tree), Math.pow(0.7, 3), 0.001, 'leaf scale compounds decay over depth');
});

test('selectors animate generated content (model: and wildcard path)', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('garden_20260821T090000Z.resolved.json'));
  step(run, 250);
  // breeze@1: model:leaf@1 roots sway at 10·sin(2π·1·0.25) = 10°.
  var leaf = byPath(run.mountEl, 'garden/tree#0/branch#0/branch#0/branch#0/leaf#0');
  var leafRoot = findOne(leaf, function(n) { return n.getAttribute('data-bone') === 'root'; });
  approx(parseTransform(leafRoot.style).rot, 10, 0.01, 'model: selector leaf sway');

  // tree#* (wildcard path) targets every tree's root bone (the trunk).
  var tree = byPath(run.mountEl, 'garden/tree#2');
  var trunk = findOne(tree, function(n) { return n.getAttribute('data-bone') === 'trunk'; });
  approx(parseTransform(trunk.style).rot, 3 * Math.sin(Math.PI / 4), 0.01, 'wildcard tree sway');
});

test('reach lands the effector far end exactly on the target', function() {
  var env = loadEngine();
  var play = playWith(armModel(), {
    duration: 1000, loop: false,
    constraints: [{ type: 'reach', effector: 'hand', target: { x: 2, y: 4 }, hint: 'front' }]
  });
  var run = mount(env.engine, play);
  step(run, 100);
  var hand = findOne(run.mountEl, function(n) { return n.getAttribute('data-bone') === 'hand'; });
  var p = worldPoint(run.mountEl, hand, 0, 2 * 36); // far end, 2 units down its +Y
  approx(p.x, 320 + 2 * 36, 0.001, 'reach x');
  approx(p.y, 180 + 4 * 36, 0.001, 'reach y');
});

test('look faces the target and plant pins a joint to its coordinate', function() {
  var env = loadEngine();
  // look: a 2-unit neck points at (1, 0) → world rotation -90° (toward +X).
  var lookPlay = playWith({
    bones: [
      { id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 },
      { id: 'neck', parent: 'root', x: 0, y: 0, rot: 0, length: 2 }
    ]
  }, {
    duration: 1000, loop: false,
    constraints: [{ type: 'look', chain: 'neck', target: { x: 1, y: 0 } }]
  });
  var lookRun = mount(env.engine, lookPlay);
  step(lookRun, 100);
  var neck = findOne(lookRun.mountEl, function(n) { return n.getAttribute('data-bone') === 'neck'; });
  approx(parseTransform(neck.style).rot, -90, 0.001, 'look chain faces +X');

  // plant: the foot's joint is pinned to (3, 0); the hip rotates to put it
  // there while the rest of the rig stays put.
  var plantPlay = playWith({
    bones: [
      { id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 },
      { id: 'hip', parent: 'root', x: 0, y: 0, rot: 0, length: 3 },
      { id: 'foot', parent: 'hip', x: 0, y: 0, rot: 0, length: 1 }
    ]
  }, {
    duration: 1000, loop: false,
    constraints: [{ type: 'plant', bone: 'foot', at: { x: 3, y: 0 } }]
  });
  var plantRun = mount(env.engine, plantPlay);
  step(plantRun, 100);
  var foot = findOne(plantRun.mountEl, function(n) { return n.getAttribute('data-bone') === 'foot'; });
  var fp = worldPoint(plantRun.mountEl, foot, 0, 0);
  approx(fp.x, 320 + 3 * 36, 0.001, 'plant x');
  approx(fp.y, 180, 0.001, 'plant y');
});

test('track follows an animated bone', function() {
  var env = loadEngine();
  var play = playWith({
    bones: [
      { id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 },
      { id: 'mover', parent: 'root', x: 0, y: 0, rot: 0, length: 2 },
      { id: 'target', parent: 'root', x: 0, y: 0, rot: 0, length: 1 }
    ]
  }, {
    duration: 2000, loop: false,
    keyframes: [
      { bone: 'target', channel: 'x', easing: 'linear', keys: [{ t: 0, v: 1 }, { t: 1000, v: 2 }] }
    ],
    constraints: [{ type: 'track', chain: 'mover', target: 'target' }]
  });
  var run = mount(env.engine, play);
  step(run, 500); // target joint at x = 1.5 → mover points at +X (rot -90°)
  var mover = findOne(run.mountEl, function(n) { return n.getAttribute('data-bone') === 'mover'; });
  approx(parseTransform(mover.style).rot, -90, 0.001, 'track chain faces the moving target');
});

test('keyframes and oscillation hit their channel values', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'));
  var cat = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'cat'; });
  var front = findOne(cat, function(n) { return n.getAttribute('data-bone') === 'frontLeg'; });
  var back = findOne(cat, function(n) { return n.getAttribute('data-bone') === 'backLeg'; });

  // walk@1 loops (1200 ms): frontLeg swings at 30·sin(2π·2·t/1000),
  // backLeg mirrors with phase 180°.
  step(run, 300);
  approx(parseTransform(front.style).rot, 30 * Math.sin(2 * Math.PI * 2 * 0.3), 0.001, 'frontLeg at 300');
  approx(parseTransform(back.style).rot, 30 * Math.sin(2 * Math.PI * 2 * 0.3 + Math.PI), 0.001, 'backLeg at 300');
  step(run, 1500); // 1500 % 1200 = 300: the loop wraps
  approx(parseTransform(front.style).rot, 30 * Math.sin(2 * Math.PI * 2 * 0.3), 0.001, 'frontLeg loops');
  step(run, 1800); // 1800 % 1200 = 600 (steps are monotonic, so 600 is not re-enterable)
  approx(parseTransform(front.style).rot, 30 * Math.sin(2 * Math.PI * 2 * 0.6), 0.001, 'frontLeg at 600');
});

test('play sequencing: concurrent same-at entries, gag order, tween resolution', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'));
  var cat = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'cat'; });

  // Same-at concurrency: walk (bones) and tween (root) both fire at 0.
  step(run, 1500);
  var instT = parseTransform(cat.style);
  approx(instT.tx, (0.1 + 0.4 * 0.5) * 640, 0.01, 'tween 1 mid (ease-in-out 0.5)');
  approx(instT.ty, 0, 0.01, 'cat stays on its stage row');
  var front = findOne(cat, function(n) { return n.getAttribute('data-bone') === 'frontLeg'; });
  approx(parseTransform(front.style).rot, 30 * Math.sin(2 * Math.PI * 2 * 0.3), 0.001, 'walk still swinging');

  // Tween 2 (beside dog, side left): dog is at x 0.9, so the target is
  // (0.75, 0); at f = 0.5 with ease-out the x is 0.5 + 0.25·0.75.
  step(run, 3450);
  approx(parseTransform(cat.style).tx, 0.6875 * 640, 0.01, 'beside tween mid');

  // The gag (doubletake) starts at 3900: blink (160 ms) then pounce.
  step(run, 3950);
  var body = findOne(cat, function(n) { return n.getAttribute('data-slot') === 'main'; });
  approx(parseFloat(body.style.opacity), 0.5, 0.001, 'blink opacity mid');

  step(run, 4160); // pounce local 100: look orients the spine at (1.5, 0)
  var spine = findOne(cat, function(n) { return n.getAttribute('data-bone') === 'spine'; });
  var spineJoint = { x: 0, y: 1 }; // root (0,0) + spine offset (0, 0+1)
  var want = Math.atan2(-(1.5 - spineJoint.x), 0 - spineJoint.y) * 180 / Math.PI;
  approx(parseTransform(spine.style).rot, want, 0.01, 'pounce look orients the spine');

  // After the gag the non-loop clips are gone: at 5000 the legs still swing
  // from walk@1 alone at local 200 (5000 % 1200).
  step(run, 5000);
  approx(parseTransform(front.style).rot, 30 * Math.sin(2 * Math.PI * 2 * 0.2), 0.001, 'walk resumed after gag');
});

test('off tween exits the stage', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('garden_20260821T090000Z.resolved.json'));
  var cat = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'cat'; });
  step(run, 5400); // off right over 800 ms, ease-in: f 0.5 → 0.25
  approx(parseTransform(cat.style).tx, (0.5 + 1.0 * 0.25) * 640, 0.01, 'off tween mid');
  step(run, 5800);
  approx(parseTransform(cat.style).tx, 1.5 * 640, 0.01, 'off tween end off-stage');
});

test('clip events schedule the resolved voice and sound', function() {
  var env = loadEngine();
  var rec = makeRecordingContext();
  var run = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'), { audio: rec.ctx });
  step(run, 4000); // walk + tween at 0, tween 2 at 3000, gag at 3900
  step(run, 4060); // blink ends; pounce starts
  step(run, 4460); // pounce local 400 → voice: true (cat@1)
  var voiceOscs = rec.rec.oscs.filter(function(o) { return o.type === 'sawtooth'; });
  assert.ok(voiceOscs.length >= 1, 'the voice must schedule its sawtooth formant source');
  approx(voiceOscs[0].startT, 0, 0.001, 'voice scheduled at the event time');
  // The first scheduled frequency is f0·pitch[0]; divide the pitch curve out
  // so the underlying f0 draw is checked against the authored range.
  var catVoice = readFixture('story_20260820T161500Z.resolved.json').assets.voices['cat@1'].spec;
  var f0First = voiceOscs[0].frequency.vals[0] / catVoice.pitch[0];
  assert.ok(f0First >= 620 && f0First <= 770, 'cat voice f0 within its authored range');

  step(run, 4560); // pounce local 500 → sound: rustle@1 (noise)
  var noise = rec.rec.sources.filter(function(s) { return s.buffer; });
  assert.ok(noise.length >= 1, 'the rustle must schedule its noise buffer');
  approx(noise[noise.length - 1].startT, 0, 0.001, 'sound scheduled at the event time');

  // Determinism: a fresh run of the same play must schedule the identical
  // audio (same seeded draws, same event times).
  var rec2 = makeRecordingContext();
  var run2 = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'), { audio: rec2.ctx });
  step(run2, 4000);
  step(run2, 4060);
  step(run2, 4460);
  step(run2, 4560);
  assert.strictEqual(audioSummary(rec2.rec), audioSummary(rec.rec), 'audio must be deterministic');
});

test('the whole conformance play reproduces identically across mounts', function() {
  var env = loadEngine();
  var run1 = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'));
  var run2 = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'));
  step(run1, 0); step(run1, 1500); step(run1, 3450); step(run1, 3950); step(run1, 4160); step(run1, 4800);
  step(run2, 0); step(run2, 1500); step(run2, 3450); step(run2, 3950); step(run2, 4160); step(run2, 4800);
  assert.strictEqual(serialize(run1.mountEl), serialize(run2.mountEl));
});

test('the along region places instances along a bone', function() {
  var env = loadEngine();
  // The instance is a@1 (the model carrying the scatter); leaf@1 is supplied
  // below as the scattered model. Passing 'leaf@1' as the modelRef would make
  // the instance itself the leaf (no structure) and the scatter never run.
  var play = playWith({
    bones: [{ id: 'stem', parent: null, x: 0, y: 0, rot: 0, length: 5 }],
    structure: [{
      type: 'scatter', model: 'leaf@1', count: 3,
      over: { type: 'along', bone: 'stem' }, seed: 1
    }]
  }, { duration: 100, loop: false }, [{ at: 0, on: 'a', tween: { to: { x: 0.5 }, over: 10, easing: 'linear' } }]);
  // The play references leaf@1 from the scatter: supply it.
  play.assets.models['leaf@1'] = {
    kind: 'model', id: 'leaf', version: 1, status: 'draft', author: 'test', provenance: 'test',
    spec: {
      bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }],
      attachments: [{ id: 'blade', slot: 'main', bone: 'root', shape: { type: 'ellipse', w: 1, h: 1, color: '#3a7d44' } }],
      skins: { default: { main: 'blade' } }
    }
  };
  var run = mount(env.engine, play);
  step(run, 5);
  var leaves = nodeEls(run.mountEl, /^a\/leaf#\d+$/);
  assert.strictEqual(leaves.length, 3);
  approx(parseTransform(leaves[0].style).ty, 0, 0.001, 'along start');
  approx(parseTransform(leaves[1].style).ty, 2.5 * 36, 0.001, 'along mid');
  approx(parseTransform(leaves[2].style).ty, 5 * 36, 0.001, 'along end');
});

test('destroy removes the stage', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('story_20260820T161500Z.resolved.json'));
  run.handle.destroy();
  assert.strictEqual(run.mountEl.children.length, 0, 'destroy must remove the stage');
});

test('a second mount replaces the stage instead of stacking', function() {
  // One stage per element: a re-mount on the same element (the bootstrap
  // self-mount racing the fetch-driven mount in index.js, or a re-mount
  // after a new generation) must destroy the previous stage — its rAF loop
  // stopped and its DOM removed — never stack a second one. Separate
  // elements keep concurrent stages.
  var env = loadEngine();
  var el = makeEl();
  el.clientWidth = 640;
  el.clientHeight = 360;
  var state = { t: 0 };
  var opts = { size: { w: 640, h: 360 }, auto: false, clock: function() { return state.t; } };
  var play = readFixture('story_20260820T161500Z.resolved.json');
  var run1 = env.engine.mount(el, play, opts);
  assert.strictEqual(el.children.length, 1, 'first mount renders one stage');
  var run2 = env.engine.mount(el, play, opts);
  assert.strictEqual(el.children.length, 1, 'a second mount must replace, never stack');
  assert.strictEqual(el.children[0].getAttribute('data-stage'), 'troupe', 'the surviving stage is the new one');
  // The replaced handle is destroyed: stepping it must not resurrect a node.
  state.t = 100;
  run1.step(state.t);
  assert.strictEqual(el.children.length, 1, 'the replaced stage must not come back');
  // The live handle still drives the surviving stage.
  var before = el.children[0].children.length;
  state.t = 200;
  run2.step(state.t);
  assert.strictEqual(el.children[0].children.length, before, 'the live stage keeps rendering');
  // A different element keeps its own concurrent stage.
  var el2 = makeEl();
  el2.clientWidth = 640;
  el2.clientHeight = 360;
  env.engine.mount(el2, play, opts);
  assert.strictEqual(el.children.length, 1, 'mounting another element must not touch this stage');
  assert.strictEqual(el2.children.length, 1, 'the other element hosts its own stage');
});

test('bootstrap self-mounts a resolved play into #troupe', function() {
  // Phase 9 cutover: the engine bootstraps when TROUPE_PLAY is present and
  // #troupe exists — the serve frontend sets TROUPE_PLAY from
  // /api/v1/troupe/play/resolved and the engine renders without any other
  // wiring. An absent play leaves the stage empty (no seed, no fallback).
  var troupeEl = makeEl();
  troupeEl.clientWidth = 640;
  troupeEl.clientHeight = 360;
  var src = fs.readFileSync(ENGINE, 'utf8');
  var windowStub = {
    document: {
      readyState: 'complete',
      getElementById: function(id) { return id === 'troupe' ? troupeEl : null; },
      createElement: function() { return makeEl(); },
      addEventListener: function() {}
    },
    performance: { now: function() { return 0; } },
    // The auto loop's rAF never fires, so the mount stays inert and the
    // process can exit.
    requestAnimationFrame: function() { return 0; },
    cancelAnimationFrame: function() {},
    TROUPE_PLAY: readFixture('story_20260820T161500Z.resolved.json')
  };
  new Function('window', src)(windowStub);
  assert.ok(windowStub.TroupeEngine, 'engine must expose TroupeEngine');
  var stage = findOne(troupeEl, function(n) { return n.getAttribute('data-stage') === 'troupe'; });
  assert.ok(stage, 'bootstrap must mount the stage');
  var instances = findAll(stage, function(n) { return n.getAttribute('data-instance'); });
  assert.deepStrictEqual(instances.map(function(n) { return n.getAttribute('data-instance'); }).sort(),
    ['cat', 'dog', 'forest']);
});

test('auto mode plays once and fires onEnd at the timeline duration', function() {
  // One instance tweens x from 0.5 to 0.9 over 100ms (play duration 100ms).
  // The auto loop must run to the end, hold the final frame, and fire onEnd
  // exactly once with the duration — never restart from t=0.
  var play = playWith(
    { bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }] },
    { keyframes: [], duration: 50 },
    [{ at: 0, on: 'a', tween: { to: { x: 0.9 }, over: 100 } }]
  );
  var mountEl = makeEl();
  mountEl.clientWidth = 640;
  mountEl.clientHeight = 360;
  var rafQueue = [];
  var t = 0;
  var ended = [];
  var windowStub = {
    document: makeDocument(),
    performance: { now: function() { return t; } },
    requestAnimationFrame: function(fn) { rafQueue.push(fn); return rafQueue.length; },
    cancelAnimationFrame: function() {}
  };
  new Function('window', fs.readFileSync(ENGINE, 'utf8'))(windowStub);
  var handle = windowStub.TroupeEngine.mount(mountEl, play, {
    auto: true,
    clock: function() { return t; },
    onEnd: function(d) { ended.push(d); }
  });
  var a = findOne(mountEl, function(n) { return n.getAttribute('data-instance') === 'a'; });

  // Mid-tween frame: the instance is partway to the target (linear, f=0.5).
  t = 50; rafQueue.splice(0).forEach(function(fn) { fn(); });
  approx(parseTransform(a.style).tx, 0.7 * 640, 1, 'tween must be running mid-play');

  // A frame past the duration ends the play: the instance holds the target
  // (not the rest pose), onEnd fired once with the duration, the loop stops,
  // and handle.time() freezes at the duration.
  t = 150; rafQueue.splice(0).forEach(function(fn) { fn(); });
  approx(parseTransform(a.style).tx, 0.9 * 640, 1, 'play must hold the final tween target');
  assert.deepStrictEqual(ended, [100], 'onEnd must fire exactly once with the duration');
  assert.strictEqual(rafQueue.length, 0, 'the loop must stop after the play ends');
  assert.strictEqual(handle.time(), 100, 'time must freeze at the duration once ended');
  handle.destroy();
});

test('auto mode ends a static play (no timeline) on the first frame', function() {
  // A play with instances but no timeline entries has duration 0. It must
  // end immediately — never loop forever waiting for a duration that is 0.
  var play = playWith(
    { bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }] },
    { keyframes: [], duration: 50 },
    []
  );
  var mountEl = makeEl();
  mountEl.clientWidth = 640;
  mountEl.clientHeight = 360;
  var rafQueue = [];
  var windowStub = {
    document: makeDocument(),
    performance: { now: function() { return 0; } },
    requestAnimationFrame: function(fn) { rafQueue.push(fn); return rafQueue.length; },
    cancelAnimationFrame: function() {}
  };
  new Function('window', fs.readFileSync(ENGINE, 'utf8'))(windowStub);
  var ended = 0;
  var handle = windowStub.TroupeEngine.mount(mountEl, play, {
    auto: true,
    clock: function() { return 0; },
    onEnd: function() { ended++; }
  });
  assert.strictEqual(ended, 1, 'a static play must end on the first frame, not loop forever');
  assert.strictEqual(rafQueue.length, 0, 'a static play must not schedule another frame');
  assert.strictEqual(handle.time(), 0, 'time is 0 for a static play');
  handle.destroy();
});

test('bootstrap leaves the stage empty without a play', function() {
  var troupeEl = makeEl();
  troupeEl.clientWidth = 640;
  troupeEl.clientHeight = 360;
  var src = fs.readFileSync(ENGINE, 'utf8');
  var windowStub = {
    document: {
      readyState: 'complete',
      getElementById: function(id) { return id === 'troupe' ? troupeEl : null; },
      createElement: function() { return makeEl(); },
      addEventListener: function() {}
    },
    performance: { now: function() { return 0; } },
    TROUPE_PLAY: undefined
  };
  new Function('window', src)(windowStub);
  assert.strictEqual(troupeEl.children.length, 0,
    'no play means no play — the empty stage renders nothing');
});

// ── Paint: flat colour and gradient fill ─────────────────────────────────
// One model with two attachments: one flat, one filled. The fill paints a
// gradient over a transparent background, so its stops composite with the
// scene; a flat colour keeps the old paint path.
function paintPlay(shape) {
  return {
    play: {
      kind: 'play', id: 'test_20260821T000000Z', status: 'submitted', author: 'test', provenance: 'test',
      spec: { instances: [{ id: 'a', model: 'a@1', role: 'actor', scale: 1, x: 0.5, y: 0.5 }], timeline: [] }
    },
    assets: {
      models: {
        'a@1': {
          kind: 'model', id: 'a', version: 1, status: 'draft', author: 'test', provenance: 'test',
          spec: {
            bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }],
            attachments: [{ id: 'card', slot: 'main', bone: 'root', shape: shape }],
            skins: { default: { main: 'card' } }
          }
        }
      },
      voices: {}, sounds: {}, clips: {}, gags: {}
    }
  };
}

test('a gradient fill paints over a transparent background', function() {
  var env = loadEngine();
  var run = mount(env.engine, paintPlay({
    type: 'rect', w: 4, h: 2,
    fill: {
      type: 'linear', angle: 20,
      stops: [{ at: 0, color: '#22304a' }, { at: 1, color: '#6d8fb8', opacity: 0.8 }]
    }
  }));
  var card = findOne(run.mountEl, function(n) { return n.getAttribute('data-slot') === 'main'; });
  assert.strictEqual(card.style.backgroundImage,
    'linear-gradient(20deg, #22304a 0%, rgba(109,143,184,0.8) 100%)');
  assert.strictEqual(card.style.background, 'transparent',
    'an opaque background under a gradient would composite the stops against it');
});

test('a radial fill centres its stops in the shape box', function() {
  var env = loadEngine();
  var run = mount(env.engine, paintPlay({
    type: 'ellipse', w: 2, h: 2,
    fill: {
      type: 'radial', at: [0.35, 0.3], r: 0.7,
      stops: [{ at: 0, color: '#ffffff' }, { at: 1, color: '#000000' }]
    }
  }));
  var card = findOne(run.mountEl, function(n) { return n.getAttribute('data-slot') === 'main'; });
  assert.strictEqual(card.style.backgroundImage,
    'radial-gradient(ellipse 70% 70% at 35% 30%, #ffffff 0%, #000000 100%)');
});

// ── Depth: the ground plane owns the scale ───────────────────────────────
// A pinhole camera on a flat floor puts a ground point at distance z on
// screen y - horizon = f·h/z, and its size is proportional to 1/z, so
// scale = scale_at·(y - horizon)/(at - horizon). The stage declares the three
// numbers; the playwright authors only y.
function groundPlay(ground, y, tweenTo, scale) {
  var spec = {
    ground: ground,
    instances: [{ id: 'a', model: 'a@1', role: 'actor', x: 0.5, y: y }],
    timeline: tweenTo ? [{ at: 0, on: 'a', tween: { to: tweenTo, over: 1000, easing: 'linear' } }] : []
  };
  if (scale !== undefined) spec.instances[0].scale = scale;
  return {
    play: {
      kind: 'play', id: 'test_20260821T000000Z', status: 'submitted', author: 'test', provenance: 'test',
      spec: spec
    },
    assets: {
      models: {
        'a@1': {
          kind: 'model', id: 'a', version: 1, status: 'draft', author: 'test', provenance: 'test',
          spec: {
            bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }],
            attachments: [{ id: 'card', slot: 'main', bone: 'root', shape: { type: 'rect', w: 2, h: 2, color: '#ffffff' } }],
            skins: { default: { main: 'card' } }
          }
        }
      },
      voices: {}, sounds: {}, clips: {}, gags: {}
    }
  };
}

test('the ground derives the scale from the feet line', function() {
  var env = loadEngine();
  var ground = { horizon: 0.42, at: 0.90, scale: 0.80 };
  var run = mount(env.engine, groundPlay(ground, 0.90));
  step(run, 0);
  var a = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'a'; });
  var t = parseTransform(a.style);
  approx(t.sx, 0.80, 1e-9, 'scale at the declared feet line');
  approx(t.ty, 0.90 * 360, 1e-9, 'the feet stay on their line');
});

test('a walk into the distance derives every scale from one law', function() {
  var env = loadEngine();
  var ground = { horizon: 0.42, at: 0.90, scale: 0.80 };
  var run = mount(env.engine, groundPlay(ground, 0.90, { y: 0.78 }));
  var a = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'a'; });
  var want = function(y) { return 0.80 * (y - ground.horizon) / (ground.at - ground.horizon); };

  step(run, 0);
  approx(parseTransform(a.style).sx, want(0.90), 1e-9, 'start of the walk');
  step(run, 500);
  approx(parseTransform(a.style).sx, want(0.84), 1e-9, 'mid walk, scale follows y');
  approx(parseTransform(a.style).ty, 0.84 * 360, 1e-9, 'feet on the interpolated line');
  step(run, 1000);
  approx(parseTransform(a.style).sx, want(0.78), 1e-9, 'end of the walk');
});

test('an instance that states a scale keeps it, above the floor', function() {
  var env = loadEngine();
  var ground = { horizon: 0.42, at: 0.90, scale: 0.80 };
  // A backdrop names its own scale, so the ground leaves it alone: the sky is
  // not standing on the floor.
  var play = groundPlay(ground, 0.2, null, 2);
  var run = mount(env.engine, play);
  step(run, 0);
  var a = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'a'; });
  approx(parseTransform(a.style).sx, 2, 1e-9, 'a stated scale is the authority');
});

test('a feet line at or behind the horizon renders nothing', function() {
  var env = loadEngine();
  var ground = { horizon: 0.42, at: 0.90, scale: 0.80 };
  var run = mount(env.engine, groundPlay(ground, 0.42));
  step(run, 0);
  var a = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'a'; });
  approx(parseTransform(a.style).sx, 0, 1e-9, 'an actor at the horizon shrinks to nothing');
});

// ── Solids: one camera, one light, painter's order ───────────────────────
// A solid is 3D geometry the engine projects, shades and orders by itself:
// the playwright authors model coordinates, never pixels. The ground states
// how far the at line lies (z, in camera heights) and is then a full pinhole
// camera; the 2D rig is its z = 0 plane.
function solidPlay(geometry, opts) {
  opts = opts || {};
  var spec = {
    instances: [{
      id: 'room', model: 'room@1', role: 'set',
      x: opts.x === undefined ? 0.5 : opts.x,
      y: opts.y === undefined ? 0.90 : opts.y
    }],
    timeline: []
  };
  if (opts.ground !== null) {
    spec.ground = opts.ground || { horizon: 0.42, at: 0.90, scale: 0.80, z: 2 };
  }
  if (opts.light) spec.light = opts.light;
  if (opts.atmosphere) spec.atmosphere = opts.atmosphere;
  if (opts.focus) spec.depthOfField = opts.focus;
  return {
    play: {
      kind: 'play', id: 'test_20260821T000000Z', status: 'submitted', author: 'test', provenance: 'test',
      spec: spec
    },
    assets: {
      models: {
        'room@1': {
          kind: 'model', id: 'room', version: 1, status: 'draft', author: 'test', provenance: 'test',
          spec: { geometry: geometry }
        }
      },
      voices: {}, sounds: {}, clips: {}, gags: {}
    }
  };
}

function worldLayer(run) {
  return findOne(run.mountEl, function(n) { return n.getAttribute('data-world') === 'troupe'; });
}

function faceEls(run) {
  return worldLayer(run).children;
}

// A face's projected corners in stage pixels: the box the engine sized, and
// the clip-polygon percentages inside it.
function facePoly(el) {
  var w = parseFloat(el.style.width), h = parseFloat(el.style.height);
  var x0 = parseFloat(el.style.left), y0 = parseFloat(el.style.top);
  var m = (el.style.clipPath || '').match(/polygon\(([^)]*)\)/);
  assert.ok(m, 'a solid face carries a clip-path polygon');
  var parts = m[1].split(',');
  var out = [];
  for (var i = 0; i < parts.length; i++) {
    var xy = parts[i].trim().split(/\s+/);
    out.push({ x: x0 + parseFloat(xy[0]) * w / 100, y: y0 + parseFloat(xy[1]) * h / 100 });
  }
  return out;
}

function hexValue(hex) {
  return parseInt((hex || '#000000').substr(1), 16);
}

test('a solid on the z=0 plane lands where the 2D rig draws it', function() {
  var env = loadEngine();
  // The rig places local (x, y) at (0.5·W + s·x·u, 0.9·H + s·y·u) with
  // u = H/10 and s = 0.8 at the declared feet line. The camera must agree,
  // because the rig is the z = 0 slice of the same projection.
  var quad = { type: 'quad', corners: [[0, 0, 0], [10, 0, 0], [10, 10, 0], [0, 10, 0]], color: '#ffffff' };
  var run = mount(env.engine, solidPlay([quad]));
  var faces = faceEls(run);
  assert.strictEqual(faces.length, 1, 'one quad is one face');
  var poly = facePoly(faces[0]);
  var u = 360 / 10, s = 0.8;
  var x0 = 0.5 * 640, y0 = 0.90 * 360;
  approx(poly[0].x, x0, 0.5, 'the quad origin sits on the instance origin');
  approx(poly[0].y, y0, 0.5, 'the quad origin sits on the feet line');
  approx(poly[2].x, x0 + 10 * s * u, 0.5, 'x follows the rig scale');
  approx(poly[2].y, y0 + 10 * s * u, 0.5, 'y follows the rig scale');
});

test('depth shrinks a solid and lifts it toward the horizon', function() {
  var env = loadEngine();
  var face = function(z) { return { type: 'quad', corners: [[0, 0, z], [10, 0, z], [10, 10, z], [0, 10, z]], color: '#ffffff' }; };
  var run = mount(env.engine, solidPlay([face(0), face(20)]));
  var faces = faceEls(run);
  assert.strictEqual(faces.length, 2, 'both quads are drawn');
  var far = parseFloat(faces[0].style.height);
  var near = parseFloat(faces[1].style.height);
  assert.ok(far < near, 'the far quad is smaller: ' + far + ' < ' + near);
  // Painter's order: the far face is appended first, so the near one covers it.
  var farBottom = parseFloat(faces[0].style.top) + far;
  var nearBottom = parseFloat(faces[1].style.top) + near;
  assert.ok(farBottom < nearBottom, 'the far quad ends nearer the horizon');
});

test('a box paints only the faces the camera can see', function() {
  var env = loadEngine();
  // A low slab: the camera is above it and in front, so its top and its near
  // face are the only two of its six the eye can reach.
  var box = { type: 'box', at: [-4, -2, -4], size: [8, 2, 8], color: '#808080' };
  var run = mount(env.engine, solidPlay([box]));
  assert.strictEqual(faceEls(run).length, 2, 'a closed solid culls the faces pointing away');
});

test('one light shades the faces it reaches', function() {
  var env = loadEngine();
  var floor = { type: 'quad', corners: [[-5, 0, -5], [5, 0, -5], [5, 0, 5], [-5, 0, 5]], color: '#808080' };
  var wall = { type: 'quad', corners: [[-5, -5, 5], [5, -5, 5], [5, 0, 5], [-5, 0, 5]], color: '#808080' };
  // Overhead light, ambient floor 0.2: the floor faces it at full, the wall
  // gets the ambient term alone.
  var run = mount(env.engine, solidPlay([floor, wall], { light: { az: 0, el: 90, ambient: 0.2 } }));
  var faces = faceEls(run);
  assert.strictEqual(faces.length, 2);
  // Painter's order puts the far wall first.
  assert.strictEqual(faces[0].style.background, '#1a1a1a', 'the unlit wall falls to ambient');
  assert.strictEqual(faces[1].style.background, '#808080', 'the lit floor keeps its albedo');
});

test('distance haze washes far faces toward the air colour', function() {
  var env = loadEngine();
  var face = function(z) { return { type: 'quad', corners: [[0, 0, z], [10, 0, z], [10, 10, z], [0, 10, z]], color: '#000000' }; };
  var run = mount(env.engine, solidPlay([face(0), face(20)], {
    light: { az: 0, el: 90, ambient: 0.2 },
    atmosphere: { color: '#ffffff', density: 0.2 }
  }));
  var faces = faceEls(run);
  var far = hexValue(faces[0].style.background);
  var near = hexValue(faces[1].style.background);
  assert.ok(near > 0, 'the near face picks up some air: ' + faces[1].style.background);
  assert.ok(far > near, 'the far face picks up more: ' + faces[0].style.background + ' > ' + faces[1].style.background);
  assert.ok(far < 0xffffff, 'the far face is washed out, never erased');
});

test('a prism paints its camera-facing facets and its top cap', function() {
  var env = loadEngine();
  var prism = { type: 'prism', at: [0, -3, 0], r: 3, h: 6, sides: 8, color: '#707070' };
  var run = mount(env.engine, solidPlay([prism]));
  var faces = faceEls(run);
  assert.ok(faces.length > 1 && faces.length < 10, 'some of the eight facets are culled, got ' + faces.length);
  var caps = 0;
  for (var i = 0; i < faces.length; i++) {
    if (facePoly(faces[i]).length === 8) caps++;
  }
  assert.strictEqual(caps, 1, 'the top cap is an 8-gon; the bottom cap faces away');
});

// An actor and the set share one depth order: a prop nearer than the actor
// paints over it, a prop beyond it does not.
test('a prop in front of an actor paints over it, one behind it does not', function() {
  var env = loadEngine();
  var quad = function(z) {
    return { type: 'quad', corners: [[-5, 0, z], [5, 0, z], [5, 5, z], [-5, 5, z]], color: '#ffffff' };
  };
  var play = solidPlay([quad(-6), quad(20)]);
  play.assets.models['actor@1'] = {
    kind: 'model', id: 'actor', version: 1, status: 'draft', author: 'test', provenance: 'test',
    spec: {
      bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }],
      attachments: [{ id: 'card', slot: 'main', bone: 'root', shape: { type: 'rect', w: 2, h: 2, color: '#ffffff' } }],
      skins: { default: { main: 'card' } }
    }
  };
  play.play.spec.instances.push({ id: 'cat', model: 'actor@1', role: 'actor', x: 0.5, y: 0.90 });
  var run = mount(env.engine, play);
  step(run, 0);
  var cat = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'cat'; });
  var faces = faceEls(run);
  assert.strictEqual(faces.length, 2, 'both quads are drawn');
  var catLayer = parseFloat(cat.style.zIndex);
  var nearLayer = parseFloat(faces[1].style.zIndex);
  var farLayer = parseFloat(faces[0].style.zIndex);
  assert.ok(nearLayer > catLayer, 'the near prop paints over the actor: ' + nearLayer + ' > ' + catLayer);
  assert.ok(farLayer < catLayer, 'the far prop stays behind the actor: ' + farLayer + ' < ' + catLayer);
});

test('a backdrop above the horizon sits behind the set', function() {
  var env = loadEngine();
  var quad = { type: 'quad', corners: [[-5, 0, 0], [5, 0, 0], [5, 5, 0], [-5, 5, 0]], color: '#ffffff' };
  var play = solidPlay([quad]);
  play.play.spec.instances.push({ id: 'sky', model: 'sky@1', role: 'backdrop', x: 0.5, y: 0.20, scale: 2 });
  play.assets.models['sky@1'] = {
    kind: 'model', id: 'sky', version: 1, status: 'draft', author: 'test', provenance: 'test',
    spec: {
      bones: [{ id: 'root', parent: null, x: 0, y: 0, rot: 0, length: 0 }],
      attachments: [{ id: 'card', slot: 'main', bone: 'root', shape: { type: 'rect', w: 2, h: 2, color: '#ffffff' } }],
      skins: { default: { main: 'card' } }
    }
  };
  var run = mount(env.engine, play);
  step(run, 0);
  var sky = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'sky'; });
  assert.ok(parseFloat(sky.style.zIndex) < parseFloat(faceEls(run)[0].style.zIndex),
    'a floating backdrop has no depth, so it sits behind every projected face');
});

test('a play without a ground draws no solids', function() {
  var env = loadEngine();
  var quad = { type: 'quad', corners: [[0, 0, 0], [1, 0, 0], [1, 1, 0], [0, 1, 0]], color: '#ffffff' };
  var run = mount(env.engine, solidPlay([quad], { ground: null }));
  assert.strictEqual(faceEls(run).length, 0, 'a solid needs the camera to be placed in');
});

test('a solid behind the near plane is skipped', function() {
  var env = loadEngine();
  var behind = { type: 'quad', corners: [[0, 0, -13], [10, 0, -13], [10, 10, -13], [0, 10, -13]], color: '#ffffff' };
  var ahead = { type: 'quad', corners: [[0, 0, 0], [10, 0, 0], [10, 10, 0], [0, 10, 0]], color: '#ffffff' };
  var run = mount(env.engine, solidPlay([behind, ahead]));
  assert.strictEqual(faceEls(run).length, 1, 'the quad behind the camera has no projection');
});

test('a solid that crosses the near plane is cut, never dropped', function() {
  var env = loadEngine();
  // The instance stands at depth 2 and one model unit is 1/6 camera height, so
  // the near plane sits at local z = -9. This quad runs from z -20 to z 20:
  // the engine cuts it at the plane instead of losing the whole surface.
  var crossing = { type: 'quad', corners: [[-6, -6, -20], [6, -6, -20], [6, 0, 20], [-6, 0, 20]], color: '#ffffff' };
  var run = mount(env.engine, solidPlay([crossing]));
  var faces = faceEls(run);
  assert.strictEqual(faces.length, 1, 'the surface is cut, not skipped');
  var poly = facePoly(faces[0]);
  assert.ok(poly.length >= 3, 'the cut leaves a polygon');
  var bottom = Math.max.apply(null, poly.map(function(p) { return p.y; }));
  assert.ok(bottom < 4 * 360, 'the cut keeps the projection finite: ' + bottom);
});

test('a floor lies under the props that stand on it', function() {
  var env = loadEngine();
  // A floor running to z 40 and a box standing at z 30. The floor's average
  // corner is nearer than the box's, so sorting by the average would paint the
  // floor over the prop and the prop would vanish; its far edge is not.
  var floor = { type: 'quad', corners: [[-20, 0, -6], [20, 0, -6], [20, 0, 40], [-20, 0, 40]], color: '#ff0000' };
  var box = { type: 'box', at: [-2, -3, 30], size: [4, 3, 4], color: '#00ff00' };
  var run = mount(env.engine, solidPlay([floor, box], { light: { az: 0, el: 90, ambient: 1 } }));
  var faces = faceEls(run);
  assert.ok(faces.length > 1, 'the floor and the visible box faces are drawn');
  assert.strictEqual(faces[0].style.background, '#ff0000', 'the floor is painted first');
  for (var i = 1; i < faces.length; i++) {
    assert.strictEqual(faces[i].style.background, '#00ff00', 'every box face paints over the floor');
  }
});

// ── Depth of field: one focus line, a blur that grows with distance ──────
test('a face off the focus line blurs, the sharp line does not', function() {
  var env = loadEngine();
  var face = function(z) { return { type: 'quad', corners: [[0, 0, z], [10, 0, z], [10, 10, z], [0, 10, z]], color: '#ffffff' }; };
  // The focus line is the instance's own feet line, so the z = 0 quad is at
  // the focus depth and the quad at z 30 is five reaches away: fully blurred.
  var run = mount(env.engine, solidPlay([face(0), face(30)], { focus: { at: 0.90, range: 0.5, blur: 4 } }));
  var faces = faceEls(run);
  assert.strictEqual(faces.length, 2, 'both quads are drawn');
  assert.strictEqual(faces[0].style.filter, 'blur(4.0px)', 'the far quad is defocused');
  assert.strictEqual(faces[1].style.filter, undefined, 'the quad on the focus line stays sharp');
});

test('an actor that walks away from the focus line defocuses', function() {
  var env = loadEngine();
  var ground = { horizon: 0.42, at: 0.90, scale: 0.80 };
  var play = groundPlay(ground, 0.90, { y: 0.54 });
  play.play.spec.depthOfField = { at: 0.90, range: 0.5, blur: 3 };
  var run = mount(env.engine, play);
  var a = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'a'; });
  step(run, 0);
  assert.strictEqual(a.style.filter, undefined, 'an actor on the focus line stays sharp');
  step(run, 1000);
  assert.strictEqual(a.style.filter, 'blur(3.0px)', 'the walk away defocuses the actor');
});

test('the depth reference set draws a room, two actors and one focus', function() {
  var env = loadEngine();
  var run = mount(env.engine, readFixture('depth_20261212T120000Z.resolved.json'));
  step(run, 0);
  var faces = faceEls(run);
  assert.ok(faces.length >= 18, 'the room projects its floor, walls, box and column: ' + faces.length);
  var blurred = 0;
  for (var i = 0; i < faces.length; i++) {
    assert.ok(faces[i].style.clipPath, 'every face is a clipped polygon');
    if (faces[i].style.filter) blurred++;
  }
  assert.ok(blurred > 0, 'the far set is defocused');
  var cat = findOne(run.mountEl, function(n) { return n.getAttribute('data-instance') === 'cat'; });
  assert.strictEqual(cat.style.filter, undefined, 'the actor on the focus line stays sharp');
  assert.ok(parseFloat(cat.style.zIndex) > parseFloat(faces[faces.length - 1].style.zIndex),
    'the actor paints over the prop it stands in front of');
});

// ── Runner ───────────────────────────────────────────────────────────────
var failures = 0;
for (var i = 0; i < tests.length; i++) {
  try {
    tests[i].fn();
    console.log('ok - ' + tests[i].name);
  } catch (e) {
    failures++;
    console.error('FAIL - ' + tests[i].name);
    console.error('  ' + (e && e.message));
  }
}
console.log('\n' + (tests.length - failures) + '/' + tests.length + ' engine tests passed');
process.exit(failures ? 1 : 0);
