// Plain-Node proof for the DOM-independent bitmap subtitle interval lookup:
//
//   node cmd/serve/frontend_test/cues.test.js

'use strict';

var assert = require('assert');
var findSubtitleCue = require('../frontend/cues.js');

var cues = [
  { start: 1, end: 2.5, image: '0001.png' },
  { start: 2.5, end: 4, image: '0002.png' }
];

assert.strictEqual(findSubtitleCue(cues, 0.999), null, 'time before the first cue is empty');
assert.strictEqual(findSubtitleCue(cues, 1), cues[0], 'start is inclusive');
assert.strictEqual(findSubtitleCue(cues, 2.499), cues[0], 'time inside a cue matches');
assert.strictEqual(findSubtitleCue(cues, 2.5), cues[1], 'adjacent boundary selects the next cue');
assert.strictEqual(findSubtitleCue(cues, 4), null, 'end is exclusive');
assert.strictEqual(findSubtitleCue([], 1), null, 'an empty cue list is safe');

console.log('cues.test.js: all assertions passed');