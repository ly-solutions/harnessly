package design

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	pics "image"
	"image/gif"
	_ "image/jpeg" // a poster may be a JPEG
	"image/png"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/webp"

	"github.com/ly-solutions/harnessly/internal/designkit"
)

// Media resolution for PPTX export: local asset paths (including /a/<id>/p/... and /kit/...),
// video embedding (with ffmpeg transcoding for WebM/OGV and reliable first-frame posters),
// animated GIF / animated WebP extraction, and Web Animations API frame capture for looping CSS demos.

const (
	maxPPTXVideoBytes     = 100 << 20
	maxPPTXGifBytes       = 40 << 20
	pptxAnimClipMaxDurMs  = 30000 // a loop is recorded whole up to 30 s; a longer one would start over in its middle
	pptxAnimClipFPS       = 15    // smooth & compact for PowerPoint embedding
	pptxAnimClipMaxPerSld = 2     // at most 2 recorded CSS-animation clips per slide
	pptxAnimClipTimeout   = 45 * time.Second
	pptxAnimClipProbes    = 4 // frames taken to see whether an animation is worth a clip
)

// resolveDeckAsset maps a browser URL or relative path on a slide to a safe local file path inside the project or
// an installed design kit. Returns "" when remote, invalid, or outside allowed roots.
func (l *Library) resolveDeckAsset(artifact, boardPath, raw string) string {
	p, _ := l.resolveDeckAssetReason(artifact, boardPath, raw)
	return p
}

func (l *Library) resolveDeckAssetReason(artifact, boardPath, raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "asset has no src"
	}
	if strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "blob:") {
		return "", "inline data/blob URL is not a local file"
	}
	pathPart := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", "invalid asset URL"
		}
		if u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
			return "", "remote URLs cannot be embedded"
		}
		pathPart = u.Path
	} else if i := strings.IndexAny(pathPart, "?#"); i >= 0 {
		pathPart = pathPart[:i]
	}

	// 1. Library board asset URL: /a/<ref>/p/<file>
	if ref, file, ok := ParsePagePath(pathPart); ok {
		if ref == artifact {
			projectDir := l.ProjectDir(artifact)
			return safeJoinUnder(projectDir, filepath.FromSlash(file))
		}
		return "", "asset belongs to another artifact"
	}

	// 2. Installed kit font/asset URL: /kit/<kit>/<version>/<file>
	if strings.HasPrefix(pathPart, "/kit/") || strings.HasPrefix(pathPart, "kit/") {
		trimmed := strings.TrimPrefix(strings.TrimPrefix(pathPart, "/"), "kit/")
		parts := strings.SplitN(trimmed, "/", 3)
		if len(parts) == 3 {
			if dec, err := url.PathUnescape(parts[2]); err == nil {
				parts[2] = dec
			}
			if root := designkit.Resolve(l.KitsDir(), parts[0], parts[1], nil); root != "" {
				return safeJoinUnder(root, filepath.FromSlash(parts[2]))
			}
		}
		return "", "kit asset not found"
	}

	if dec, err := url.PathUnescape(pathPart); err == nil {
		pathPart = dec
	}
	// 3. Preview/project prefix or relative path inside projectDir
	projectDir := l.ProjectDir(artifact)
	if _, after, ok := strings.Cut(pathPart, "/project/"); ok {
		return safeJoinUnder(projectDir, filepath.FromSlash(after))
	}
	if strings.HasPrefix(pathPart, "/") {
		return safeJoinUnder(projectDir, filepath.FromSlash(strings.TrimPrefix(pathPart, "/")))
	}
	baseDir := ""
	if boardPath != "" {
		dir := filepath.Dir(filepath.FromSlash(boardPath))
		if dir != "." && dir != "" {
			baseDir = dir
		}
	}
	return safeJoinUnder(projectDir, filepath.Join(baseDir, filepath.FromSlash(pathPart)))
}

func safeJoinUnder(root, rel string) (string, string) {
	base := filepath.Clean(root)
	full := filepath.Clean(filepath.Join(base, rel))
	r, err := filepath.Rel(base, full)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", "asset path is outside the project directory"
	}
	return full, ""
}

// deckVideoDOM is a visible <video> element measured in the slide DOM.
type deckVideoDOM struct {
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	Src        string  `json:"src"`
	Poster     string  `json:"poster"`
	PosterData string  `json:"posterData"`
	Autoplay   bool    `json:"autoplay"`
	Loop       bool    `json:"loop"`
	Muted      bool    `json:"muted"`
	Controls   bool    `json:"controls"`
	DelayMs    int     `json:"delayMs"`
	Step       int     `json:"step"`
	// Actor is the thing that moves the video is in (deckMark), -1 for none.
	Actor int `json:"actor"`
	// VW and VH are the clip's own size; Index is its place among the page's videos.
	VW    float64 `json:"vw"`
	VH    float64 `json:"vh"`
	Index int     `json:"index"`
	deckCutDOM
}

// deckCutDOM is how much of a video or a picture is cut on each side of its box, and the radius of its corners.
type deckCutDOM struct {
	Crop   [4]float64 `json:"crop"`
	Radius float64    `json:"radius"`
}

func (c deckCutDOM) cut(scale float64) pptxCut {
	return pptxCut{Crop: c.Crop, Radius: c.Radius * scale}
}

// deckAnimImageDOM is a visible <img> pointing to a .gif or .webp file.
type deckAnimImageDOM struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	Src   string  `json:"src"`
	Alt   string  `json:"alt"`
	Step  int     `json:"step"`
	Actor int     `json:"actor"`
	deckCutDOM
}

// resolveDeckVideo loads a local video clip and its poster for PPTX embedding, transcoding WebM/OGV to MP4
// and extracting a first-frame poster via ffmpeg when needed.
func resolveDeckVideo(ctx context.Context, l *Library, artifact, boardPath string, v deckVideoDOM, scale float64) (pptxVideo, string) {
	relPath, reason := l.resolveDeckAssetReason(artifact, boardPath, v.Src)
	if reason != "" {
		return pptxVideo{}, reason
	}
	st, err := os.Stat(relPath)
	if err != nil {
		return pptxVideo{}, "video file not found: " + filepath.Base(relPath)
	}
	if st.Size() == 0 {
		return pptxVideo{}, "video file is empty: " + filepath.Base(relPath)
	}
	if st.Size() > maxPPTXVideoBytes {
		return pptxVideo{}, fmt.Sprintf("video file exceeds %d MB limit", maxPPTXVideoBytes>>20)
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(relPath)), ".")
	var media []byte
	switch ext {
	case "mp4", "m4v", "mov":
		media, err = os.ReadFile(relPath)
		if err != nil {
			return pptxVideo{}, "could not read video file: " + err.Error()
		}
	case "webm", "ogv", "mkv":
		mp4Bytes, convErr := transcodeVideoToMP4(ctx, relPath)
		if convErr != nil {
			return pptxVideo{}, fmt.Sprintf("format .%s could not be transcoded to .mp4 (%v)", ext, convErr)
		}
		media, ext = mp4Bytes, "mp4"
	default:
		return pptxVideo{}, fmt.Sprintf("format .%s is not supported for PowerPoint embedding", ext)
	}

	var poster []byte
	posterExt := "png"
	if v.Poster != "" {
		if pPath := l.resolveDeckAsset(artifact, boardPath, v.Poster); pPath != "" {
			if raw, err := os.ReadFile(pPath); err == nil && len(raw) > 0 {
				switch strings.TrimPrefix(strings.ToLower(filepath.Ext(pPath)), ".") {
				case "jpg", "jpeg":
					poster, posterExt = raw, "jpg"
				case "png":
					poster, posterExt = raw, "png"
				case "webp":
					if img, err := decodeWebP(raw); err == nil {
						var pb bytes.Buffer
						if png.Encode(&pb, img) == nil {
							poster, posterExt = pb.Bytes(), "png"
						}
					}
				}
			}
		}
	}
	// PowerPoint cuts the clip as it cuts its poster: a poster of another shape would squeeze the clip.
	if c, _, err := pics.DecodeConfig(bytes.NewReader(poster)); err == nil && v.VW > 0 && v.VH > 0 && c.Height > 0 &&
		math.Abs(float64(c.Width)/float64(c.Height)/(v.VW/v.VH)-1) > 0.03 {
		poster = nil
	}
	if len(poster) == 0 && strings.HasPrefix(v.PosterData, "data:image/png;base64,") {
		if raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v.PosterData, "data:image/png;base64,")); err == nil && len(raw) > 0 {
			poster, posterExt = raw, "png"
		}
	}
	if len(poster) == 0 {
		if frame, err := extractVideoFirstFrame(ctx, relPath); err == nil && len(frame) > 0 {
			poster, posterExt = frame, "png"
		}
	}

	// Presentation screencasts without controls (e.g. muted playsinline) are meant to auto-play on slide entry.
	autoplay := v.Autoplay || (!v.Controls && v.Muted)
	return pptxVideo{
		X: v.X * scale, Y: v.Y * scale, W: v.W * scale, H: v.H * scale, pptxCut: v.cut(scale),
		Ext: ext, Media: media, Poster: poster, PosterExt: posterExt,
		Name: filepath.Base(relPath), Autoplay: autoplay, Loop: v.Loop, Muted: v.Muted, DelayMs: v.DelayMs,
	}, ""
}

// decodeWebP is a WebP picture in its true colours. Its luma and chroma keep to the range of a television signal (16 to
// 235), and Go's YCbCr is read as a JPEG's, over the whole range: black came out grey and white dull.
func decodeWebP(raw []byte) (pics.Image, error) {
	im, err := webp.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var yuv *pics.YCbCr
	var alpha *pics.NYCbCrA
	switch v := im.(type) {
	case *pics.YCbCr:
		yuv = v
	case *pics.NYCbCrA:
		yuv, alpha = &v.YCbCr, v
	default:
		return im, nil
	}
	b := yuv.Bounds()
	out := pics.NewNRGBA(b)
	level := func(v float64) uint8 { return uint8(math.Round(min(255, max(0, v)))) }
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := yuv.COffset(x, y)
			l, cb, cr := 1.164384*(float64(yuv.Y[yuv.YOffset(x, y)])-16), float64(yuv.Cb[c])-128, float64(yuv.Cr[c])-128
			o := out.PixOffset(x, y)
			out.Pix[o] = level(l + 1.596027*cr)
			out.Pix[o+1] = level(l - 0.391762*cb - 0.812968*cr)
			out.Pix[o+2] = level(l + 2.017232*cb)
			out.Pix[o+3] = 255
			if alpha != nil {
				out.Pix[o+3] = alpha.A[alpha.AOffset(x, y)]
			}
		}
	}
	return out, nil
}

func transcodeVideoToMP4(ctx context.Context, srcPath string) ([]byte, error) {
	ff := DeckFFmpeg()
	if ff == "" {
		return nil, fmt.Errorf("ffmpeg is not installed")
	}
	tmp, err := os.CreateTemp("", "deck-pptx-*.mp4")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	tctx, cancel := context.WithTimeout(ctx, pptxAnimClipTimeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, ff, "-y", "-i", srcPath,
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "22",
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
		"-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "128k",
		"-movflags", "+faststart", tmpPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %v (%s)", err, line(string(out)))
	}
	return os.ReadFile(tmpPath)
}

func extractVideoFirstFrame(ctx context.Context, srcPath string) ([]byte, error) {
	ff := DeckFFmpeg()
	if ff == "" {
		return nil, fmt.Errorf("ffmpeg is not installed")
	}
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, ff, "-hide_banner", "-loglevel", "error",
		"-i", srcPath, "-vframes", "1", "-f", "image2pipe", "-vcodec", "png", "-")
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, fmt.Errorf("no frame extracted")
	}
	return out, nil
}

// isAnimatedGIF reports whether raw bytes are a multi-frame GIF.
func isAnimatedGIF(raw []byte) bool {
	g, err := gif.DecodeAll(bytes.NewReader(raw))
	return err == nil && len(g.Image) > 1
}

// isAnimatedWebP reports whether raw bytes are an animated WebP (RIFF/WEBP containing an ANIM chunk).
func isAnimatedWebP(raw []byte) bool {
	if len(raw) < 16 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
		return false
	}
	return bytes.Contains(raw[:min(len(raw), 4096)], []byte("ANIM"))
}

// resolveDeckAnimImage returns a pptxImage if the <img> points to an animated GIF or animated WebP.
// Static images return ok=false so they stay crisp inside the slide's full-bleed PNG.
func resolveDeckAnimImage(ctx context.Context, l *Library, artifact, boardPath string, img deckAnimImageDOM, scale float64) (pptxImage, bool) {
	p := l.resolveDeckAsset(artifact, boardPath, img.Src)
	if p == "" {
		return pptxImage{}, false
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() == 0 || st.Size() > maxPPTXGifBytes {
		return pptxImage{}, false
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
	raw, err := os.ReadFile(p)
	if err != nil {
		return pptxImage{}, false
	}
	name := img.Alt
	if name == "" {
		name = filepath.Base(p)
	}
	switch ext {
	case "gif":
		if !isAnimatedGIF(raw) {
			return pptxImage{}, false
		}
		return pptxImage{
			X: img.X * scale, Y: img.Y * scale, W: img.W * scale, H: img.H * scale, pptxCut: img.cut(scale),
			Ext: "gif", Data: raw, Name: name,
		}, true
	case "webp":
		if !isAnimatedWebP(raw) {
			return pptxImage{}, false
		}
		gifBytes, err := convertAnimatedWebPToGIF(ctx, p)
		if err != nil || len(gifBytes) == 0 {
			return pptxImage{}, false
		}
		return pptxImage{
			X: img.X * scale, Y: img.Y * scale, W: img.W * scale, H: img.H * scale, pptxCut: img.cut(scale),
			Ext: "gif", Data: gifBytes, Name: name,
		}, true
	}
	return pptxImage{}, false
}

func convertAnimatedWebPToGIF(ctx context.Context, srcPath string) ([]byte, error) {
	ff := DeckFFmpeg()
	if ff == "" {
		return nil, fmt.Errorf("ffmpeg is not installed")
	}
	tmp, err := os.CreateTemp("", "deck-pptx-*.gif")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, ff, "-y", "-i", srcPath,
		"-vf", "split[s0][s1];[s0]palettegen=stats_mode=diff[p];[s1][p]paletteuse",
		"-loop", "0", tmpPath)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(tmpPath)
}

// deckAnimRegionDOM describes a looping CSS-animated container on a slide (e.g. an interactive phone mockup)
// that cannot be represented as a native PowerPoint entrance preset and should be captured as a looping MP4 clip.
type deckAnimRegionDOM struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	W       float64 `json:"w"`
	H       float64 `json:"h"`
	DurMs   float64 `json:"durMs"`
	DelayMs int     `json:"delayMs"`
	Name    string  `json:"name"`
	Path    []int   `json:"path"`
}

// deckFindLoopingAnims inspects Web Animations on the slide (when prefers-reduced-motion is no-preference)
// and groups infinite CSS animations into bounded non-overlapping bounding boxes (e.g. a phone prototype).
const deckFindLoopingAnims = `(() => {
  const W = innerWidth, H = innerHeight, pathOf = ` + deckPathOf + `, stepOf = ` + deckMediaStep + `;
  const step = STEP_VALUE;
  // Loops of several lengths come round together after their common multiple; past the longest clip, after the longest.
  const gcd = (a, b) => (b ? gcd(b, a % b) : a);
  const together = (a, b) => { const v = (a / gcd(a, b)) * b; return v <= LONGEST ? v : Math.max(a, b); };
  const anims = (document.getAnimations ? document.getAnimations() : []).filter((a) => {
    const t = a.effect && a.effect.getTiming ? a.effect.getTiming() : null;
    if (!t || t.iterations !== Infinity) return false;
    const dur = Number(t.duration);
    if (!Number.isFinite(dur) || dur < 200) return false;
    const el = a.effect && a.effect.target;
    if (!el || el.nodeType !== 1 || stepOf(el) !== step) return false;
    const cs = getComputedStyle(el);
    return cs.display !== 'none' && cs.visibility !== 'hidden';
  });
  if (!anims.length) return '[]';

  // Find the nearest clipping or data-block ancestor for each animated element so a multi-layer
  // mockup (like a phone screen with overflow:hidden) is captured as one clean box.
  const pickContainer = (el) => {
    let best = el;
    for (let n = el; n && n !== document.body && n !== document.documentElement; n = n.parentElement) {
      if (n.classList && (n.classList.contains('slide') || n.classList.contains('board'))) break;
      if (step && stepOf(n) !== step) break;
      const r = n.getBoundingClientRect();
      if (r.width > W * 0.75 && r.height > H * 0.75) break;
      const cs = getComputedStyle(n);
      if (n.hasAttribute('data-block') || cs.overflow === 'hidden' || cs.overflow === 'clip') {
        best = n;
        if (n.hasAttribute('data-block')) break;
      }
    }
    return best;
  };

  const groups = new Map();
  for (const a of anims) {
    const el = a.effect.target;
    const box = pickContainer(el);
    const t = a.effect.getTiming();
    const dur = Math.round((Number(t.duration) || 4000) * (/^alternate/.test(t.direction) ? 2 : 1));
    const cur = groups.get(box);
    const delay = Math.max(cur?.delay || 0, Math.round(t.delay));
    groups.set(box, { el: box, dur: cur ? together(cur.dur, dur) : dur, delay });
  }

  const out = [];
  for (const { el, dur, delay } of groups.values()) {
    const r = el.getBoundingClientRect();
    const x = Math.max(0, Math.floor(r.left));
    const y = Math.max(0, Math.floor(r.top));
    const right = Math.min(W, Math.ceil(r.right));
    const bottom = Math.min(H, Math.ceil(r.bottom));
    const w = right - x, h = bottom - y;
    // Skip tiny decorations (e.g. a 30px cursor) or full-slide backgrounds.
    if (w < 80 || h < 80 || (w > W * 0.85 && h > H * 0.85)) continue;
    // Do not capture a container that already holds a real <video>.
    if (el.matches('video') || el.querySelector('video')) continue;
    const path = pathOf(el);
    if (path) out.push({ x, y, w, h, durMs: dur, delayMs: delay, name: el.getAttribute('data-block') || 'Animation', path });
  }
  // Keep the outer region, including when two layers occupy exactly the same rectangle.
  // Its clip must span both periods, and must not borrow a delay from another part of the slide.
  out.sort((a, b) => (b.w * b.h) - (a.w * a.h) || a.path.length - b.path.length);
  const kept = [];
  for (const a of out) {
    const parent = kept.find((b) => b.x <= a.x && b.y <= a.y && b.x + b.w >= a.x + a.w && b.y + b.h >= a.y + a.h);
    if (parent) {
      parent.durMs = together(parent.durMs, a.durMs);
      parent.delayMs = Math.max(parent.delayMs, a.delayMs);
    } else if (kept.length < CLIP_LIMIT) kept.push(a);
  }
  return JSON.stringify(kept);
})()`

// deckLoopAt seeks the board to a frame of the region being recorded. The region's initial delay
// is a one-off in the slide timeline, outside the repeated video.
const deckLoopAt = `((ms) => {
  const all = document.getAnimations().filter((a) => a.effect && a.effect.getTiming().iterations === Infinity);
  all.forEach((a) => { try { a.pause(); a.currentTime = ms; } catch (e) {} });
  return true;
})(%.2f)`

// pptxAnimClipMaxTime is how long the frames of one animation may take to draw.
var pptxAnimClipMaxTime = 40 * time.Second

// captureDeckAnimClips records the endless animations of the board in the tab, which stands still under the player
// (deckHold), frame by frame through their own clock, as looping MP4 clips. It says where in the page each is, and
// whether a clip was omitted because of a limit or encoding error.
func captureDeckAnimClips(ctx context.Context, tab *deckTab, scale float64, step, limit int) (videos []pptxVideo, paths [][]int, skipped bool) {
	// Ask for one extra region to report a skipped animation without scanning an unbounded result.
	script := strings.NewReplacer("LONGEST", strconv.Itoa(pptxAnimClipMaxDurMs), "STEP_VALUE", strconv.Itoa(step),
		"CLIP_LIMIT", strconv.Itoa(limit+1)).Replace(deckFindLoopingAnims)
	var regions []deckAnimRegionDOM
	if err := tab.evalJSON(script, &regions); err != nil {
		return nil, nil, true
	}
	if len(regions) == 0 {
		return nil, nil, false
	}
	ff := DeckFFmpeg()
	if ff == "" || limit == 0 {
		return nil, nil, true
	}
	if len(regions) > limit {
		regions, skipped = regions[:limit], true
	}

	shoot := func(reg deckAnimRegionDOM, ms float64) ([]byte, error) {
		if _, err := tab.eval(fmt.Sprintf(deckLoopAt, ms+float64(reg.DelayMs))); err != nil {
			return nil, err
		}
		shot, err := tab.callLong("Page.captureScreenshot", map[string]any{
			// A frame is one of a hundred and more: a JPEG is taken several times faster than a PNG.
			"format": "jpeg", "quality": 92,
			"clip": map[string]any{"x": reg.X, "y": reg.Y, "width": reg.W, "height": reg.H, "scale": 1},
		})
		if err != nil {
			return nil, err
		}
		b64, _ := shot["data"].(string)
		pic, err := base64.StdEncoding.DecodeString(b64)
		if err == nil && len(pic) == 0 {
			err = errors.New("empty frame")
		}
		return pic, err
	}
	for _, reg := range regions {
		if ctx.Err() != nil {
			break
		}
		durMs := reg.DurMs
		if durMs <= 0 {
			durMs = 4000
		}
		if durMs > pptxAnimClipMaxDurMs {
			durMs = pptxAnimClipMaxDurMs
		}
		frames := int(math.Round(durMs / 1000.0 * pptxAnimClipFPS))
		if frames < 4 {
			frames = 4
		}
		if frames > pptxAnimClipMaxDurMs/1000*pptxAnimClipFPS {
			frames = pptxAnimClipMaxDurMs / 1000 * pptxAnimClipFPS
		}

		// A few frames first: an animation nobody sees (under a dialog, say) needs no clip, and one that takes minutes to
		// draw stays a picture.
		began, moves := time.Now(), false
		probes := make(map[int][]byte, pptxAnimClipProbes)
		for i := range pptxAnimClipProbes {
			if ctx.Err() != nil {
				return videos, paths, true
			}
			f := i * frames / pptxAnimClipProbes
			pic, err := shoot(reg, float64(f)/float64(frames)*durMs)
			if err != nil {
				skipped = true
				break
			}
			moves = moves || (i > 0 && !bytes.Equal(pic, probes[0]))
			probes[f] = pic
		}
		if !moves || len(probes) != pptxAnimClipProbes {
			continue
		}
		if time.Since(began)/pptxAnimClipProbes*time.Duration(frames) > pptxAnimClipMaxTime {
			skipped = true
			continue
		}

		tmpDir, err := os.MkdirTemp("", "deck-anim-*")
		if err != nil {
			skipped = true
			continue
		}
		var firstFrame []byte
		ok := true
		for f := 0; f < frames; f++ {
			if ctx.Err() != nil || time.Since(began) > pptxAnimClipMaxTime {
				ok = false
				break
			}
			pic, probed := probes[f]
			if !probed {
				pic, err = shoot(reg, float64(f)/float64(frames)*durMs)
				if err != nil {
					ok = false
					break
				}
			}
			if f == 0 {
				firstFrame = pic
			}
			if err := os.WriteFile(filepath.Join(tmpDir, fmt.Sprintf("f_%04d.jpg", f)), pic, 0o600); err != nil {
				ok = false
				break
			}
		}
		before := len(videos)
		if ok && len(firstFrame) > 0 {
			outMP4 := filepath.Join(tmpDir, "clip.mp4")
			tctx, cancel := context.WithTimeout(ctx, pptxAnimClipTimeout)
			cmd := exec.CommandContext(tctx, ff, "-y",
				"-framerate", fmt.Sprintf("%d/%.0f", frames*1000, durMs),
				"-i", filepath.Join(tmpDir, "f_%04d.jpg"),
				"-c:v", "libx264", "-threads", "2", "-preset", "veryfast", "-crf", "20",
				"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
				"-pix_fmt", "yuv420p", "-movflags", "+faststart",
				outMP4)
			encErr := cmd.Run()
			cancel()
			if encErr == nil {
				if mp4Bytes, err := os.ReadFile(outMP4); err == nil && len(mp4Bytes) > 0 {
					videos = append(videos, pptxVideo{
						X: reg.X * scale, Y: reg.Y * scale, W: reg.W * scale, H: reg.H * scale,
						Ext: "mp4", Media: mp4Bytes, Poster: firstFrame, PosterExt: "jpg",
						Name: fmt.Sprintf("%s %d.mp4", reg.Name, pptxAnimClipMaxPerSld-limit+len(videos)+1), Autoplay: true, Loop: true, Muted: true,
						DelayMs: reg.DelayMs,
					})
					paths = append(paths, reg.Path)
				}
			}
		}
		skipped = skipped || len(videos) == before
		_ = os.RemoveAll(tmpDir)
	}
	return videos, paths, skipped
}
