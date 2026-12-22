# Video: real motion

Everything in a scene hangs on one time. GSAP is the main choice for 2D: choreography, type, drawn paths, morphs, camera. The kit is
served by the library, no CDN, and only what a board asks for is loaded.

## Wiring

In the board's `<head>`, after `support.js`:

```html
<script src="/__lib/motion/gsap.min.js"></script>
<script src="/__lib/motion/DrawSVGPlugin.min.js"></script>   <!-- only what this scene uses -->
<script src="/__lib/motion/tk.js"></script>
<script>
tkVideo.motion(function (root) {
  tk.enter('.title', { at: 0.3, from: 'up' });
  tk.draw('.route path', { at: 0.9, dur: 1.4 });
  tk.tl.to('.dot', { x: '40vw', duration: 1.2, ease: 'power2.inOut' }, 1.0);
});
</script>
```

- `tkVideo.motion(fn)` runs fn once, after the board is drawn and the fonts and images are in. Every tween made inside is gathered and
  sought with the scene's time. Build everything in fn, never at the top of a script: the elements are not there yet.
- Do not play, pause or seek yourself, do not use `gsap.ticker`, `ScrollTrigger`, `onUpdate` with memory or `Math.random` at draw time. Random
  values chosen once in fn are fine: the runtime seeds them.
- `/__lib/motion/` has: `gsap.min.js`, `tk.js`, `rig.js` and `art/` (heroes, things, backdrops: `{{cli}} design video guide characters`), `CustomEase`, `CustomBounce`, `CustomWiggle`, `EasePack`, `DrawSVGPlugin`, `MorphSVGPlugin`,
  `MotionPathPlugin`, `SplitText`, `Physics2DPlugin`, `PhysicsPropsPlugin`, `ScrambleTextPlugin`, `TextPlugin`, `Flip` (all `.min.js`).
- Do not mix on one element: `data-build-in`/`data-tk-at` and GSAP both write its opacity and transform.
- Mark the beats for the time line: `data-tk-mark="1.0"` (seconds) on a `data-block` gives the person a moment to pin comments to and does
  not move anything. Give the scene a length: `{{cli}} design video scene set <id> "<scene>" --dur 8s`. `tkVideo.info().motionDur` is where
  your motion ends; the check warns when it runs past the scene.

## A whole scene to start from

A scene is one `.dc.html` file in the project, with the page's own name. Everything of it: the head with the kit and the motion, the
template in `<x-dc>` (styles in `<helmet>`, then `<main>`), and the empty component the engine wants. Six seconds, both formats, checked by
`design video check`. Give it `--dur 6s`, then change the idea, not the skeleton.

```html
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Orders are growing</title>
<link rel="stylesheet" href="./deck-theme.css">
<script src="./support.js"></script>
<script src="/__lib/motion/gsap.min.js"></script>
<script src="/__lib/motion/tk.js"></script>
<script>
tkVideo.motion(function (root) {
  var count = root.querySelector('.count');
  var n = { v: 0 };
  tk.enter('.title', { at: 0.3, from: 'up' });
  tk.tl.fromTo('.bar', { scaleY: 0 }, { scaleY: 1, duration: 0.7, stagger: 0.12, ease: 'expo.out' }, 1.1);
  // A number is a function of time too: nothing is remembered between the frames.
  tk.tl.fromTo(n, { v: 0 }, { v: 128, duration: 1.4, ease: 'power2.out',
    onUpdate: function () { count.textContent = Math.round(n.v); } }, 1.1);
  // The camera is one move of the wrapper. What stands near the edge leaves the frame as it zooms in.
  tk.camera('.world', { at: 3.2, dur: 1.8, zoom: 1.05 });
});
</script>
</head>
<body>
<x-dc>
<helmet><style>
html,body{margin:0;background:var(--deck-bg)}
.slide{position:relative;width:100vw;height:100vh;container-type:size;overflow:hidden;background:var(--deck-bg);color:var(--deck-ink);font-family:var(--deck-font)}
.world{position:absolute;inset:0}
.title,.num{position:absolute;left:10cqw;margin:0;line-height:1.2}
.title{top:12cqh;font-size:7cqmin;font-weight:700}
.num{top:28cqh;font-size:14cqmin;font-weight:800;font-variant-numeric:tabular-nums;color:var(--deck-acc)}
.bars{position:absolute;left:10cqw;right:10cqw;bottom:14cqh;height:32cqh;display:flex;align-items:flex-end;gap:3cqw}
.bar{flex:1;transform-origin:50% 100%;border-radius:1cqmin;background:var(--deck-acc)}
@container (orientation: portrait) { .title{top:16cqh;font-size:8cqmin} .bars{bottom:24cqh;height:34cqh} }
</style></helmet>
<main class="board slide"><div class="world">
  <h1 class="title" data-block="Title" data-tk-mark="0.3">Orders are growing</h1>
  <p class="num" data-block="Number" data-tk-mark="1.1">+<span class="count">0</span>%</p>
  <div class="bars" data-block="Bars">
    <i class="bar" style="height:35%"></i><i class="bar" style="height:50%"></i><i class="bar" style="height:72%"></i><i class="bar" style="height:100%"></i>
  </div>
</div></main>
</x-dc>
<script type="text/x-dc" data-dc-script>
class Component extends DCLogic { renderVals() { return {}; } }
</script>
</body>
</html>
```

## Presets

`tk.enter`, `tk.exit`, `tk.accent`, `tk.camera` (`.drift`, `.shake`), `tk.draw`, `tk.text`, `tk.physical.drop`, `tk.physical.hop`, and the living ones: `tk.morph`,
`tk.drawHand`, `tk.squash`, `tk.inertia`, `tk.parallax`, `tk.particles`. A scene with a character is written as the hero's actions with `tk.rig`:
`{{cli}} design video guide characters`. Each takes `at` in seconds, adds
to `tk.tl` and returns it. Read the head of `/__lib/motion/tk.js` for options. Use them for the common moves and write plain tweens on
`tk.tl` for what makes the scene its own: presets alone look like presets.

## Rules that keep a frame honest

- **Never two tweens on one property of one target at one time.** The later one takes its start value on the first pass, so a frame reached
  by seeking differs from the same frame played. Move the camera with one tween at a time, or lay moves on separate wrappers. The check
  reports it as `motion-overlap`.
- **Start values with `fromTo` or `gsap.set` at the start,** moves with `to`. Do not use `from` after a `to` on the same property.
- **`DrawSVG` owns `stroke-dasharray`.** To draw a dashed line, draw a mask over it.
- **Animate `x`, `y`, `scale`, `rotation`, `opacity`.** `top`, `left`, `width`, `height` shift the layout and shimmer.
- **Sizes in `vw`, `vh`, `vmin`, `%` or `calc(var(--u) * n)`,** so that one scene serves 16:9 and 9:16.

## The craft

- **One moving idea at a time.** One main move per key element. The eye follows what moves: decide where it looks at every moment.
- **Timing.** Entrance 400-700 ms, accent 200-300 ms, exit about half of the entrance, stagger 40-80 ms. Overlap actions: the next starts
  before the previous ends. Then let it rest: after text appears, one second for every 2-3 words.
- **Easing has character.** Entrances `expo.out`, `power3.out`; exits `power2.in`; moves from place to place `power2.inOut`; something alive
  `back.out(1.7)`, `elastic.out(1, 0.5)`, `CustomBounce`. Never `linear` except for constant drift and rotation.
- **Principles.** Anticipation before a big move, follow-through and overlap after it, squash and stretch on what has weight, arcs instead of
  straight lines (`MotionPathPlugin`), secondary action on a slower layer, parallax on the depth layers.
- **A camera makes a scene.** Put the scene in one `.world` wrapper and move it: push in on the point, pan along a path. Slow drift of
  1-2% keeps a still frame alive. A zoom pushes what stands near the edge out of the frame: the check then warns of a block outside the
  frame, and it is the camera, not the block's place. Fine when the block has done its work; else zoom less or keep it nearer the middle.
- **Type.** Reveal by word or line with `SplitText` and a mask, not whole blocks. A number counts up with `snap`.
- **Safe zones.** Key content in the inner 80%. In 9:16 keep clear of the top 250 px and bottom 400 px of 1920.
- **Do not:** fade everything in the same way, bounce everything, move several things that compete, end on an empty frame, use a move that
  means nothing.

## Motion language (Apple / Linear / Stripe standard)

- **Anti-slop in video.** Ban: uniform fade-ins across every block, generic bordered cards around every bullet, `linear` or default `ease` on
  entrances, dead static frames with zero camera life, and walls of paragraph text on screen.
- **Beat choreography & overlap.** Structure each scene into 3–4 crisp rhythmic beats: core statement reveal → visual proof (live tabular
  counter, bar/ring, drawn SVG path, UI morph) → reading breath → lock/packshot. Overlap consecutive beats by `-=0.2`..`-=0.35` so motion
  flows instead of starting and stopping.
- **Kinetic typography.** Reveal headlines by line or word cluster out of a clipped mask (`overflow: hidden`, `yPercent: 110 -> 0`,
  `expo.out` / `power3.out`, `0.4–0.6s`), never chaotic letter-by-letter scatter. All animated metrics must use
  `font-variant-numeric: tabular-nums` with clean `snap`.
- **Depth & camera.** Wrap the scene in `.world` with subtle continuous drift (`scale: 1 -> 1.03`) or purposeful focal push-in. Move background
  glow/grid layers at 0.3× speed for depth parallax. Keep one clear focal point per beat.
