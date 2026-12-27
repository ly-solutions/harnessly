package thumbnail

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func TestSmallIsOnlyADisplayCopy(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 1440, 900))
	for i := range im.Pix {
		im.Pix[i] = byte(i / 11)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, nil); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Clone(b.Bytes())
	small := Small(raw)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(small))
	if err != nil || cfg.Width != 320 || cfg.Height != 200 || len(small) >= len(raw) || !bytes.Equal(raw, b.Bytes()) {
		t.Fatalf("size: %+v %v %d of %d", cfg, err, len(small), len(raw))
	}
	if !bytes.Equal(small, Small(raw)) || !bytes.Equal(small, Small(small)) {
		t.Fatal("a second read changed the preview")
	}
	invalid := bytes.Repeat([]byte("bad"), 4096)
	if !bytes.Equal(Small(invalid), invalid) {
		t.Fatal("invalid JPEG changed")
	}
}
