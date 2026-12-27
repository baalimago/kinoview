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

// SKIPPABLE_WATCH_LABELS maps the closed set of skippable kinds to the label
// of the button that cancels the auto-skip countdown; any other kind falls
// back to "Watch".
var SKIPPABLE_WATCH_LABELS = {
  recap: 'Watch recap',
  intro: 'Watch intro',
  credits: 'Watch credits',
  preview: 'Watch preview',
  bumper: 'Watch bumper',
};

// SKIPPABLE_AUTO_SKIP_SEC is the media-time countdown before an active
// segment skips itself; the viewer can cancel it with the watch button.
var SKIPPABLE_AUTO_SKIP_SEC = 5;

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

// skippableWatchLabel returns the cancel button label of a kind.
function skippableWatchLabel(kind) {
  if (typeof kind === 'string' && Object.prototype.hasOwnProperty.call(SKIPPABLE_WATCH_LABELS, kind)) {
    return SKIPPABLE_WATCH_LABELS[kind];
  }
  return 'Watch';
}

// skippableCountdownLabel returns the skip button label with seconds left.
function skippableCountdownLabel(kind, secondsLeft) {
  return skippableLabel(kind) + ' in ' + secondsLeft + 's';
}

// createSkipControl builds the player's skip control over the player's own
// pieces, so the whole of it runs headless.
function createSkipControl(deps) {
  var segments = [];
  var active = null;
  var loadedId = null;
  var handled = [];
  var enteredAt = null;
  var lastTime = null;

  function apply(json) {
    if (!json || !Array.isArray(json.segments)) {
      segments = [];
      return;
    }
    segments = json.segments;
  }

  function setCancelVisible(visible) {
    if (deps.cancelButton) deps.cancelButton.setVisible(visible);
  }

  function resetCountdown(now) {
    enteredAt = now;
    lastTime = now;
  }

  function load(itemId) {
    loadedId = itemId;
    segments = [];
    active = null;
    handled = [];
    enteredAt = null;
    lastTime = null;
    deps.button.setVisible(false);
    setCancelVisible(false);
    deps.fetchSegments(itemId, function(err, json) {
      if (loadedId !== itemId) return;
      if (err) {
        segments = [];
        return;
      }
      apply(json);
    });
  }

  function isHandled(segment) {
    return handled.indexOf(segment) >= 0;
  }

  function handle(segment) {
    if (!isHandled(segment)) handled.push(segment);
    deps.button.setText(skippableLabel(segment.kind));
    deps.button.setVisible(true);
    setCancelVisible(false);
  }

  function update() {
    var now = deps.currentTime();
    var segment = findSkippable(segments, now);
    if (!segment) {
      active = null;
      enteredAt = null;
      lastTime = null;
      deps.button.setVisible(false);
      setCancelVisible(false);
      return;
    }
    if (segment !== active) {
      active = segment;
      resetCountdown(now);
    } else if (typeof lastTime === 'number' && now < lastTime) {
      resetCountdown(now);
    } else {
      lastTime = now;
    }
    if (isHandled(segment)) {
      handle(segment);
      return;
    }
    var elapsed = now - enteredAt;
    if (elapsed >= SKIPPABLE_AUTO_SKIP_SEC) {
      handle(segment);
      deps.seekTo(segment.endSec);
      return;
    }
    var secondsLeft = Math.ceil(SKIPPABLE_AUTO_SKIP_SEC - elapsed);
    deps.button.setText(skippableCountdownLabel(segment.kind, secondsLeft));
    deps.button.setVisible(true);
    setCancelVisible(true);
    if (deps.cancelButton) deps.cancelButton.setText(skippableWatchLabel(segment.kind));
  }

  function click() {
    if (!active) return;
    handle(active);
    deps.seekTo(active.endSec);
  }

  function cancel() {
    if (!active || isHandled(active)) return;
    handle(active);
  }

  return { load: load, update: update, click: click, cancel: cancel };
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
    skippableWatchLabel: skippableWatchLabel,
    skippableCountdownLabel: skippableCountdownLabel,
    createSkipControl: createSkipControl,
  };
}