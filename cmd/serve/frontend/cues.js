'use strict';

// findSubtitleCue returns the cue whose half-open interval contains time.
// Keeping lookup independent of the DOM makes boundary behavior testable.
function findSubtitleCue(cues, time) {
  var low = 0;
  var high = Array.isArray(cues) ? cues.length - 1 : -1;
  while (low <= high) {
    var middle = Math.floor((low + high) / 2);
    var cue = cues[middle];
    if (time < cue.start) {
      high = middle - 1;
    } else if (time >= cue.end) {
      low = middle + 1;
    } else {
      return cue;
    }
  }
  return null;
}

if (typeof window !== 'undefined') window.findSubtitleCue = findSubtitleCue;
if (typeof module !== 'undefined' && module.exports) module.exports = findSubtitleCue;