# Skippable audio scan MVP (rpie, Stargate SG-1 S10)

## Result

A throwaway Go prototype (0.5 s window, 0.25 s hop, 16 log bands 40–4000 Hz,
unit vectors, 16-bit sign keys, one-bit probe near zero, max 16 occurrences per
key, cosine ≥ 0.90 over ≥3 s runs, ±1 frame shift) found the S10 intro on four
episodes from the first 300 s of each file:

| Episode | Intro interval (s) | Mean cosine |
| --- | --- | --- |
| S10E01 | 198.00–256.75 | 0.992 |
| S10E02 | 110.75–170.75 | 0.989 |
| S10E03 | 154.75–214.75 | 0.989 |
| S10E04 | 218.50–278.50 | 0.992 |

Support = 4, cluster mean cosine 0.990. A 230 s frame from S10E01 shows the
Stargate SG-1 title card. Intro starts differ by up to 108 s between episodes,
so offsets must be found per pair.

A short 3.75 s repeat also appeared (S10E01 187.75–191.50, S10E03
137.00–140.75, cosine 0.933, support 2). Support ≥2 alone can surface short
shared sounds; the skipper must adjudicate, or the minimum duration can rise.

## Cost on rpie (armv7, 4 cores, nice 19)

| Work | Time |
| --- | --- |
| ffmpeg extract 300 s audio (8 kHz mono s16le) | 6.6–9.7 s |
| ffmpeg extract full 43.6 min episode | 47.9 s wall / 44.4 s user |
| prototype fingerprint + scan, 4 × 300 s | 1.95 s wall / 1.84 s user |
| prototype fingerprint only, 4 × 300 s | 2.04 s wall |

The audio decode dominates, not the fingerprint or scan. One full episode is
about 48 s on one core; a 20-episode season is about 16 min of one-core work,
which is acceptable as a one-off background pass at `nice -n 19`.

## Follow-up

After the first matching intro, store its 60 s band-vector template and match
new episodes directly against that template. This removes the pairwise vote
for known repeats, but the initial scan still needs full-audio extraction.