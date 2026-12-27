'use strict';

// Plain script, no framework: the skippable segment lookup and the player's
// skip control, kept free of window, document and player globals so the whole
// control runs headless in Node and in the browser.

// SKIPPABLE_LABELS maps the closed set of skippable kinds to their button
// label; any other kind, including a missing one, falls back to "Skip".
var SKIPPABLE_LABELS = {
  recap: 'Skip recap',
  intro: 'Skip intro',
  credits: 'Skip credits',
  preview: 'Skip preview',
  bumper: 'Skip bumper',
};

// findSkippable returns the segment whose half-open interval contains time.
// A segment matches when startSec <= time < endSec, so a time at a segment's
// end belongs to the next segment or to none; no match returns null.
function findSkippable(segments, time) {
  if (!Array.isArray(segments)) return null;
  if (typeof time !== 'number' || !isFinite(time) || time < 0) return null;
  for (var i = 0; i < segments.length; i++) {
    var segment = segments[i];
    if (!segment || typeof segment !== 'object') continue;
    var start = segment.startSec;
    var end = segment.endSec;
    if (typeof start !== 'number' || typeof end !== 'number') continue;
    if (!isFinite(start) || !isFinite(end)) continue;
    if (time >= start && time < end) return segment;
  }
  return null;
}

// skippableLabel returns the button label of a kind.
function skippableLabel(kind) {
  if (typeof kind === 'string' && Object.prototype.hasOwnProperty.call(SKIPPABLE_LABELS, kind)) {
    return SKIPPABLE_LABELS[kind];
  }
  return 'Skip';
}

// createSkipControl builds the player's skip control over the player's own
// pieces, so the whole of it runs headless.
function createSkipControl(deps) {
  var segments = [];
  var active = null;
  var loadedId = null;

  function apply(json) {
    if (!json || !Array.isArray(json.segments)) {
      segments = [];
      return;
    }
    segments = json.segments;
  }

  function load(itemId) {
    loadedId = itemId;
    segments = [];
    active = null;
    deps.button.setVisible(false);
    deps.fetchSegments(itemId, function(err, json) {
      if (loadedId !== itemId) return;
      if (err) {
        segments = [];
        return;
      }
      apply(json);
    });
  }

  function update() {
    var segment = findSkippable(segments, deps.currentTime());
    if (!segment) {
      active = null;
      deps.button.setVisible(false);
      return;
    }
    active = segment;
    deps.button.setText(skippableLabel(segment.kind));
    deps.button.setVisible(true);
  }

  function click() {
    if (!active) return;
    deps.seekTo(active.endSec);
  }

  return { load: load, update: update, click: click };
}

if (typeof window !== 'undefined') {
  window.findSkippable = findSkippable;
  window.skippableLabel = skippableLabel;
  window.createSkipControl = createSkipControl;
}
if (typeof module !== 'undefined' && module.exports) {
  module.exports = {
    findSkippable: findSkippable,
    skippableLabel: skippableLabel,
    createSkipControl: createSkipControl,
  };
}