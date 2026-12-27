// Plain-Node proof for the DOM-independent skip control (phase 8 of
// 2026-12-27-series-skippable): the half-open segment lookup, the kind labels
// and the createSkipControl state machine, plus the one-line wiring the
// player gives it.
//
//   node cmd/serve/frontend_test/skippable.test.js

'use strict';

var assert = require('assert');
var fs = require('fs');
var path = require('path');
var vm = require('vm');

var FRONTEND = path.join(__dirname, '..', 'frontend');
var INDEX_JS = path.join(FRONTEND, 'index.js');
var INDEX_HTML = path.join(FRONTEND, 'index.html');
var SKIPPABLE_JS = path.join(FRONTEND, 'skippable.js');

var skippable = require(SKIPPABLE_JS);
var findSkippable = skippable.findSkippable;
var skippableLabel = skippable.skippableLabel;
var createSkipControl = skippable.createSkipControl;

var passed = [];

function test(name, fn) {
  fn();
  passed.push(name);
}

// makeButton is the smallest element satisfying deps.button: setText and
// setVisible, recording what the control asked for.
function makeButton() {
  return {
    text: null,
    visible: null,
    setText: function(text) { this.text = text; },
    setVisible: function(visible) { this.visible = visible; }
  };
}

function makeCancelButton() {
  return makeButton();
}

// makeControl wires createSkipControl over a recording button, a settable
// clock and a recording seekTo. `respond(responses)` answers by item id; a
// missing response stays pending until the test delivers it, which is how the
// late-response and clear-on-load cases are driven.
function makeControl(responses) {
  var pending = [];
  var seeked = [];
  var clock = { time: 0 };
  var button = makeButton();
  var cancelButton = makeCancelButton();
  var control = createSkipControl({
    button: button,
    cancelButton: cancelButton,
    currentTime: function() { return clock.time; },
    fetchSegments: function(itemId, done) {
      var response = responses && responses[itemId];
      if (response) {
        respond(itemId, response.status, response.body, done);
        return;
      }
      pending.push({ itemId: itemId, done: done });
    },
    seekTo: function(sec) { seeked.push(sec); }
  });
  return {
    control: control,
    button: button,
    cancelButton: cancelButton,
    seeked: seeked,
    clock: clock,
    pending: pending,
    // deliver answers a pending request the way the player's
    // fetchSkippableSegments does: a non-200 answers an error.
    deliver: function(itemId, status, body) {
      var match = pending.filter(function(entry) { return entry.itemId === itemId; });
      pending = pending.filter(function(entry) { return entry.itemId !== itemId; });
      assert.ok(match.length > 0, 'no pending request for ' + itemId);
      match.forEach(function(entry) { respond(itemId, status, body, entry.done); });
    }
  };
}

// respond mirrors the player's fetchSkippableSegments (index.js): a non-200
// answers done(err), a 200 body is JSON.parse'd, and a body that is not JSON
// answers done(err).
function respond(itemId, status, body, done) {
  if (status < 200 || status >= 300) {
    done(new Error('GET /gallery/skippable status ' + status), null);
    return;
  }
  var json;
  try {
    json = JSON.parse(body);
  } catch (e) {
    done(e, null);
    return;
  }
  done(null, json);
}

function segmentsResponse(segments) {
  return { status: 200, body: JSON.stringify({ segments: segments }) };
}

test('findSkippable boundaries (skippable.find.1, K4)', function() {
  var segments = [
    { startSec: 12, endSec: 74, kind: 'recap' },
    { startSec: 74, endSec: 90, kind: 'credits' }
  ];
  assert.strictEqual(findSkippable(segments, 11.9), null, 'before the first segment');
  assert.strictEqual(findSkippable(segments, 12), segments[0], 'start is inclusive');
  assert.strictEqual(findSkippable(segments, 73.9), segments[0], 'inside the first segment');
  assert.strictEqual(findSkippable(segments, 74), segments[1], 'the boundary belongs to the next segment');
  assert.strictEqual(findSkippable(segments, 89.999), segments[1], 'inside the second segment');
  assert.strictEqual(findSkippable(segments, 90), null, 'end is exclusive');
});

test('findSkippable empty (skippable.find.1)', function() {
  assert.strictEqual(findSkippable([], 1), null, 'an empty list matches nothing');
  assert.strictEqual(findSkippable(null, 1), null, 'null matches nothing');
  assert.strictEqual(findSkippable(undefined, 1), null, 'undefined matches nothing');
  assert.strictEqual(findSkippable('segments', 1), null, 'a non-array matches nothing');
  assert.strictEqual(findSkippable({ 0: { startSec: 0, endSec: 9 } }, 1), null, 'an object is not a list');

  var segments = [{ startSec: 12, endSec: 74, kind: 'intro' }];
  assert.strictEqual(findSkippable(segments, NaN), null, 'NaN matches nothing');
  assert.strictEqual(findSkippable(segments, -5), null, 'a negative time matches nothing');
  assert.strictEqual(findSkippable(segments, '20'), null, 'a non-numeric time matches nothing');

  var broken = [
    { startSec: NaN, endSec: 74, kind: 'intro' },
    { startSec: 0, endSec: Infinity, kind: 'intro' },
    { startSec: '0', endSec: '74', kind: 'intro' },
    { kind: 'intro' },
    null
  ];
  assert.strictEqual(findSkippable(broken, 20), null, 'a segment with non-finite bounds is skipped');
  assert.strictEqual(
    findSkippable(broken.concat([{ startSec: 10, endSec: 30, kind: 'bumper' }]), 20).kind,
    'bumper',
    'a sound segment beside broken ones still matches'
  );

  // The error-management row: a NaN or negative currentTime matches no segment
  // and the button stays hidden.
  var h = makeControl({ a: segmentsResponse([{ startSec: 0, endSec: 90, kind: 'intro' }]) });
  h.control.load('a');
  [NaN, -1, -0.5].forEach(function(time) {
    h.clock.time = time;
    h.control.update();
    assert.strictEqual(h.button.visible, false, 'currentTime ' + time + ' hides the button');
  });
});

test('labels (skippable.label.1, K5)', function() {
  assert.strictEqual(skippableLabel('recap'), 'Skip recap');
  assert.strictEqual(skippableLabel('intro'), 'Skip intro');
  assert.strictEqual(skippableLabel('credits'), 'Skip credits');
  assert.strictEqual(skippableLabel('preview'), 'Skip preview');
  assert.strictEqual(skippableLabel('bumper'), 'Skip bumper');
  assert.strictEqual(skippableLabel('other'), 'Skip');
  assert.strictEqual(skippableLabel(''), 'Skip');
  assert.strictEqual(skippableLabel('unknown'), 'Skip');
  assert.strictEqual(skippableLabel(undefined), 'Skip');
  assert.strictEqual(skippableLabel(null), 'Skip');
  assert.strictEqual(skippableLabel('constructor'), 'Skip', 'a prototype key is not a kind');
  ['recap', 'intro', 'credits', 'preview', 'bumper', 'other', '', undefined].forEach(function(kind) {
    assert.ok(skippableLabel(kind).length > 0, 'no kind yields an empty label');
  });
  assert.strictEqual(skippable.skippableWatchLabel('intro'), 'Watch intro');
  assert.strictEqual(skippable.skippableWatchLabel('credits'), 'Watch credits');
  assert.strictEqual(skippable.skippableWatchLabel('other'), 'Watch');
  assert.strictEqual(skippable.skippableWatchLabel('constructor'), 'Watch');
  assert.strictEqual(skippable.skippableCountdownLabel('intro', 5), 'Skip intro in 5s');
  assert.strictEqual(skippable.skippableCountdownLabel('recap', 1), 'Skip recap in 1s');
});

test('update shows and hides (skipcontrol.update.1, K4, R5)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');

  h.clock.time = 11;
  h.control.update();
  assert.strictEqual(h.button.visible, false, 'hidden before the segment');
  assert.strictEqual(h.cancelButton.visible, false, 'the watch button is hidden before the segment');

  h.clock.time = 12;
  h.control.update();
  assert.strictEqual(h.button.visible, true, 'visible at the segment start');
  assert.strictEqual(h.button.text, 'Skip intro in 5s', 'labelled by the segment kind with the countdown');
  assert.strictEqual(h.cancelButton.visible, true, 'the watch button appears with the countdown');
  assert.strictEqual(h.cancelButton.text, 'Watch intro', 'the watch button names the kind');

  h.clock.time = 90;
  h.control.update();
  assert.strictEqual(h.button.visible, false, 'hidden again after the segment');
  assert.strictEqual(h.cancelButton.visible, false, 'the watch button hides after the segment');
});

test('countdown ticks while playing (skipcontrol.auto.1)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');

  h.clock.time = 12;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip intro in 5s');
  h.clock.time = 13;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip intro in 4s');
  h.clock.time = 14.5;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip intro in 3s');
  h.clock.time = 16.9;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip intro in 1s');
  assert.deepStrictEqual(h.seeked, [], 'the countdown never seeks before it reaches zero');
  h.clock.time = 16.999;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [], 'calls at the same media time do not advance it');
});

test('auto-seeks after five seconds once (skipcontrol.auto.2)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');

  h.clock.time = 12;
  h.control.update();
  h.clock.time = 17;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [74], 'five seconds of media time skips to the segment end');
  assert.strictEqual(h.button.text, 'Skip intro', 'the countdown label drops after the skip');
  assert.strictEqual(h.cancelButton.visible, false, 'the watch button hides after the skip');

  h.clock.time = 20;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [74], 'rewinding into the segment does not skip it again');
});

test('cancel keeps the intro (skipcontrol.cancel.1)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');

  h.clock.time = 12;
  h.control.update();
  h.control.cancel();
  assert.deepStrictEqual(h.seeked, [], 'cancelling never seeks');
  assert.strictEqual(h.button.text, 'Skip intro', 'the manual skip button stays');
  assert.strictEqual(h.cancelButton.visible, false, 'the watch button hides after cancelling');

  h.clock.time = 60;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [], 'a cancelled segment never auto-skips');

  h.control.click();
  assert.deepStrictEqual(h.seeked, [74], 'the viewer can still skip manually');
});

test('cancel without a live countdown is a no-op (skipcontrol.cancel.2)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');
  h.control.cancel();
  assert.deepStrictEqual(h.seeked, [], 'cancelling before the segment seeks nothing');

  h.clock.time = 20;
  h.control.update();
  h.control.cancel();
  h.control.cancel();
  h.clock.time = 60;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [], 'a double cancel stays cancelled');
});

test('backward seek restarts the countdown (skipcontrol.auto.3)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'credits' }]) });
  h.control.load('a');

  h.clock.time = 20;
  h.control.update();
  h.clock.time = 24;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip credits in 1s');

  h.clock.time = 15;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip credits in 5s', 'a rewind inside the segment resets the countdown');
  h.clock.time = 19;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [], 'four seconds after the rewind is not enough');
  h.clock.time = 20;
  h.control.update();
  assert.deepStrictEqual(h.seeked, [74], 'five seconds after the rewind skips');
});

test('each segment has its own countdown (skipcontrol.auto.4)', function() {
  var h = makeControl({
    a: segmentsResponse([
      { startSec: 12, endSec: 20, kind: 'recap' },
      { startSec: 20, endSec: 74, kind: 'intro' }
    ])
  });
  h.control.load('a');

  h.clock.time = 12;
  h.control.update();
  h.clock.time = 15;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip recap in 2s');

  h.clock.time = 20;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip intro in 5s', 'the next segment starts its own countdown');
  assert.deepStrictEqual(h.seeked, [], 'leaving the first segment never seeks');
});

test('click seeks to the end (skipcontrol.click.1, skipcontrol.click.2, R5)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');
  h.clock.time = 20;
  h.control.update();
  assert.strictEqual(h.button.visible, true);

  h.control.click();
  assert.deepStrictEqual(h.seeked, [74], 'one seek to the active segment end');
  assert.strictEqual(h.button.visible, true, 'the click keeps the button visible');
  assert.strictEqual(h.button.text, 'Skip intro', 'the click keeps the segment label');

  h.clock.time = 74;
  h.control.update();
  assert.strictEqual(h.button.visible, false, 'the next update hides the button');
  assert.deepStrictEqual(h.seeked, [74], 'the click issued one seek only');
});

test('click with no segment (skipcontrol.click.1, R5)', function() {
  var h = makeControl({ a: segmentsResponse([{ startSec: 12, endSec: 74, kind: 'intro' }]) });
  h.control.load('a');
  h.clock.time = 20;
  h.control.update();

  h.clock.time = 80;
  h.control.update();
  h.control.click();
  assert.deepStrictEqual(h.seeked, [], 'a click outside every segment seeks nothing');

  h.clock.time = 0;
  h.control.update();
  h.control.click();
  assert.deepStrictEqual(h.seeked, [], 'a click before every segment seeks nothing');
});

test('load clears and hides (skipcontrol.load.1, K6)', function() {
  var live = makeControl({});
  live.control.load('a');
  live.deliver('a', 200, JSON.stringify({ segments: [{ startSec: 12, endSec: 74, kind: 'intro' }] }));
  live.clock.time = 20;
  live.control.update();
  assert.strictEqual(live.button.visible, true, 'the first item shows its segment');
  live.control.cancel();

  live.control.load('b');
  assert.strictEqual(live.button.visible, false, 'loading an item hides the button at once');
  assert.strictEqual(live.cancelButton.visible, false, 'loading an item hides the watch button at once');
  live.control.update();
  assert.strictEqual(live.button.visible, false, 'the previous segments are dropped');
  assert.strictEqual(live.pending.length, 1, 'the new item request is in flight');
  live.deliver('b', 200, JSON.stringify({ segments: [] }));
  live.control.update();
  assert.strictEqual(live.button.visible, false, 'an item with no segments stays hidden');
  assert.deepStrictEqual(live.seeked, [], 'the load path never seeks');

  live.control.load('a');
  live.deliver('a', 200, JSON.stringify({ segments: [{ startSec: 12, endSec: 74, kind: 'intro' }] }));
  live.clock.time = 20;
  live.control.update();
  assert.strictEqual(live.button.text, 'Skip intro in 5s', 'a reload re-arms a cancelled segment');
});

test('late response ignored (skipcontrol.load.1, K6)', function() {
  var h = makeControl({});
  h.control.load('a');
  h.control.load('b');

  h.deliver('b', 200, JSON.stringify({ segments: [{ startSec: 100, endSec: 200, kind: 'credits' }] }));
  h.clock.time = 150;
  h.control.update();
  assert.strictEqual(h.button.text, 'Skip credits in 5s', "b's segments win");

  h.deliver('a', 200, JSON.stringify({ segments: [{ startSec: 12, endSec: 74, kind: 'intro' }] }));
  h.clock.time = 150;
  h.control.update();
  assert.strictEqual(h.button.visible, true, 'a late response for a is ignored');
  assert.strictEqual(h.button.text, 'Skip credits in 5s', "a's segments did not replace b's");

  h.clock.time = 20;
  h.control.update();
  assert.strictEqual(h.button.visible, false, "a's segment never became active");
});

test('bad responses (skipcontrol.load.2, K6)', function() {
  var cases = [
    { name: 'a 404', status: 404, body: '' },
    { name: 'a 500', status: 500, body: '{"segments":[{"startSec":12,"endSec":74,"kind":"intro"}]}' },
    { name: 'an invalid JSON body', status: 200, body: 'not json' },
    { name: 'a body without segments', status: 200, body: '{"items":[{"startSec":12,"endSec":74,"kind":"intro"}]}' },
    { name: 'an empty body', status: 200, body: '' },
    { name: 'a null body', status: 200, body: 'null' },
    { name: 'a segments value that is not an array', status: 200, body: '{"segments":{"startSec":12,"endSec":74}}' }
  ];
  cases.forEach(function(entry) {
    var h = makeControl({});
    h.control.load('a');
    h.deliver('a', entry.status, entry.body);
    h.clock.time = 20;
    h.control.update();
    assert.strictEqual(h.button.visible, false, entry.name + ' leaves the button hidden');
    assert.deepStrictEqual(h.seeked, [], entry.name + ' never seeks');
    h.control.click();
    assert.deepStrictEqual(h.seeked, [], entry.name + ' leaves no active segment to click');
  });

  var errored = makeControl({});
  errored.control.load('a');
  var done = errored.pending[0].done;
  done(new Error('network down'), null);
  errored.clock.time = 20;
  errored.control.update();
  assert.strictEqual(errored.button.visible, false, 'an error leaves the button hidden');
  errored.control.click();
  assert.deepStrictEqual(errored.seeked, [], 'an error leaves no active segment');
});

test('wiring is one line each (skipcontrol.create.1, skipcontrol.load.1, skipcontrol.update.1)', function() {
  var index = fs.readFileSync(INDEX_JS, 'utf8');
  var html = fs.readFileSync(INDEX_HTML, 'utf8');
  var source = fs.readFileSync(SKIPPABLE_JS, 'utf8');

  var entryPoints = [];
  index.replace(/skipControl\.([A-Za-z]+)\(/g, function(_, name) {
    if (entryPoints.indexOf(name) < 0) entryPoints.push(name);
    return _;
  });
  assert.deepStrictEqual(
    entryPoints.slice().sort(),
    ['cancel', 'click', 'load', 'update'],
    'load, update, click and cancel are the only entry points the player calls'
  );
  assert.strictEqual(index.split('skipControl.load(id)').length - 1, 1, 'one load on item load');
  assert.strictEqual(index.split('skipControl.update()').length - 1, 3, 'update on loadedmetadata, timeupdate and seeked');
  assert.strictEqual(index.split('skipControl.click()').length - 1, 1, 'one click on the button');
  assert.strictEqual(index.split('skipControl.cancel()').length - 1, 1, 'one cancel on the watch button');

  assert.ok(
    listenerBody(index, 'loadedmetadata').indexOf('skipControl.update();') >= 0,
    'update rides loadedmetadata'
  );
  assert.ok(
    listenerBody(index, 'timeupdate').indexOf('skipControl.update();') >= 0,
    'update rides timeupdate'
  );
  assert.strictEqual(
    index.indexOf('video.addEventListener("seeked", () => skipControl.update());') >= 0,
    true,
    'update rides seeked'
  );

  // The click path is the control's, not a second nudge or seek: the old
  // hardcoded intro skip is gone and no handler seeks the skip button itself.
  assert.strictEqual(index.indexOf('skipIntro'), -1, 'the old #skipIntro wiring is gone');
  assert.strictEqual(index.indexOf('SKIP_INTRO_SEC'), -1, 'the hardcoded 85 s nudge is gone');
  assert.strictEqual(index.indexOf('skipSegmentBtn.addEventListener("click", () => skipControl.click());') > 0, true,
    'the skip button click is the control click');
  assert.strictEqual(index.indexOf('skipSegmentCancelBtn.addEventListener("click", () => skipControl.cancel());') > 0, true,
    'the watch button click is the control cancel');
  var seekPaths = index.match(/seekTo\(/g) || [];
  assert.strictEqual(seekPaths.length > 0, true, 'the player still owns seekTo');
  assert.strictEqual(/skipSegment[^;]*seekTo\(/.test(index), false, 'no second seek path for the skip button');

  // index.html: the #skipSegment button replaces #skipIntro and loads skippable.js.
  assert.strictEqual(/id="skipIntro"/.test(html), false, '#skipIntro is gone');
  assert.strictEqual(/id="skipSegment"/.test(html), true, '#skipSegment is the button');
  assert.strictEqual(/id="skipSegmentLabel"/.test(html), true, '#skipSegment carries a label span');
  assert.strictEqual(/id="skipSegmentCancel"/.test(html), true, '#skipSegmentCancel is the watch button');
  assert.strictEqual(/id="skipSegmentCancelLabel"/.test(html), true, '#skipSegmentCancel carries a label span');
  assert.strictEqual(/<script src="skippable.js" defer><\/script>/.test(html), true, 'skippable.js is loaded');
  assert.strictEqual(/id="skipSegment"[^>]*style="display: none"/.test(html), true, 'the button starts hidden');
  assert.strictEqual(/id="skipSegmentCancel"[^>]*style="display: none"/.test(html), true, 'the watch button starts hidden');
  assert.ok(html.indexOf('skippable.js') < html.indexOf('index.js'), 'skippable.js loads before index.js');

  // createSkipControl touches no window, document or player global: the whole
  // control runs in a context that has none of them.
  var bare = {};
  vm.createContext(bare);
  vm.runInContext(source, bare);
  assert.strictEqual(typeof bare.createSkipControl, 'function', 'skippable.js defines createSkipControl');
  var button = makeButton();
  var cancelButton = makeCancelButton();
  var seeks = [];
  var time = 20;
  var control = bare.createSkipControl({
    button: button,
    cancelButton: cancelButton,
    currentTime: function() { return time; },
    fetchSegments: function(itemId, done) {
      done(null, { segments: [{ startSec: 12, endSec: 74, kind: 'recap' }] });
    },
    seekTo: function(sec) { seeks.push(sec); }
  });
  control.load('a');
  control.update();
  assert.strictEqual(button.visible, true, 'the control drives its deps with no globals');
  assert.strictEqual(button.text, 'Skip recap in 5s');
  assert.strictEqual(cancelButton.visible, true, 'the watch button appears with no globals');
  assert.strictEqual(cancelButton.text, 'Watch recap');
  control.click();
  assert.deepStrictEqual(seeks, [74]);
  assert.strictEqual(typeof bare.window, 'undefined', 'no window was created');
  assert.strictEqual(typeof bare.document, 'undefined', 'no document was created');
});

// listenerBody returns the body of the video listener `event` registers.
function listenerBody(src, event) {
  var at = src.indexOf('video.addEventListener("' + event + '", () => {');
  assert.ok(at >= 0, 'the player listens for ' + event);
  var end = src.indexOf('\n  });', at);
  assert.ok(end > at, event + ' listener is a block body');
  return src.slice(at, end);
}

passed.forEach(function(name) {
  console.log('ok - ' + name);
});
console.log('skippable.test.js: ' + passed.length + '/' + passed.length + ' tests passed');