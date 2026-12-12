// ── The Troupe Engine ────────────────────────────────────────────────────
//
// The fixed, human-owned interpreter of the frozen grammar (see
// internal/agents/troupe/STAGE.md). It consumes the Phase 1 resolved-play
// format — { "play": …, "assets": { models, voices, sounds, clips, gags } } —
// and renders it into a stage element (#troupe) as a 2D skeletal keyframe
// animation built from CSS divs: no canvas, no WebGL, no framework.
//
// ES5 on purpose (var/function, no arrow fns, no template literals): the
// baseline target is webOS TV 4.x, i.e. Chromium 53. Same reason the engine
// animates only transform/opacity and writes -webkit- prefixed transforms.
//
// Determinism: every scatter/recurse carries a seed (or inherits the play
// seed); all randomness — placement jitter, audio parameter picks — flows
// from seeded PRNGs, so a resolved play reproduces identically across runs.
//
// Frames: the model frame is CSS-natural (+Y down, clockwise-positive
// rotation). A bone is a joint plus a segment along +Y; a bone's children
// mount at the parent's far end plus their own (x, y) offset, so a bone with
// x:0,y:0 sits exactly at the parent's end. The stage frame is also
// CSS-natural: an instance's x/y are fractions of the stage width/height
// measured from the top-left corner; one model unit is stageH/10 px.
;(function(global) {
  'use strict';

  var DEG = Math.PI / 180;
  var PI2 = Math.PI * 2;

  function clamp(v, lo, hi) { return v < lo ? lo : (v > hi ? hi : v); }
  function lerp(a, b, f) { return a + (b - a) * f; }

  // The shared easing enum (grammar: keyframes and tweens).
  function ease(e, t) {
    if (e === 'ease-in') return t * t;
    if (e === 'ease-out') return t * (2 - t);
    if (e === 'ease-in-out') return t < 0.5 ? 2 * t * t : -1 + (4 - 2 * t) * t;
    return t; // linear
  }

  // Direction angle of a vector, measured from +Y clockwise (CSS-natural).
  function angleOf(dx, dy) { return Math.atan2(-dx, dy) / DEG; }
  // Rotate a point by deg using the CSS rotation matrix (+Y down).
  function rotX(x, y, deg) { var r = deg * DEG, c = Math.cos(r), s = Math.sin(r); return x * c - y * s; }
  function rotY(x, y, deg) { var r = deg * DEG, c = Math.cos(r), s = Math.sin(r); return x * s + y * c; }

  // ── Seeded PRNG ─────────────────────────────────────────────────────────
  // mulberry32. Every random draw in the engine flows from one of these.
  function makeRng(seed) {
    var a = seed >>> 0;
    return function() {
      a = (a + 0x6D2B79F5) >>> 0;
      var t = a;
      t = Math.imul(t ^ (t >>> 15), t | 1);
      t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }

  // Per-instance seed derivation: (parent seed, instance index) — N instances
  // are N unique but reproducible, never N clones.
  function childSeed(parentSeed, index) {
    var x = (parentSeed + Math.imul(index + 1, 0x9E3779B9)) >>> 0;
    x = Math.imul(x ^ (x >>> 16), 0x85EBCA6B) >>> 0;
    x = Math.imul(x ^ (x >>> 13), 0xC2B2AE35) >>> 0;
    return (x ^ (x >>> 16)) >>> 0;
  }

  function rRange(pair, rng) { return pair[0] + (pair[1] - pair[0]) * rng(); }

  // ── Paint ──────────────────────────────────────────────────────────────
  // A stop is #rrggbb plus an optional opacity; CSS needs rgba() for alpha.
  function stopColor(stop) {
    var hex = stop.color || '#888888';
    var a = (stop.opacity === undefined || stop.opacity === null) ? 1 : stop.opacity;
    if (a >= 1) return hex;
    var r = parseInt(hex.substr(1, 2), 16);
    var g = parseInt(hex.substr(3, 2), 16);
    var b = parseInt(hex.substr(5, 2), 16);
    return 'rgba(' + r + ',' + g + ',' + b + ',' + a + ')';
  }

  // A gradient in the shape's own box. Linear angles follow CSS: 0deg points
  // up and the angle runs clockwise. Radial radii are fractions of the box,
  // so one fill reads the same on a rect and on its clip path.
  function fillCss(fill) {
    var stops = [];
    var list = fill.stops || [];
    for (var i = 0; i < list.length; i++) {
      stops.push(stopColor(list[i]) + ' ' + (list[i].at * 100) + '%');
    }
    if (fill.type === 'radial') {
      var at = fill.at || [0.5, 0.5];
      var r = (fill.r === undefined ? 0.5 : fill.r) * 100;
      return 'radial-gradient(ellipse ' + r + '% ' + r + '% at ' +
        (at[0] * 100) + '% ' + (at[1] * 100) + '%, ' + stops.join(', ') + ')';
    }
    return 'linear-gradient(' + (fill.angle || 0) + 'deg, ' + stops.join(', ') + ')';
  }

  // ── Depth ──────────────────────────────────────────────────────────────
  // A ground plane is the pinhole projection of a flat floor: a ground point
  // at distance z lands y - horizon = f·h/z on screen and covers 1/z of it,
  // so scale = scale_at·(y - horizon)/(at - horizon). The stage declares the
  // three numbers; the playwright authors only y.
  function groundScale(ground, y) {
    var span = ground.at - ground.horizon;
    if (!(span > 0)) return 0;
    var s = ground.scale * (y - ground.horizon) / span;
    return s > 0 ? s : 0;
  }

  // ── Solids: one camera, one light, painter's order ─────────────────────
  // The ground is a full pinhole camera once it states how far the `at` line
  // lies. With z in camera heights, the focal length is f = span·z, one model
  // unit covers k = 0.1·scale/span camera heights, and an instance standing at
  // y has depth ζ = f/(y − horizon). A model point (x, y, z) — +x right, +y
  // down, +z away — then lands at
  //   x' = 0.5 + f·(X + k·x) / (aspect·(ζ + k·z))
  //   y' = horizon + f·(1 + k·y) / (ζ + k·z)
  // and the 2D rig is exactly the z = 0 slice of that map.
  function camera(ground) {
    var span = ground.at - ground.horizon;
    var z = ground.z > 0 ? ground.z : 1;
    return { horizon: ground.horizon, f: span * z, k: 0.1 * ground.scale / span };
  }

  // An instance's placement in camera heights: its depth and its lateral
  // offset. Null at or behind the horizon, where the projection has no depth.
  function instanceWorld(cam, aspect, x, y) {
    var dz = y - cam.horizon;
    if (!(dz > 0)) return null;
    var zeta = cam.f / dz;
    return { zeta: zeta, x: (x - 0.5) * aspect * zeta / cam.f };
  }

  // One model point as a stage fraction plus the depth the painter sorts by.
  // Null when the point is behind the camera: such a solid is skipped whole,
  // never torn across the near plane.
  function projectPoint(cam, world, aspect, p) {
    var zw = world.zeta + cam.k * p[2];
    if (!(zw > 0.05)) return null;
    return {
      x: 0.5 + cam.f * (world.x + cam.k * p[0]) / (aspect * zw),
      y: cam.horizon + cam.f * (1 + cam.k * p[1]) / zw,
      depth: zw
    };
  }

  // The camera's position in a model's own frame, in model units: the stage
  // camera sits one camera height above the floor and at z = 0.
  function cameraLocal(cam, world) {
    return { x: -world.x / cam.k, y: -1 / cam.k, z: -world.zeta / cam.k };
  }

  // Depth of field: the feet line the play names stays sharp, and a surface
  // blurs with its distance from that line's depth. The focus is a line, not a
  // point, so the whole floor plane at that line reads sharp.
  function focusDepth(cam, dof) {
    var span = dof.at - cam.horizon;
    return span > 0 ? cam.f / span : 0;
  }

  function dofBlur(focus, dof, depth) {
    if (!dof) return 0;
    var reach = dof.range * focus;
    if (!(reach > 0)) return 0;
    return dof.blur * clamp(Math.abs(depth - focus) / reach, 0, 1);
  }

  // A nearer surface takes a larger z-index. Every face and every instance is
  // placed on the one scale the stage budget defines, so the set and the actors
  // interleave by depth. An instance with no depth — one that floats above the
  // horizon — sits at the back, which is where a backdrop belongs.
  function depthLayer(budget, depth) {
    if (!(budget > 0) || !(depth > 0)) return 0;
    return Math.max(1, Math.round((budget - depth) * 1000) + 1);
  }

  // A face nearer than this is cut at the near plane rather than skipped: a
  // surface that passes the camera becomes a shorter polygon, never a hole.
  var NEAR = 0.5;

  // Sutherland–Hodgman against one half-space: keep the part of a polygon with
  // z at or beyond zmin.
  function clipNear(pts, zmin) {
    var i, inside = true;
    for (i = 0; i < pts.length && inside; i++) inside = pts[i][2] >= zmin;
    if (inside) return pts;
    var out = [];
    for (i = 0; i < pts.length; i++) {
      var a = pts[i], b = pts[(i + 1) % pts.length];
      var ain = a[2] >= zmin, bin = b[2] >= zmin;
      var t = ain === bin ? 0 : (zmin - a[2]) / (b[2] - a[2]);
      if (bin) {
        if (!ain) out.push([lerp(a[0], b[0], t), lerp(a[1], b[1], t), zmin]);
        out.push(b);
      } else if (ain) {
        out.push([lerp(a[0], b[0], t), lerp(a[1], b[1], t), zmin]);
      }
    }
    return out;
  }

  function unitVec(v) {
    var n = Math.sqrt(v[0] * v[0] + v[1] * v[1] + v[2] * v[2]) || 1;
    return { x: v[0] / n, y: v[1] / n, z: v[2] / n };
  }

  // A quad's normal: the sign is arbitrary and unused — a quad is two-sided
  // and lit on |n·l|.
  function quadNormal(pts) {
    var a = [pts[1][0] - pts[0][0], pts[1][1] - pts[0][1], pts[1][2] - pts[0][2]];
    var b = [pts[2][0] - pts[1][0], pts[2][1] - pts[1][1], pts[2][2] - pts[1][2]];
    return unitVec([a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]);
  }

  // The faces of one solid, in model space, each with its outward normal. A
  // box is its six faces; a prism its n sides plus two caps.
  function solidFaces(s) {
    var out = [];
    var i, j;
    if (s.type === 'quad') {
      var c = s.corners || [];
      if (c.length === 4) out.push({ pts: c, n: quadNormal(c), twoSided: true });
      return out;
    }
    if (s.type === 'box') {
      var at = s.at || [0, 0, 0];
      var sz = s.size || [1, 1, 1];
      var x0 = at[0], y0 = at[1], z0 = at[2];
      var x1 = x0 + sz[0], y1 = y0 + sz[1], z1 = z0 + sz[2];
      out.push({ pts: [[x0, y0, z0], [x0, y0, z1], [x0, y1, z1], [x0, y1, z0]], n: { x: -1, y: 0, z: 0 } });
      out.push({ pts: [[x1, y0, z0], [x1, y0, z1], [x1, y1, z1], [x1, y1, z0]], n: { x: 1, y: 0, z: 0 } });
      out.push({ pts: [[x0, y0, z0], [x1, y0, z0], [x1, y0, z1], [x0, y0, z1]], n: { x: 0, y: -1, z: 0 } });
      out.push({ pts: [[x0, y1, z0], [x1, y1, z0], [x1, y1, z1], [x0, y1, z1]], n: { x: 0, y: 1, z: 0 } });
      out.push({ pts: [[x0, y0, z0], [x1, y0, z0], [x1, y1, z0], [x0, y1, z0]], n: { x: 0, y: 0, z: -1 } });
      out.push({ pts: [[x0, y0, z1], [x1, y0, z1], [x1, y1, z1], [x0, y1, z1]], n: { x: 0, y: 0, z: 1 } });
      return out;
    }
    if (s.type === 'prism') {
      var sides = s.sides || 3;
      var r = s.r || 1, h = s.h || 1;
      var ax = s.at ? s.at[0] : 0, ay = s.at ? s.at[1] : 0, az = s.at ? s.at[2] : 0;
      var ring = [];
      for (i = 0; i < sides; i++) {
        var a = PI2 * i / sides;
        ring.push([ax + r * Math.cos(a), az + r * Math.sin(a)]);
      }
      for (j = 0; j < sides; j++) {
        var p0 = ring[j], p1 = ring[(j + 1) % sides];
        var am = PI2 * (j + 0.5) / sides;
        out.push({
          pts: [[p0[0], ay, p0[1]], [p1[0], ay, p1[1]], [p1[0], ay + h, p1[1]], [p0[0], ay + h, p0[1]]],
          n: { x: Math.cos(am), y: 0, z: Math.sin(am) }
        });
      }
      var top = [], bottom = [];
      for (i = 0; i < sides; i++) {
        top.push([ring[i][0], ay, ring[i][1]]);
        bottom.push([ring[i][0], ay + h, ring[i][1]]);
      }
      out.push({ pts: top, n: { x: 0, y: -1, z: 0 } });
      out.push({ pts: bottom, n: { x: 0, y: 1, z: 0 } });
      return out;
    }
    return out;
  }

  // The stage's one light as a unit vector pointing at it, in model space.
  function lightVector(light) {
    var az = (light.az || 0) * DEG, el = (light.el || 0) * DEG;
    return {
      x: Math.sin(az) * Math.cos(el),
      y: -Math.sin(el),
      z: Math.cos(az) * Math.cos(el),
      ambient: clamp(light.ambient || 0, 0, 1)
    };
  }

  function hexRgb(hex) {
    return {
      r: parseInt(hex.substr(1, 2), 16),
      g: parseInt(hex.substr(3, 2), 16),
      b: parseInt(hex.substr(5, 2), 16)
    };
  }

  function rgbHex(r, g, b) {
    var out = '#';
    var parts = [r, g, b];
    for (var i = 0; i < 3; i++) {
      var v = Math.round(clamp(parts[i], 0, 255));
      out += (v < 16 ? '0' : '') + v.toString(16);
    }
    return out;
  }

  function hexShade(hex, tone) {
    var c = hexRgb(hex);
    return rgbHex(c.r * tone, c.g * tone, c.b * tone);
  }

  function hexMix(a, b, t) {
    var ca = hexRgb(a), cb = hexRgb(b);
    return rgbHex(lerp(ca.r, cb.r, t), lerp(ca.g, cb.g, t), lerp(ca.b, cb.b, t));
  }

  // A face's paint: the albedo dimmed by the face's lambert term, then mixed
  // toward the haze. Both are build-time arithmetic — no per-frame filter —
  // so the webOS floor still holds. Stop opacity is carried through untouched.
  function shadeSolidPaint(color, fill, tone, haze, air) {
    function finish(hex) {
      var lit = hexShade(hex, tone);
      return haze > 0 ? hexMix(lit, air, haze) : lit;
    }
    if (!fill) return { color: finish(color || '#888888') };
    var stops = [];
    for (var i = 0; i < fill.stops.length; i++) {
      var s = fill.stops[i];
      stops.push({ at: s.at, color: finish(s.color), opacity: s.opacity });
    }
    return {
      fill: { type: fill.type, angle: fill.angle, at: fill.at, r: fill.r, stops: stops }
    };
  }

  // ── Tiny DOM helpers (transform/opacity only, per the webOS floor) ──────
  function setTransform(el, value) {
    el.style.webkitTransform = value;
    el.style.transform = value;
  }

  // Depth-of-field defocus. A filter is a paint cost, never an animation cost:
  // the set writes it once at build and an actor writes it only when its feet
  // line (and so its depth) moves.
  function setBlur(el, px) {
    var value = px < 0.05 ? '' : 'blur(' + px.toFixed(1) + 'px)';
    el.style.webkitFilter = value;
    el.style.filter = value;
  }

  // ── Parsing ─────────────────────────────────────────────────────────────
  // The resolved play's envelopes carry their kind-specific content under
  // `spec` as inline JSON (the Go side preserves it as json.RawMessage), so
  // `spec` arrives as an object; a string is tolerated defensively.
  function parseSpec(env) {
    var s = env.spec;
    return (typeof s === 'string') ? JSON.parse(s) : s;
  }

  function buildBones(spec) {
    var bones = {};
    var list = spec.bones || [];
    for (var i = 0; i < list.length; i++) {
      var b = list[i];
      var bone = {
        id: b.id,
        parent: b.parent || null,
        x: b.x || 0,
        y: b.y || 0,
        rot: b.rot || 0,
        scale: b.scale === undefined ? 1 : b.scale,
        len: b.length || 0,
        children: [],
        ch: null
      };
      bones[bone.id] = bone;
    }
    for (var id in bones) {
      if (bones.hasOwnProperty(id)) {
        var p = bones[id].parent;
        if (p && bones[p]) bones[p].children.push(id);
      }
    }
    return bones;
  }

  // FK: joint positions and world rotations of every bone, in the skeleton's
  // root frame, from the current channel values (ch). A child's joint is the
  // parent's far end plus the child's (x, y) offset, rotated by the parent.
  function computeFK(bones) {
    var out = {};
    function walk(id, pjx, pjy, prot, plen) {
      var b = bones[id];
      var jx = pjx + rotX(b.ch.x, plen + b.ch.y, prot);
      var jy = pjy + rotY(b.ch.x, plen + b.ch.y, prot);
      var wrot = prot + b.ch.rot;
      out[id] = { x: jx, y: jy, rot: wrot, len: b.len };
      for (var i = 0; i < b.children.length; i++) walk(b.children[i], jx, jy, wrot, b.len);
    }
    for (var id in bones) {
      if (bones.hasOwnProperty(id) && !bones[id].parent) walk(id, 0, 0, 0, 0);
    }
    return out;
  }

  // ── Closed-form IK (constraints, never iteration) ───────────────────────
  // reach: the effector's far end lands on the target. The chain is the
  // effector bone plus its parent; both are solved analytically. hint picks
  // the elbow side (front/left = one configuration, back/right = the other).
  function solveReach(bones, effectorId, target, hint) {
    var eff = bones[effectorId];
    if (!eff) return;
    var par = eff.parent ? bones[eff.parent] : null;
    var fk = computeFK(bones);
    var J = fk[effectorId];
    var dir = angleOf(target.x - J.x, target.y - J.y);
    if (!par) {
      // A single bone: point it at the target.
      eff.ch.rot += dir - fk[effectorId].rot;
      return;
    }
    var A = fk[par.id];
    var a = Math.sqrt(eff.x * eff.x + (par.len + eff.y) * (par.len + eff.y));
    var b = eff.len;
    var dx = target.x - A.x;
    var dy = target.y - A.y;
    var d = Math.sqrt(dx * dx + dy * dy);
    var phi = angleOf(dx, dy);
    var side = (hint === 'front' || hint === 'left') ? 1 : -1;
    var alpha, beta;
    if (d < 1e-6) {
      // Degenerate target at the shoulder: fold the arm back on itself.
      alpha = 0;
      beta = Math.acos(clamp((a * a + b * b) / (2 * a * b), -1, 1)) / DEG;
    } else {
      // Math.acos returns radians; phi is in degrees — convert so the sums
      // below stay in one unit.
      alpha = Math.acos(clamp((a * a + d * d - b * b) / (2 * a * d), -1, 1)) / DEG;
      beta = Math.acos(clamp((a * a + b * b - d * d) / (2 * a * b), -1, 1)) / DEG;
    }
    var thetaAB = phi + side * alpha;
    var thetaBC = thetaAB + 180 + side * beta; // all in degrees
    var angle0 = angleOf(eff.x, par.len + eff.y);
    var wrotPar = thetaAB - angle0;
    par.ch.rot = wrotPar - A.rot;
    eff.ch.rot = thetaBC - wrotPar;
  }

  // look: the chain's root faces the target — its +Y points at the coordinate.
  function solveLook(bones, chainId, target) {
    var chain = bones[chainId];
    if (!chain) return;
    var fk = computeFK(bones);
    var c = fk[chainId];
    chain.ch.rot += angleOf(target.x - c.x, target.y - c.y) - c.rot;
  }

  // plant: the bone's joint stays on the coordinate while the rest moves.
  // The parent's rotation is solved so the parent's far end plus the bone's
  // own offset lands exactly on the target; a root bone translates instead.
  function solvePlant(bones, boneId, at) {
    var b = bones[boneId];
    if (!b) return;
    var par = b.parent ? bones[b.parent] : null;
    if (!par) { b.ch.x = at.x; b.ch.y = at.y; return; }
    var fk = computeFK(bones);
    var PJ = fk[par.id];
    var dir = angleOf(at.x - PJ.x, at.y - PJ.y);
    var angle0 = angleOf(b.x, par.len + b.y);
    par.ch.rot = dir - angle0 - PJ.rot;
  }

  // track: the chain's root continuously faces the target bone's joint.
  function solveTrack(bones, chainId, targetBoneId) {
    var chain = bones[chainId];
    if (!chain) return;
    var fk = computeFK(bones);
    var t = fk[targetBoneId];
    var c = fk[chainId];
    if (!t) return;
    chain.ch.rot += angleOf(t.x - c.x, t.y - c.y) - c.rot;
  }

  // ── Keyframes + oscillation ─────────────────────────────────────────────
  function sampleKeys(keys, t, easing) {
    var first = keys[0];
    var last = keys[keys.length - 1];
    if (t <= first.t) return first.v;
    if (t >= last.t) return last.v;
    for (var i = 1; i < keys.length; i++) {
      if (t <= keys[i].t) {
        var k0 = keys[i - 1];
        var k1 = keys[i];
        var span = k1.t - k0.t;
        var f = span === 0 ? 1 : (t - k0.t) / span;
        return lerp(k0.v, k1.v, ease(easing, f));
      }
    }
    return last.v;
  }

  function oscValue(o, t) {
    return o.amp * Math.sin(PI2 * o.freq * (t / 1000) + (o.phase || 0) * DEG);
  }

  // ── The stage ───────────────────────────────────────────────────────────
  // One mount builds the whole play: instances, expansion, DOM, audio.
  // Returns a handle { step, duration, audio, destroy }.
  function mount(el, resolvedPlay, opts) {
    opts = opts || {};
    // One stage per element: a re-mount on the same element — the bootstrap
    // self-mount racing the fetch-driven mount in index.js, or a re-mount
    // after a new generation — destroys the previous stage (rAF loop
    // stopped, DOM removed) instead of stacking a second one; separate
    // elements keep concurrent stages.
    var prev = stageFor(el);
    if (prev) prev.handle.destroy();
    var W = (opts.size && opts.size.w) || el.clientWidth || 640;
    var H = (opts.size && opts.size.h) || el.clientHeight || 360;
    var u = opts.pxPerUnit || H / 10; // px per model unit
    var clock = opts.clock || (function() {
      return (global.performance && performance.now) ? performance.now() : +new Date();
    });
    var playEnv = resolvedPlay.play;
    var playSpec = parseSpec(playEnv);
    var assets = resolvedPlay.assets || {};
    var playSeed = (playSpec.seed === undefined || playSpec.seed === null) ? 0 : playSpec.seed;
    var ground = playSpec.ground || null;

    // Asset tables: id@version → parsed spec, per kind.
    var table = {
      models: {}, voices: {}, sounds: {}, clips: {}, gags: {}
    };
    var kinds = ['models', 'voices', 'sounds', 'clips', 'gags'];
    for (var ki = 0; ki < kinds.length; ki++) {
      var kind = kinds[ki];
      var src = assets[kind] || {};
      for (var key in src) {
        if (src.hasOwnProperty(key)) table[kind][key] = parseSpec(src[key]);
      }
    }

    // Audio. The lab passes its own context (created inside a user gesture);
    // headless tests pass a recording stub; otherwise fall back to the
    // browser's context and tolerate its absence silently.
    var audio = opts.audio;
    if (!audio) {
      try {
        var Ctor = global.AudioContext || global.webkitAudioContext;
        if (Ctor) audio = new Ctor();
      } catch (e) { audio = null; }
    }
    var rng = makeRng(playSeed); // play-level draws: audio picks

    // ── Selector resolution ────────────────────────────────────────────────
    // A selector is `model:<id>@<version>` or a `/`-joined path of
    // `id#*`/`id#<index>` instance segments; a plain final segment names a
    // bone inside the matched instances. Paths match the generated suffix of
    // a node's path (the play instance id is not part of selector space).
    // Returns an array of { node, boneId }.
    function isSelector(name) {
      return name.indexOf('model:') === 0 || name.indexOf('#') >= 0;
    }

    function matchesPath(path, segments) {
      // path: "playId/generated/..." — match the generated suffix exactly.
      var parts = path.split('/');
      var off = parts.length - segments.length;
      if (off < 1) return false; // the play instance id is never matched
      for (var i = 0; i < segments.length; i++) {
        var want = segments[i];
        var got = parts[off + i];
        var hash = want.indexOf('#');
        if (hash < 0) return false; // instance segments always carry #
        if (want.slice(0, hash) !== got.slice(0, got.indexOf('#'))) return false;
        var wantIdx = want.slice(hash + 1);
        var gotIdx = got.slice(got.indexOf('#') + 1);
        if (wantIdx !== '*' && wantIdx !== gotIdx) return false;
      }
      return true;
    }

    function collectNodes(node, out) {
      out.push(node);
      for (var i = 0; i < node.children.length; i++) collectNodes(node.children[i], out);
    }

    function resolveSelector(pi, sel) {
      var out = [];
      if (sel.indexOf('model:') === 0) {
        var ref = sel.slice(6);
        var nodes = [];
        collectNodes(pi.node, nodes);
        for (var i = 0; i < nodes.length; i++) {
          if (nodes[i].modelRef === ref) out.push({ node: nodes[i], boneId: nodes[i].rootBoneId });
        }
        return out;
      }
      var segments = sel.split('/');
      var last = segments[segments.length - 1];
      var isBone = last.indexOf('#') < 0;
      var instSegs = isBone ? segments.slice(0, -1) : segments;
      var all = [];
      collectNodes(pi.node, all);
      for (var j = 0; j < all.length; j++) {
        var node = all[j];
        if (!matchesPath(node.path, instSegs)) continue;
        if (isBone) {
          if (node.bones[last]) out.push({ node: node, boneId: last });
        } else {
          out.push({ node: node, boneId: node.rootBoneId });
        }
      }
      return out;
    }

    // Resolve a bone or slot target to a list of { node, boneId | slotId }.
    // Exact ids stay in the clip's instance; selectors walk the expansion.
    function resolveTarget(pi, boneName, slotName) {
      var out = [];
      if (slotName !== undefined) {
        if (pi.slots[slotName]) out.push({ node: pi.node, slotId: slotName });
        return out;
      }
      if (boneName === undefined) return out;
      if (isSelector(boneName)) return resolveSelector(pi, boneName);
      if (pi.bones[boneName]) out.push({ node: pi.node, boneId: boneName });
      return out;
    }

    function writeChannel(pi, target, channel, value) {
      var node = target.node;
      if (target.slotId !== undefined) {
        var slot = node.slots[target.slotId];
        if (slot) applyChannel(slot.ch, channel, value);
        return;
      }
      var bone = node.bones[target.boneId];
      if (bone) applyChannel(bone.ch, channel, value);
    }

    function applyChannel(ch, channel, value) {
      if (channel === 'x') ch.x = value;
      else if (channel === 'y') ch.y = value;
      else if (channel === 'rotation') ch.rot = value;
      else if (channel === 'scaleX') ch.scaleX = value;
      else if (channel === 'scaleY') ch.scaleY = value;
      else if (channel === 'opacity') ch.opacity = value;
    }

    // ── Audio: the formant synth (rehomed from the old intro.js VOICES) ───
    // A voice spec maps 1:1 to the synth; every random draw uses the play
    // PRNG so the schedule is reproducible.
    function speak(ctx, t0, voice) {
      var n = Math.round(rRange(voice.bursts, rng));
      var f0 = rRange(voice.f0, rng);
      var amp = rRange(voice.amp, rng);
      var end = t0;
      for (var i = 0; i < n; i++) {
        var d = rRange(voice.dur, rng);
        var bp = (voice.burstPitch && voice.burstPitch[i]) || (1 - i * 0.05);
        var f = f0 * bp;
        var a = amp * (i === 0 ? 1 : 0.82);
        end = renderVoice(ctx, end, d, f, a, voice);
        if (i < n - 1) end += rRange(voice.gap, rng);
      }
      return end;
    }

    function renderVoice(ctx, t0, dur, f0, amp, v) {
      var tEnd = t0 + dur;
      function pitchArc(param) {
        param.setValueAtTime(f0 * v.pitch[0], t0);
        param.linearRampToValueAtTime(f0 * v.pitch[1], t0 + dur * 0.16);
        param.exponentialRampToValueAtTime(Math.max(60, f0 * v.pitch[2]), tEnd);
      }
      var osc = ctx.createOscillator();
      osc.type = 'sawtooth';
      pitchArc(osc.frequency);

      var pure = ctx.createOscillator();
      pure.type = 'sine';
      pitchArc(pure.frequency);
      var pureGain = ctx.createGain();
      pureGain.gain.value = v.pure;

      var vib = ctx.createOscillator();
      vib.type = 'sine';
      vib.frequency.value = rRange(v.vib, rng);
      var vibGain = ctx.createGain();
      vibGain.gain.value = f0 * v.vib[2];
      vib.connect(vibGain);
      vibGain.connect(osc.frequency);
      vibGain.connect(pure.frequency);

      var formantSum = ctx.createGain();
      formantSum.gain.value = 1;
      pure.connect(pureGain);
      pureGain.connect(formantSum);

      for (var i = 0; i < v.tracks.length; i++) {
        var bp = ctx.createBiquadFilter();
        bp.type = 'bandpass';
        bp.Q.value = v.q[i];
        bp.frequency.setValueAtTime(v.tracks[i][0], t0);
        for (var k = 1; k < v.kf.length; k++) {
          bp.frequency.linearRampToValueAtTime(v.tracks[i][k], t0 + dur * v.kf[k]);
        }
        var g = ctx.createGain();
        g.gain.value = v.gains[i];
        osc.connect(bp);
        bp.connect(g);
        g.connect(formantSum);
      }

      var mouth = ctx.createBiquadFilter();
      mouth.type = 'lowpass';
      mouth.Q.value = 0.7;
      mouth.frequency.setValueAtTime(v.mouth[0], t0);
      mouth.frequency.exponentialRampToValueAtTime(v.mouth[1], t0 + dur * v.kf[1]);
      mouth.frequency.exponentialRampToValueAtTime(v.mouth[2], t0 + dur * v.kf[2]);
      mouth.frequency.exponentialRampToValueAtTime(v.mouth[3], tEnd);
      formantSum.connect(mouth);

      var env = ctx.createGain();
      env.gain.setValueAtTime(0.0001, t0);
      env.gain.linearRampToValueAtTime(amp * 0.22, t0 + dur * 0.10);
      env.gain.linearRampToValueAtTime(amp, t0 + dur * 0.24);
      env.gain.linearRampToValueAtTime(amp * v.decay, t0 + dur * 0.55);
      env.gain.linearRampToValueAtTime(amp * v.decay * 0.5, t0 + dur * 0.80);
      env.gain.exponentialRampToValueAtTime(0.0001, tEnd);
      mouth.connect(env);
      env.connect(ctx.destination);

      if (v.noise > 0) {
        var nLen = Math.ceil(ctx.sampleRate * (dur + 0.05));
        var nBuf = ctx.createBuffer(1, nLen, ctx.sampleRate);
        var nDat = nBuf.getChannelData(0);
        for (var ni = 0; ni < nLen; ni++) nDat[ni] = rng() * 2 - 1;
        var nSrc = ctx.createBufferSource();
        nSrc.buffer = nBuf;
        var nBp = ctx.createBiquadFilter();
        nBp.type = 'bandpass';
        nBp.Q.value = 1.5;
        nBp.frequency.setValueAtTime(v.mouth[0] * 1.6, t0);
        nBp.frequency.exponentialRampToValueAtTime(v.mouth[1] * 0.6, t0 + dur * v.kf[1]);
        nBp.frequency.exponentialRampToValueAtTime(v.mouth[3] * 1.2, tEnd);
        var nGain = ctx.createGain();
        nGain.gain.setValueAtTime(0, t0);
        nGain.gain.linearRampToValueAtTime(amp * v.noise, t0 + dur * v.kf[1]);
        nGain.gain.exponentialRampToValueAtTime(0.0001, tEnd);
        nSrc.connect(nBp);
        nBp.connect(nGain);
        nGain.connect(ctx.destination);
        nSrc.start(t0);
        nSrc.stop(tEnd + 0.05);
      }

      var tStop = tEnd + 0.05;
      osc.start(t0); osc.stop(tStop);
      pure.start(t0); pure.stop(tStop);
      vib.start(t0); vib.stop(tStop);
      return tStop;
    }

    // Environmental sound effects: the four closed synthesis types over Web
    // Audio. All parameter picks come from the play PRNG.
    function playSound(ctx, spec, t0) {
      var dur = rRange(spec.dur, rng);
      var amp = rRange(spec.amp, rng);
      var attack = (spec.env && spec.env.attack) || 0.01;
      var decay = (spec.env && spec.env.decay) || 0.25;
      var tEnd = t0 + dur + 0.05;
      function applyEnv(g) {
        g.gain.setValueAtTime(0.0001, t0);
        g.gain.linearRampToValueAtTime(amp, t0 + attack);
        g.gain.exponentialRampToValueAtTime(0.0001, t0 + attack + decay + dur * 0.5);
      }
      var type = spec.type || 'tone';
      if (type === 'noise') {
        var nLen = Math.ceil(ctx.sampleRate * (dur + 0.05));
        var nBuf = ctx.createBuffer(1, nLen, ctx.sampleRate);
        var nDat = nBuf.getChannelData(0);
        for (var ni = 0; ni < nLen; ni++) nDat[ni] = rng() * 2 - 1;
        var nSrc = ctx.createBufferSource();
        nSrc.buffer = nBuf;
        var bp = ctx.createBiquadFilter();
        bp.type = 'bandpass';
        bp.Q.value = 1.2;
        bp.frequency.setValueAtTime(spec.freq[0], t0);
        bp.frequency.linearRampToValueAtTime(spec.freq[1], t0 + dur);
        var ng = ctx.createGain();
        applyEnv(ng);
        nSrc.connect(bp);
        bp.connect(ng);
        ng.connect(ctx.destination);
        nSrc.start(t0);
        nSrc.stop(tEnd);
      } else if (type === 'tone') {
        var o = ctx.createOscillator();
        o.type = 'sine';
        o.frequency.value = rRange(spec.freq, rng);
        var g = ctx.createGain();
        applyEnv(g);
        o.connect(g);
        g.connect(ctx.destination);
        o.start(t0);
        o.stop(tEnd);
      } else if (type === 'sweep') {
        var sw = ctx.createOscillator();
        sw.type = 'sine';
        sw.frequency.setValueAtTime(spec.freq[0], t0);
        sw.frequency.linearRampToValueAtTime(spec.freq[1], t0 + dur);
        var sg = ctx.createGain();
        applyEnv(sg);
        sw.connect(sg);
        sg.connect(ctx.destination);
        sw.start(t0);
        sw.stop(tEnd);
      } else if (type === 'burst') {
        var b = ctx.createOscillator();
        b.type = 'sine';
        b.frequency.value = rRange(spec.freq, rng);
        var bg = ctx.createGain();
        bg.gain.setValueAtTime(0.0001, t0);
        bg.gain.linearRampToValueAtTime(amp, t0 + 0.005);
        bg.gain.exponentialRampToValueAtTime(0.0001, t0 + Math.min(dur, 0.12));
        b.connect(bg);
        bg.connect(ctx.destination);
        b.start(t0);
        b.stop(t0 + Math.min(dur, 0.12) + 0.05);
      }
    }

    function scheduleVoice(ctx, voiceSpec, atMs) {
      var nowMs = clock();
      var t0 = ctx.currentTime + Math.max(0, atMs - nowMs) / 1000;
      speak(ctx, t0, voiceSpec);
    }

    function scheduleSound(ctx, soundSpec, atMs) {
      var nowMs = clock();
      var t0 = ctx.currentTime + Math.max(0, atMs - nowMs) / 1000;
      playSound(ctx, soundSpec, t0);
    }

    // ── Node + instance construction ───────────────────────────────────────
    // A play instance's node record carries its own bones/slots plus the
    // expanded generated children. Generated nodes mount at a bone's far end
    // (attach/recurse) or at the model frame (scatter).
    function newSkeleton(pi, spec, path) {
      var node = { path: path, spec: spec, children: [] };
      var bones = buildBones(spec);
      var rootBoneId = null;
      for (var id in bones) {
        if (bones.hasOwnProperty(id) && !bones[id].parent) { rootBoneId = id; break; }
      }
      // Slots from the default skin: slot id → attachment id. Attachments are
      // drawn once per attachment; the skin picks which is visible.
      var skins = spec.skins || {};
      var def = skins['default'] || {};
      var slots = {};
      var attachments = spec.attachments || [];
      for (var i = 0; i < attachments.length; i++) {
        var att = attachments[i];
        var slotId = def[att.slot] === att.id ? att.slot : null;
        if (slotId !== null && !slots[slotId]) {
          slots[slotId] = { attachment: att, boneId: att.bone, ax: att.x || 0, ay: att.y || 0, arot: att.rot || 0, ch: null };
        }
      }
      node.bones = bones;
      node.rootBoneId = rootBoneId;
      node.slots = slots;
      node.boneEls = {};
      node.slotEls = {};
      return node;
    }

    function addNode(pi, parentNode, modelRef, path, seed) {
      var spec = table.models[modelRef];
      if (!spec) return null;
      var node = newSkeleton(pi, spec, path);
      node.modelRef = modelRef;
      node.mount = null; // set by the caller: { boneId, x, y, rot, scale }
      node.seed = seed;
      parentNode.children.push(node);
      return node;
    }

    // The deterministic expander. recurseDepth threads the L-system depth:
    // a recurse child re-expands the same model with depth-1, so recursion is
    // bounded by the authored depth, never by the call stack.
    function expandNode(pi, node, recurseDepth) {
      var spec = node.spec || pi.spec;
      var structure = spec.structure || [];
      for (var i = 0; i < structure.length; i++) {
        var v = structure[i];
        if (v.type === 'attach') {
          var child = addNode(pi, node, v.model, node.path + '/' + v.model.split('@')[0] + '#0', childSeed(node.seed, 0));
          if (child) {
            child.mount = { boneId: v.at, x: 0, y: 0, rot: v.rot || 0, scale: v.scale === undefined ? 1 : v.scale };
            expandNode(pi, child, undefined);
          }
        } else if (v.type === 'scatter') {
          expandScatter(pi, node, v);
        } else if (v.type === 'recurse') {
          var depth = recurseDepth === undefined ? v.depth : recurseDepth;
          expandRecurse(pi, node, v, depth);
        }
      }
    }

    function expandScatter(pi, node, v) {
      var count = v.count || 0;
      for (var i = 0; i < count; i++) {
        var seed = childSeed(v.seed === undefined ? node.seed : v.seed, i);
        var rngI = makeRng(seed);
        var pos = regionPoint(v.over, i, count, rngI, node);
        var js = v.jitter || {};
        var scale = 1 + (js.scale || 0) * (rngI() * 2 - 1);
        var rot = (js.rot || 0) * (rngI() * 2 - 1);
        var child = addNode(pi, node, v.model, node.path + '/' + v.model.split('@')[0] + '#' + i, seed);
        if (child) {
          child.mount = { boneId: null, x: pos.x, y: pos.y, rot: rot, scale: scale };
          expandNode(pi, child, undefined);
        }
      }
    }

    function expandRecurse(pi, node, v, depth) {
      if (depth < 0) return;
      var branch = v.branch || 0;
      var angle = v.angle || 0;
      var decay = v.decay === undefined ? 1 : v.decay;
      for (var i = 0; i < branch; i++) {
        var seed = childSeed(v.seed === undefined ? node.seed : v.seed, i);
        var rot = (i - (branch - 1) / 2) * angle;
        var childRef = depth <= 0 ? v.tip : v.model;
        var child = addNode(pi, node, childRef, node.path + '/' + childRef.split('@')[0] + '#' + i, seed);
        if (child) {
          child.mount = { boneId: v.at, x: 0, y: 0, rot: rot, scale: decay };
          expandNode(pi, child, depth - 1);
        }
      }
    }

    // Region placement: the closed `over` vocabulary for scatter. All draws
    // come from the per-instance PRNG, so placement is reproducible.
    // Rest FK: the bone tree's rest pose, before any animation channel is
    // applied. Used for `along` placement, which needs the containing model's
    // rest geometry at expansion time.
    function restFK(bones) {
      var out = {};
      function walk(id, pjx, pjy, prot, plen) {
        var b = bones[id];
        var jx = pjx + rotX(b.x, plen + b.y, prot);
        var jy = pjy + rotY(b.x, plen + b.y, prot);
        var wrot = prot + b.rot;
        out[id] = { x: jx, y: jy, rot: wrot, len: b.len };
        for (var i = 0; i < b.children.length; i++) walk(b.children[i], jx, jy, wrot, b.len);
      }
      for (var id in bones) {
        if (bones.hasOwnProperty(id) && !bones[id].parent) walk(id, 0, 0, 0, 0);
      }
      return out;
    }

    function regionPoint(region, i, count, rngI, node) {
      var t = count > 1 ? i / (count - 1) : 0;
      if (!region || region.type === 'band') {
        var w = (region && region.w) || 1;
        var h = (region && region.h) || 1;
        return { x: rngI() * w, y: rngI() * h };
      }
      if (region.type === 'disc') {
        var r = region.r || 1;
        var a = rngI() * PI2;
        var rad = r * Math.sqrt(rngI());
        return { x: Math.cos(a) * rad, y: Math.sin(a) * rad };
      }
      if (region.type === 'grid') {
        var cols = region.cols || 1;
        var cell = region.cell || 1;
        var cx = (i % cols) * cell + rngI() * cell;
        var cy = Math.floor(i / cols) * cell + rngI() * cell;
        return { x: cx, y: cy };
      }
      if (region.type === 'curve') {
        var pts = region.points || [];
        if (pts.length === 0) return { x: 0, y: 0 };
        var seg = Math.min(pts.length - 1, Math.floor(t * (pts.length - 1)));
        var f = t * (pts.length - 1) - seg;
        var p0 = pts[seg];
        var p1 = pts[Math.min(seg + 1, pts.length - 1)];
        return { x: lerp(p0[0], p1[0], f), y: lerp(p0[1], p1[1], f) };
      }
      if (region.type === 'along') {
        // Along the named bone of the containing model: joint → far end.
        var fk = restFK(node.bones);
        var bj = fk[region.bone];
        if (!bj) return { x: 0, y: 0 };
        return {
          x: bj.x + t * rotX(0, bj.len, bj.rot),
          y: bj.y + t * rotY(0, bj.len, bj.rot)
        };
      }
      return { x: 0, y: 0 };
    }

    // ── DOM construction ───────────────────────────────────────────────────
    function makeDiv() { return global.document.createElement('div'); }

    // One authority for a paint, shared by rig attachments and solid faces: a
    // gradient composites with the scene, so the background stays transparent;
    // an opaque fallback would flatten every stop's alpha.
    function applyPaint(el, color, fill) {
      if (fill) {
        el.style.background = 'transparent';
        el.style.backgroundImage = fillCss(fill);
      } else {
        el.style.background = color || '#888';
      }
    }

    function buildAttachmentEl(att, u) {
      var el = makeDiv();
      el.style.position = 'absolute';
      el.style.left = '0px';
      el.style.top = '0px';
      var sh = att.shape;
      applyPaint(el, sh.color, sh.fill);
      if (sh.type === 'ellipse') {
        el.style.width = (sh.w || 0) * u + 'px';
        el.style.height = (sh.h || 0) * u + 'px';
        el.style.borderRadius = '50%';
      } else if (sh.type === 'rect') {
        el.style.width = (sh.w || 0) * u + 'px';
        el.style.height = (sh.h || 0) * u + 'px';
        if (sh.radius) el.style.borderRadius = sh.radius * u + 'px';
      } else if (sh.type === 'path') {
        var pts = sh.points || [];
        var minX = 0, minY = 0, maxX = 0, maxY = 0;
        for (var i = 0; i < pts.length; i++) {
          minX = Math.min(minX, pts[i][0]); maxX = Math.max(maxX, pts[i][0]);
          minY = Math.min(minY, pts[i][1]); maxY = Math.max(maxY, pts[i][1]);
        }
        var pw = maxX - minX, ph = maxY - minY;
        el.style.width = (pw || 1) * u + 'px';
        el.style.height = (ph || 1) * u + 'px';
        var poly = [];
        for (var k = 0; k < pts.length; k++) {
          poly.push(((pts[k][0] - minX) / (pw || 1)) * 100 + '% ' + ((pts[k][1] - minY) / (ph || 1)) * 100 + '%');
        }
        el.style.clipPath = 'polygon(' + poly.join(',') + ')';
        el.style.webkitClipPath = 'polygon(' + poly.join(',') + ')';
      }
      return el;
    }

    // Build the bone/attachment divs of one skeleton into `container`, which
    // is either the instance div (play instance) or a node root div.
    function buildSkeletonDOM(pi, node, container) {
      var bones = node.bones;
      var boneEls = {};
      for (var id in bones) {
        if (!bones.hasOwnProperty(id)) continue;
        var el = makeDiv();
        el.style.position = 'absolute';
        el.style.left = '0px';
        el.style.top = '0px';
        el.setAttribute('data-path', node.path);
        el.setAttribute('data-bone', id);
        container.appendChild(el);
        boneEls[id] = el;
      }
      // Attach each bone div under its parent bone div (the rig is the DOM
      // nesting); root bone divs nest under the container.
      for (var bid in bones) {
        if (!bones.hasOwnProperty(bid)) continue;
        var b = bones[bid];
        if (b.parent && boneEls[b.parent]) boneEls[b.parent].appendChild(boneEls[bid]);
      }
      var slotEls = {};
      // The slot records (built by newSkeleton from the default skin) carry
      // their attachment; draw one div per slot.
      for (var sid in node.slots) {
        if (!node.slots.hasOwnProperty(sid)) continue;
        var slotRec = node.slots[sid];
        var att = slotRec.attachment;
        var ael = buildAttachmentEl(att, u);
        ael.style.position = 'absolute';
        ael.style.left = '0px';
        ael.style.top = '0px';
        ael.setAttribute('data-path', node.path);
        ael.setAttribute('data-slot', sid);
        var boneEl = boneEls[att.bone] || container;
        boneEl.appendChild(ael);
        if (!slotEls[sid]) slotEls[sid] = ael;
      }
      node.boneEls = boneEls;
      node.slotEls = slotEls;
      // Per-frame channels: bones start from rest; slots from the attachment.
      resetChannels(pi, node);
    }

    function resetChannels(pi, node) {
      var bones = node.bones;
      for (var id in bones) {
        if (!bones.hasOwnProperty(id)) continue;
        var b = bones[id];
        b.ch = { x: b.x, y: b.y, rot: b.rot, scaleX: b.scale, scaleY: b.scale, opacity: 1 };
      }
      for (var sid in node.slots) {
        if (!node.slots.hasOwnProperty(sid)) continue;
        var s = node.slots[sid];
        s.ch = { rot: s.arot, scaleX: 1, scaleY: 1, opacity: 1 };
      }
    }

    function applySkeletonDOM(pi, node) {
      var bones = node.bones;
      for (var id in bones) {
        if (!bones.hasOwnProperty(id)) continue;
        var b = bones[id];
        var el = node.boneEls[id];
        if (!el) continue;
        var py = b.parent ? (bones[b.parent].len + b.ch.y) : b.ch.y;
        setTransform(el, 'translate(' + b.ch.x * u + 'px,' + py * u + 'px) rotate(' + b.ch.rot + 'deg) scale(' + b.ch.scaleX + ',' + b.ch.scaleY + ')');
        if (b.ch.opacity !== 1) el.style.opacity = b.ch.opacity;
        else if (el.style.opacity !== undefined) el.style.opacity = '';
      }
      for (var sid in node.slots) {
        if (!node.slots.hasOwnProperty(sid)) continue;
        var s = node.slots[sid];
        var sel = node.slotEls[sid];
        if (!sel) continue;
        setTransform(sel, 'translate(' + s.ax * u + 'px,' + s.ay * u + 'px) rotate(' + s.ch.rot + 'deg) scale(' + s.ch.scaleX + ',' + s.ch.scaleY + ')');
        if (s.ch.opacity !== 1) sel.style.opacity = s.ch.opacity;
        else if (sel.style.opacity !== undefined) sel.style.opacity = '';
      }
    }

    // ── The play instance ──────────────────────────────────────────────────
    var instances = [];
    var instancesById = {};
    var seq = 0; // activation sequence: later-started clips win conflicts
    // The camera and the focus live for the whole play: the set is projected
    // once, the actors are re-focused on every pose.
    var stageCam = null;
    var stageDof = null;
    var stageFocus = 0;
    var stageDepth = 0;

    function buildInstance(pi) {
      var env = table.models[pi.model];
      var spec = env || {};
      pi.spec = spec;
      pi.node = newSkeleton(pi, spec, pi.id);
      pi.node.spec = spec;
      pi.node.modelRef = pi.model;
      pi.node.children = [];
      pi.node.seed = childSeed(playSeed, instances.length);
      pi.bones = pi.node.bones;
      pi.slots = pi.node.slots;
      pi.activeClips = [];
      pi.gag = null;
      pi.tween = null;
      pi.el = makeDiv();
      pi.el.style.position = 'absolute';
      pi.el.style.left = '0px';
      pi.el.style.top = '0px';
      pi.el.setAttribute('data-instance', pi.id);
      stageEl.appendChild(pi.el);
      buildSkeletonDOM(pi, pi.node, pi.el);
      // Generated children: expand the structure verbs, build their DOM.
      expandNode(pi, pi.node, undefined);
      buildNodeDOM(pi, pi.node);
      // Resolved voice/sound: instance override → model default.
      pi.voiceRef = pi.voice || (spec.voice ? spec.voice : null);
      pi.soundRef = pi.sound || (spec.sound ? spec.sound : null);
    }

    function buildNodeDOM(pi, node) {
      for (var i = 0; i < node.children.length; i++) {
        var child = node.children[i];
        var mount = child.mount;
        var cEl = makeDiv();
        cEl.style.position = 'absolute';
        cEl.style.left = '0px';
        cEl.style.top = '0px';
        cEl.setAttribute('data-path', child.path);
        // Scatter children sit in the model frame (the instance div);
        // attach/recurse children sit at the mount bone's far end.
        var parentEl;
        if (mount.boneId) {
          parentEl = node.boneEls[mount.boneId] || pi.el;
          var boneLen = node.bones[mount.boneId] ? node.bones[mount.boneId].len : 0;
          setTransform(cEl, 'translate(' + mount.x * u + 'px,' + (mount.y + boneLen) * u + 'px) rotate(' + mount.rot + 'deg) scale(' + mount.scale + ',' + mount.scale + ')');
        } else {
          parentEl = pi.el;
          setTransform(cEl, 'translate(' + mount.x * u + 'px,' + mount.y * u + 'px) rotate(' + mount.rot + 'deg) scale(' + mount.scale + ',' + mount.scale + ')');
        }
        parentEl.appendChild(cEl);
        child.el = cEl;
        buildSkeletonDOM(pi, child, cEl);
        buildNodeDOM(pi, child);
      }
    }

    // ── The 3D set ─────────────────────────────────────────────────────────
    // Solids are painted once, at build: the projection, the lighting and the
    // depth order are arithmetic on declared numbers, so a frame costs what the
    // 2D rig already costs. A solid is world-sized — the instance scale never
    // touches it — and it stays where its instance was authored, so it does not
    // follow a tween. Faces and instances share one depth budget, so a prop can
    // stand in front of an actor and an actor can stand behind one.
    function worldFace(face, cam, world, aspect, lens) {
      var light = lens.light, atmo = lens.atmo;
      // Cut at the near plane first, so a surface passing the camera becomes a
      // shorter polygon instead of a vanished one.
      var corners = clipNear(face.pts, (NEAR - world.zeta) / cam.k);
      if (corners.length < 3) return null;
      var pts = [];
      var depth = 0;
      var far = 0;
      var cx = 0, cy = 0, cz = 0;
      var i, p, proj;
      for (i = 0; i < corners.length; i++) {
        p = corners[i];
        proj = projectPoint(cam, world, aspect, p);
        if (!proj) return null;
        pts.push(proj);
        depth += proj.depth;
        if (proj.depth > far) far = proj.depth;
        cx += p[0]; cy += p[1]; cz += p[2];
      }
      var n = corners.length;
      depth /= n;
      // A closed solid culls the faces that point away from the camera; a
      // quad is two-sided and always drawn.
      var eye = cameraLocal(cam, world);
      var view = unitVec([eye.x - cx / n, eye.y - cy / n, eye.z - cz / n]);
      if (!face.twoSided && face.n.x * view.x + face.n.y * view.y + face.n.z * view.z <= 0) {
        return null;
      }
      var lambert = Math.abs(face.n.x * light.x + face.n.y * light.y + face.n.z * light.z);
      var tone = light.ambient + (1 - light.ambient) * clamp(lambert, 0, 1);
      var haze = atmo ? 1 - Math.exp(-atmo.density * depth) : 0;
      return {
        pts: pts,
        depth: depth,
        far: far,
        blur: dofBlur(lens.focus, lens.dof, depth),
        paint: shadeSolidPaint(face.color, face.fill, tone, haze, atmo ? atmo.color : '#000000')
      };
    }

    // One face as a div: the box of its projected corners, clipped to their
    // polygon, painted by the same gradient code the rig uses.
    function faceEl(f) {
      var minX = f.pts[0].x, maxX = minX, minY = f.pts[0].y, maxY = minY;
      var i, k;
      for (i = 1; i < f.pts.length; i++) {
        minX = Math.min(minX, f.pts[i].x); maxX = Math.max(maxX, f.pts[i].x);
        minY = Math.min(minY, f.pts[i].y); maxY = Math.max(maxY, f.pts[i].y);
      }
      var x0 = minX * W, y0 = minY * H;
      var w = (maxX - minX) * W, h = (maxY - minY) * H;
      var el = makeDiv();
      el.style.position = 'absolute';
      el.style.left = x0 + 'px';
      el.style.top = y0 + 'px';
      el.style.width = Math.max(w, 1) + 'px';
      el.style.height = Math.max(h, 1) + 'px';
      el.style.zIndex = String(depthLayer(stageDepth, f.far));
      var poly = [];
      for (k = 0; k < f.pts.length; k++) {
        poly.push(((f.pts[k].x * W - x0) / (w || 1)) * 100 + '% ' + ((f.pts[k].y * H - y0) / (h || 1)) * 100 + '%');
      }
      el.style.clipPath = 'polygon(' + poly.join(',') + ')';
      el.style.webkitClipPath = 'polygon(' + poly.join(',') + ')';
      if (f.blur > 0.05) setBlur(el, f.blur);
      applyPaint(el, f.paint.color, f.paint.fill);
      return el;
    }

    function buildWorld() {
      if (!ground) return;
      var cam = camera(ground);
      var aspect = W / H;
      stageCam = cam;
      stageDof = playSpec.depthOfField || null;
      if (stageDof) stageFocus = focusDepth(cam, stageDof);
      var lens = {
        light: lightVector(playSpec.light || { az: -35, el: 40, ambient: 0.35 }),
        atmo: playSpec.atmosphere || null,
        dof: stageDof,
        focus: stageFocus
      };
      var faces = [];
      for (var i = 0; i < instances.length; i++) {
        var pi = instances[i];
        var solids = (pi.spec && pi.spec.geometry) || [];
        if (!solids.length) continue;
        var world = instanceWorld(cam, aspect, pi.x, pi.y);
        if (!world) continue; // at or behind the horizon: nothing to project
        for (var s = 0; s < solids.length; s++) {
          var raw = solidFaces(solids[s]);
          for (var r = 0; r < raw.length; r++) {
            raw[r].color = solids[s].color;
            raw[r].fill = solids[s].fill;
            var built = worldFace(raw[r], cam, world, aspect, lens);
            if (built) faces.push(built);
          }
        }
      }
      // The depth budget: the farthest corner any surface or actor reaches. One
      // number for the whole stage, so faces and instances order against each
      // other instead of one layer winning by construction.
      for (var d = 0; d < faces.length; d++) {
        if (faces[d].far > stageDepth) stageDepth = faces[d].far;
      }
      for (var a = 0; a < instances.length; a++) {
        var place = instanceWorld(cam, aspect, instances[a].x, instances[a].y);
        instances[a].depth = place ? place.zeta : 0;
        if (instances[a].depth > stageDepth) stageDepth = instances[a].depth;
      }
      // Painter's order far to near. A face is sorted by its farthest corner:
      // a floor reaches to the horizon, so it must lie under the props that
      // stand on it however near their own average depth is.
      faces.sort(function(a, b) { return (b.far - a.far) || (b.depth - a.depth); });
      for (var f = 0; f < faces.length; f++) worldEl.appendChild(faceEl(faces[f]));
    }

    // ── Timeline sequencing ────────────────────────────────────────────────
    // Stable order: same-at entries run concurrently and apply in authored
    // order (later-authored wins on channel conflicts). The sort key carries
    // the authored index because old Blink's sort is not stable.
    var timeline = (playSpec.timeline || []).map(function(e, i) {
      return { at: e.at, idx: i, entry: e };
    }).sort(function(a, b) { return a.at - b.at || a.idx - b.idx; });
    var ptr = 0;
    var lastT = -1;

    function newClipPlay(spec, start, loop) {
      return { spec: spec, start: start, loop: !!loop, seq: seq++, firedEvents: {} };
    }

    function startGag(pi, gagSpec, now) {
      if (!gagSpec.clips.length) return;
      var clipSpec = table.clips[gagSpec.clips[0]];
      if (!clipSpec) return;
      pi.gag = {
        spec: gagSpec,
        clipIndex: 0,
        clipStart: now,
        clipPlay: newClipPlay(clipSpec, now, false)
      };
    }

    function evalGag(pi, now) {
      var g = pi.gag;
      if (!g) return;
      var clipSpec = table.clips[g.spec.clips[g.clipIndex]];
      while (clipSpec && now - g.clipStart >= clipSpec.duration) {
        var next = g.clipIndex + 1;
        if (next >= g.spec.clips.length) { pi.gag = null; return; }
        g.clipStart += clipSpec.duration;
        g.clipIndex = next;
        g.clipPlay = newClipPlay(table.clips[g.spec.clips[next]], g.clipStart, false);
        clipSpec = table.clips[g.spec.clips[next]];
      }
    }

    // The instance's pose at time t: the running tween evaluated there, or
    // the authored rest pose. A finished tween keeps its target — the pose
    // stays where the last tween left it.
    function poseAt(pi, t) {
      var x = pi.x || 0, y = pi.y || 0, rot = 0, scale = pi.scale || 1;
      var tw = pi.tween;
      if (tw) {
        var over = tw.spec.over || 1;
        var f = ease(tw.spec.easing || 'linear', clamp((t - tw.start) / over, 0, 1));
        var to = tw.to;
        if (to.x !== undefined) x = lerp(tw.from.x, to.x, f);
        if (to.y !== undefined) y = lerp(tw.from.y, to.y, f);
        if (to.rot !== undefined) rot = lerp(tw.from.rot, to.rot, f);
        if (to.scale !== undefined) scale = lerp(tw.from.scale, to.scale, f);
      }
      // The ground is the only authority for scale on a grounded stage: the
      // feet line is animated, so the scale is derived after the tween, on
      // every frame. (STAGE.md, "ground")
      if (pi.ground) scale = groundScale(pi.ground, y);
      return { x: x, y: y, rot: rot, scale: scale };
    }

    function startTween(pi, tweenSpec, now) {
      var to = tweenSpec.to || {};
      // A tween moves the root from its current pose at the moment it starts
      // (D-19: beside/off resolve at tween start).
      var from = poseAt(pi, now);
      var target = {};
      if (to.beside) {
        var other = instancesById[to.beside];
        var op = other ? poseAt(other, now) : from;
        var side = to.side || 'left';
        if (side === 'left') { target.x = op.x - 0.15; target.y = op.y; }
        else if (side === 'right') { target.x = op.x + 0.15; target.y = op.y; }
        else if (side === 'front') { target.x = op.x; target.y = op.y + 0.15; }
        else { target.x = op.x; target.y = op.y - 0.15; }
      } else if (to.off) {
        target.x = to.off === 'left' ? -0.5 : 1.5;
        target.y = from.y;
      } else {
        if (to.x !== undefined) target.x = to.x;
        if (to.y !== undefined) target.y = to.y;
        if (to.rot !== undefined) target.rot = to.rot;
        if (to.scale !== undefined) target.scale = to.scale;
      }
      pi.tween = { spec: tweenSpec, start: now, from: from, to: target };
    }

    function fireTimeline(now) {
      while (ptr < timeline.length && timeline[ptr].at <= now) {
        var e = timeline[ptr++].entry;
        var inst = instancesById[e.on];
        if (!inst) continue;
        // Entries start at their authored `at`, not at the first step that
        // happens to land later: a timeline is an absolute clock.
        if (e.clip && table.clips[e.clip]) {
          inst.activeClips.push(newClipPlay(table.clips[e.clip], e.at, table.clips[e.clip].loop));
        } else if (e.gag && table.gags[e.gag]) {
          startGag(inst, table.gags[e.gag], e.at);
        } else if (e.tween) {
          startTween(inst, e.tween, e.at);
        }
      }
    }

    // ── Per-frame evaluation ───────────────────────────────────────────────
    function evalClip(pi, clipPlay, now) {
      var spec = clipPlay.spec;
      var elapsed = now - clipPlay.start;
      var local = clipPlay.loop ? elapsed % spec.duration : Math.min(elapsed, spec.duration);
      var i, k, targets;
      var kfs = spec.keyframes || [];
      for (i = 0; i < kfs.length; i++) {
        var kf = kfs[i];
        targets = resolveTarget(pi, kf.bone, kf.slot);
        var v = sampleKeys(kf.keys, local, kf.easing);
        for (k = 0; k < targets.length; k++) writeChannel(pi, targets[k], kf.channel, v);
      }
      var oscs = spec.oscillations || [];
      for (i = 0; i < oscs.length; i++) {
        var os = oscs[i];
        targets = resolveTarget(pi, os.bone, undefined);
        var ov = oscValue(os, local);
        for (k = 0; k < targets.length; k++) writeChannel(pi, targets[k], os.channel, ov);
      }
      var cons = spec.constraints || [];
      for (i = 0; i < cons.length; i++) applyConstraint(pi, cons[i]);
      var evs = spec.events || [];
      for (i = 0; i < evs.length; i++) {
        if (clipPlay.firedEvents[i]) continue;
        var ev = evs[i];
        if (ev.at > local) continue;
        clipPlay.firedEvents[i] = true;
        if (!audio) continue;
        var atMs = clipPlay.start + ev.at;
        if (ev.voice && pi.voiceRef && table.voices[pi.voiceRef]) {
          scheduleVoice(audio, table.voices[pi.voiceRef], atMs);
        } else if (ev.sound && table.sounds[ev.sound]) {
          scheduleSound(audio, table.sounds[ev.sound], atMs);
        }
      }
    }

    function applyConstraint(pi, c) {
      // The resolved play preserves the authored constraint targets: reach/
      // look/plant carry a {x, y} coordinate, track carries a bone id string.
      if (c.type === 'reach') {
        var coord = c.target && typeof c.target === 'object' ? c.target : { x: 0, y: 0 };
        var effTargets = resolveTarget(pi, c.effector, undefined);
        for (var i = 0; i < effTargets.length; i++) {
          solveReach(effTargets[i].node.bones, effTargets[i].boneId, coord, c.hint || 'front');
        }
      } else if (c.type === 'look') {
        var lookCoord = c.target && typeof c.target === 'object' ? c.target : { x: 0, y: 0 };
        var lookTargets = resolveTarget(pi, c.chain, undefined);
        for (var j = 0; j < lookTargets.length; j++) {
          solveLook(lookTargets[j].node.bones, lookTargets[j].boneId, lookCoord);
        }
      } else if (c.type === 'plant') {
        var plantTargets = resolveTarget(pi, c.bone, undefined);
        for (var k = 0; k < plantTargets.length; k++) {
          solvePlant(plantTargets[k].node.bones, plantTargets[k].boneId, c.at || { x: 0, y: 0 });
        }
      } else if (c.type === 'track') {
        var trackTargets = resolveTarget(pi, c.chain, undefined);
        for (var m = 0; m < trackTargets.length; m++) {
          solveTrack(trackTargets[m].node.bones, trackTargets[m].boneId, c.target);
        }
      }
    }

    function resetAllChannels(pi, node) {
      resetChannels(pi, node);
      for (var i = 0; i < node.children.length; i++) resetAllChannels(pi, node.children[i]);
    }

    function evalInstance(pi, now) {
      // Every frame starts from the rest pose across the whole expansion —
      // generated nodes included — and the active clips re-apply (constraints
      // with += never compound across frames). The gag advances before the
      // clips evaluate, so the clip current at `now` is the one that runs.
      resetAllChannels(pi, pi.node);
      if (pi.gag) evalGag(pi, now);
      var all = pi.activeClips.slice();
      if (pi.gag) all.push(pi.gag.clipPlay);
      all.sort(function(a, b) { return a.seq - b.seq; });
      for (var i = 0; i < all.length; i++) evalClip(pi, all[i], now);
      // Drop finished non-loop clips (the gag's current clip is managed by evalGag).
      var keep = [];
      for (var j = 0; j < pi.activeClips.length; j++) {
        var cp = pi.activeClips[j];
        if (cp.loop || now - cp.start < cp.spec.duration) keep.push(cp);
      }
      pi.activeClips = keep;
      applyTween(pi, now);
      applySkeletonDOM(pi, pi.node);
      for (var n = 0; n < pi.node.children.length; n++) applyNodeDOM(pi, pi.node.children[n]);
    }

    function applyNodeDOM(pi, node) {
      applySkeletonDOM(pi, node);
      for (var i = 0; i < node.children.length; i++) applyNodeDOM(pi, node.children[i]);
    }

    function applyTween(pi, now) {
      var pose = poseAt(pi, now);
      setTransform(pi.el, 'translate(' + pose.x * W + 'px,' + pose.y * H + 'px) rotate(' + pose.rot + 'deg) scale(' + pose.scale + ',' + pose.scale + ')');
      focusInstance(pi, pose);
      layerInstance(pi, pose);
    }

    // An actor's depth is its feet line's depth, so a walk into the distance
    // defocuses it against a fixed focus line.
    function focusInstance(pi, pose) {
      if (!stageDof || !stageCam) return;
      var dz = pose.y - stageCam.horizon;
      if (!(dz > 0)) return;
      var blur = dofBlur(stageFocus, stageDof, stageCam.f / dz);
      if (Math.abs(blur - (pi.blur || 0)) < 0.2) return;
      pi.blur = blur;
      setBlur(pi.el, blur);
    }

    // An actor shares the set's depth order, so a walk behind a prop hides it.
    function layerInstance(pi, pose) {
      if (!stageDepth || !stageCam) return;
      var dz = pose.y - stageCam.horizon;
      var layer = dz > 0 ? depthLayer(stageDepth, stageCam.f / dz) : 0;
      if (layer === pi.layer) return;
      pi.layer = layer;
      pi.el.style.zIndex = String(layer);
    }

    function step(now) {
      if (now < lastT) now = lastT; // monotonic: backward scrubs need a remount
      lastT = now;
      fireTimeline(now);
      for (var i = 0; i < instances.length; i++) evalInstance(instances[i], now);
    }

    // ── Build ──────────────────────────────────────────────────────────────
    var stageEl = makeDiv();
    stageEl.setAttribute('data-stage', 'troupe');
    stageEl.style.position = 'absolute';
    stageEl.style.left = '0px';
    stageEl.style.top = '0px';
    stageEl.style.width = W + 'px';
    stageEl.style.height = H + 'px';
    el.appendChild(stageEl);

    // The set's own layer: solids are world geometry, already projected, so no
    // instance transform touches them. Depth, not this layer, orders them
    // against the actors.
    var worldEl = makeDiv();
    worldEl.setAttribute('data-world', 'troupe');
    worldEl.style.position = 'absolute';
    worldEl.style.left = '0px';
    worldEl.style.top = '0px';
    worldEl.style.width = W + 'px';
    worldEl.style.height = H + 'px';
    stageEl.appendChild(worldEl);

    var playInsts = playSpec.instances || [];
    for (var piIdx = 0; piIdx < playInsts.length; piIdx++) {
      var pi = playInsts[piIdx];
      var rec = {
        id: pi.id,
        model: pi.model,
        role: pi.role || 'actor',
        scale: pi.scale === undefined ? 1 : pi.scale,
        x: pi.x || 0,
        y: pi.y || 0,
        // An instance that states a scale is not standing on the floor: the
        // ground derives the scale only where the play left it out.
        ground: (ground && pi.scale === undefined) ? ground : null,
        voice: pi.voice || null,
        sound: pi.sound || null,
        activeClips: [],
        gag: null,
        tween: null,
        blur: 0,
        layer: null,
        spec: null,
        node: null,
        bones: null,
        slots: null,
        el: null,
        voiceRef: null,
        soundRef: null
      };
      instances.push(rec);
      instancesById[rec.id] = rec;
    }
    for (var bi = 0; bi < instances.length; bi++) buildInstance(instances[bi]);
    buildWorld();

    // Total duration estimate for the simulator: last timeline entry plus its
    // clip/gag/tween span (one loop cycle for looping clips).
    var duration = 0;
    for (var di = 0; di < timeline.length; di++) {
      var e = timeline[di].entry;
      var span = 0;
      if (e.clip && table.clips[e.clip]) span = table.clips[e.clip].duration;
      else if (e.gag && table.gags[e.gag]) {
        var gs = table.gags[e.gag];
        for (var gi = 0; gi < gs.clips.length; gi++) {
          if (table.clips[gs.clips[gi]]) span += table.clips[gs.clips[gi]].duration;
        }
      } else if (e.tween) span = e.tween.over;
      if (e.at + span > duration) duration = e.at + span;
    }

    // Self-driving loop (auto mode). The lab mounts with auto:false and calls
    // step() itself from its own clock. The engine plays the play ONCE: when
    // the timeline's total duration elapses the play holds its final frame,
    // the loop stops and opts.onEnd(duration) fires exactly once — index.js
    // shows the blocking feedback control there. A play with no timeline
    // entries (a static scene) ends on the first frame, never looping forever.
    var rafId = null;
    var playing = true;
    var ended = false;
    var startT = null;
    function elapsed() {
      return startT === null ? 0 : clock() - startT;
    }
    function finish() {
      if (ended) return;
      ended = true;
      playing = false;
      if (opts.onEnd) { try { opts.onEnd(duration); } catch (e) {} }
    }
    function loop() {
      if (!playing) return;
      var now = clock();
      if (startT === null) startT = now;
      var t = now - startT;
      if (duration > 0) {
        if (t >= duration) { step(duration); finish(); return; }
      } else {
        step(0);
        finish();
        return;
      }
      step(t);
      rafId = requestFrame(loop);
    }
    function requestFrame(fn) {
      if (global.requestAnimationFrame) return global.requestAnimationFrame(fn);
      return setTimeout(function() { fn(); }, 16);
    }
    if (opts.auto !== false) {
      if (global.document && global.document.hidden !== undefined) {
        // Pause when the tab is hidden — a TV is the primary use, but a
        // backgrounded tab should not keep burning a weak device.
        global.document.addEventListener('visibilitychange', function() {
          if (global.document.hidden) playing = false;
          else if (!playing && !ended) { playing = true; loop(); }
        }, false);
      }
      loop();
    }

    var handle = {
      step: step,
      duration: duration,
      // Current play position in ms, clamped to the play's duration; frozen
      // at duration once the play has ended. index.js reads it for the
      // dismissal note's atMs.
      time: function() {
        if (ended) return duration;
        var t = elapsed();
        if (t < 0) return 0;
        return duration > 0 && t > duration ? duration : t;
      },
      audio: audio,
      destroy: function() {
        if (rafId !== null) {
          if (global.cancelAnimationFrame) global.cancelAnimationFrame(rafId);
          else clearTimeout(rafId);
        }
        playing = false;
        ended = true;
        if (stageEl.parentNode) stageEl.parentNode.removeChild(stageEl);
        for (var si = 0; si < stages.length; si++) {
          if (stages[si].handle === handle) { stages.splice(si, 1); break; }
        }
      }
    };
    stages.push({ el: el, handle: handle });
    return handle;
  }

  // Live stages by element. Mount replaces the element's previous stage
  // instead of stacking a second rAF loop over one div; separate elements
  // keep concurrent stages (the engine harness mounts two plays side by
  // side to compare reproducibility). Destroy unregisters its own entry.
  var stages = [];

  function stageFor(el) {
    for (var i = 0; i < stages.length; i++) {
      if (stages[i].el === el) return stages[i];
    }
    return null;
  }

  var TroupeEngine = { mount: mount };

  // Self-mount: when #troupe exists and a resolved play is present, render
  // it. An empty stage is the signal to investigate — nothing renders, no
  // play means no play.
  function bootstrap() {
    var doc = global.document;
    if (!doc || !doc.getElementById) return;
    var el = doc.getElementById('troupe');
    if (!el) return;
    if (!global.TROUPE_PLAY) return;
    TroupeEngine.mount(el, global.TROUPE_PLAY);
  }
  if (global.document) {
    if (global.document.readyState === 'loading') {
      global.document.addEventListener('DOMContentLoaded', bootstrap, false);
    } else {
      bootstrap();
    }
  }

  global.TroupeEngine = TroupeEngine;
})(typeof window !== 'undefined' ? window : this);
