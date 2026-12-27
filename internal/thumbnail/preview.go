// Package thumbnail makes a small display copy of an already authorized board JPEG.
// The board, its original screenshot and exports are never modified.
package thumbnail

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/jpeg"
	"sync"

	"golang.org/x/image/draw"
)

const maxSide = 320

// A few MiB per process at most. A miss or collision just costs a new resize.
// Authorization and the source read always happen before this cache.
var previews struct {
	sync.Mutex
	slots [64]struct {
		sum  [32]byte
		data []byte
	}
}

var drawing = make(chan struct{}, 2)

// Small returns the input unchanged for an unknown format, an oversized raster,
// a busy server or a copy that would save no bytes.
func Small(data []byte) []byte {
	if len(data) < 4096 || len(data) > 4<<20 {
		return data
	}
	sum := sha256.Sum256(data)
	slot := &previews.slots[int(sum[0])%len(previews.slots)]
	previews.Lock()
	if slot.sum == sum && slot.data != nil {
		out := slot.data
		previews.Unlock()
		return out
	}
	previews.Unlock()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	side := max(cfg.Width, cfg.Height)
	if err != nil || side <= maxSide || side > 2400 || min(cfg.Width, cfg.Height) < 1 {
		return data
	}
	select {
	case drawing <- struct{}{}:
		defer func() { <-drawing }()
	default:
		return data
	}
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return data
	}
	w, h := max(1, cfg.Width*maxSide/side), max(1, cfg.Height*maxSide/side)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var buf bytes.Buffer
	if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 80}) != nil || buf.Len() >= len(data) {
		return data
	}
	out := buf.Bytes()
	if len(out) <= 64<<10 {
		previews.Lock()
		slot.sum, slot.data = sum, out
		previews.Unlock()
	}
	return out
}
