# Bitmap (PGS) subtitle cues as images

## Why not text

`ffmpeg -map 0:s:0 -c:s webvtt out.vtt` on a `hdmv_pgs_subtitle` stream exits with
"Subtitle encoding currently only possible from text to text or bitmap to bitmap".
ffmpeg has the decoder (`pgssub`) and a compositor (`overlay`), but no bitmap to
text encoder: that is OCR, and it is not in ffmpeg. No OCR engine is installed on
the server and none may be added, so a bitmap stream cannot become a `.vtt`.

## What the player does instead

`StreamManager` lists bitmap streams with `bitmap: true`. Selecting one fetches a
cue sheet (`GET /gallery/streams/{vid}/cues/{idx}`) and the frontend paints the
matching PNG on `#cueCanvas` over the video, scaled to the video's content box.
Toggle is instant; fidelity is exact; nothing new is needed at play time.

## ffmpeg dead ends, measured on a real 43 min 1080p PGS track

| Approach | Result |
| --- | --- |
| `-c:s webvtt` | encoder refuses bitmap to text |
| per-cue `ffmpeg -ss <start> -f sup -i x.sup ... -frames:v 1` | fully transparent PNG: a seek skips the palette and object segments the decoder needs |
| one pass with `[0:s][1:v]overlay` | writes a picture, but ~2 output frames per composition and the content lags one event (frames 1,4 empty, 2,3 carry cue 1), so index to timestamp mapping is fragile; 74 s per episode |

## What shipped

`internal/media/stream/pgssub.go` parses the `.sup` container in Go: `PG` magic,
90 kHz PTS, segment type and length, PCS 0x16, PDS 0x14, ODS 0x15 (fragments
reassembled), END 0x80, RLE object decode, YCrCbA to RGBA composition.
`cues.go` turns compositions into intervals, encodes a PNG per cue and caches
`cues.json` (version 2) plus the images under `<configDir>/subtitles/<id>_<idx>_cues/`.
ffmpeg is used only to extract the `.sup` out of the container.

Proof: `internal/media/stream/testdata/slice.sup` (12 s of the real track, 174880
bytes) yields 13 compositions, 7 of them visible; opaque-pixel counts and bounding
boxes match ffmpeg's own overlay render exactly.

## Cost

668 cues for a 43 min episode, about 26 s and 8 MB on an x86 host, cached after the
first request. Cropping each PNG to the cue bounding box and drawing it at an
offset would cut both by roughly an order of magnitude, and a concierge tick could
warm the cache before anyone presses play.

## Validation

Browser check: `?play=<id>`, Subtitles -> `eng`, play, screenshot at 2.8 s shows
the cue "All we have to do is hold out until the Daedalus gets here." in the
Blu-ray italic face, positioned exactly as the source.