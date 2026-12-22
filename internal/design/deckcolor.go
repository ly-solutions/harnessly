package design

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The colours of a deck are worked out from three: the ground, the ink and the accent. A person or an agent picks those;
// what stands on what, the quiet text and the lines follow, always readable.

type deckRGB struct{ r, g, b float64 }

// parseDeckHex reads #rgb or #rrggbb.
func parseDeckHex(v string) (deckRGB, bool) {
	h, ok := strings.CutPrefix(strings.TrimSpace(v), "#")
	if !ok {
		return deckRGB{}, false
	}
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if len(h) != 6 || err != nil {
		return deckRGB{}, false
	}
	return deckRGB{float64(n >> 16), float64(n >> 8 & 255), float64(n & 255)}, true
}

func (c deckRGB) hex() string {
	at := func(v float64) int { return int(math.Round(min(255, max(0, v)))) }
	return fmt.Sprintf("#%02x%02x%02x", at(c.r), at(c.g), at(c.b))
}

// mix is c with a share of other in it.
func (c deckRGB) mix(other deckRGB, share float64) deckRGB {
	k := 1 - share
	return deckRGB{c.r*k + other.r*share, c.g*k + other.g*share, c.b*k + other.b*share}
}

func (c deckRGB) luminance() float64 {
	f := func(v float64) float64 {
		if v /= 255; v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*f(c.r) + 0.7152*f(c.g) + 0.0722*f(c.b)
}

func deckContrast(a, b deckRGB) float64 {
	x, y := a.luminance(), b.luminance()
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// toward moves c to a colour until it reads on the ground with the contrast asked for.
func (c deckRGB) toward(to, ground deckRGB, least float64) deckRGB {
	for share := 0.0; share < 1; share += 0.04 {
		if got := c.mix(to, share); deckContrast(got, ground) >= least {
			return got
		}
	}
	return to
}

// readable is the colour made to read on a ground, still that colour: on a light one it is deepened, not mixed with the
// ink, which turns an orange on a green ink brown.
func (c deckRGB) readable(ink, ground deckRGB, least float64) deckRGB {
	if ground.luminance() < 0.4 {
		return c.toward(ink, ground, least)
	}
	for k := 1.0; k > 0; k -= 0.02 {
		if got := (deckRGB{c.r * k, c.g * k, c.b * k}); deckContrast(got, ground) >= least {
			return got
		}
	}
	return ink
}

// deckInkVars are what the other two grounds of a slide, ink and accent, need beside the theme's own variables. A theme
// whose colours are not plain hex gets its ground colour for them: loud, but readable.
func deckInkVars(vars map[string]string) map[string]string {
	bg, ok1 := parseDeckHex(vars["--deck-bg"])
	ink, ok2 := parseDeckHex(vars["--deck-ink"])
	acc, ok3 := parseDeckHex(vars["--deck-acc"])
	on, ok4 := parseDeckHex(vars["--deck-on-acc"])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return map[string]string{"--deck-ink-mute": "var(--deck-bg)", "--deck-ink-line": "var(--deck-mute)", "--deck-ink-panel": "var(--deck-ink)",
			"--deck-ink-acc": "var(--deck-bg)", "--deck-acc-line": "var(--deck-on-acc)", "--deck-acc-big": "var(--deck-acc-ink)"}
	}
	return map[string]string{
		"--deck-ink-mute":  bg.mix(ink, 0.28).toward(bg, ink, 5).hex(),
		"--deck-ink-line":  ink.mix(bg, 0.26).hex(),
		"--deck-ink-panel": ink.mix(bg, 0.1).hex(),
		"--deck-ink-acc":   acc.toward(bg, ink, 4.6).hex(),
		"--deck-acc-line":  acc.mix(on, 0.3).hex(),
		// Large letters read at 3:1, so a number keeps more of the accent.
		"--deck-acc-big": acc.readable(ink, bg, 3.1).hex(),
	}
}

// DeckPalette is a whole theme from the ground, the ink and the accent.
func DeckPalette(bgHex, inkHex, accHex string) (map[string]string, error) {
	bg, ok1 := parseDeckHex(bgHex)
	ink, ok2 := parseDeckHex(inkHex)
	acc, ok3 := parseDeckHex(accHex)
	if !ok1 || !ok2 || !ok3 {
		return nil, deckErr(http400, "colours are written as #rrggbb: bg, ink and acc", "цвета пишутся как #rrggbb: bg, ink и acc")
	}
	if got := deckContrast(bg, ink); got < 7 {
		return nil, deckErr(http400, fmt.Sprintf("the ink reads at %.1f:1 on the ground, a slide needs 7:1: make one of them darker or lighter", got),
			fmt.Sprintf("контраст текста с фоном %.1f:1, слайду нужно 7:1: сделай один из них темнее или светлее", got))
	}
	if deckContrast(bg, acc) < 1.2 && math.Abs(bg.r-acc.r)+math.Abs(bg.g-acc.g)+math.Abs(bg.b-acc.b) < 90 {
		return nil, deckErr(http400, "the accent cannot be told from the ground: take another", "акцент не отличить от фона: возьми другой")
	}
	on := ink
	for _, c := range []deckRGB{bg, {255, 255, 255}, {17, 17, 17}} {
		if deckContrast(on, acc) < 4.6 && deckContrast(c, acc) > deckContrast(on, acc) {
			on = c
		}
	}
	panel := bg.mix(ink, 0.05)
	return map[string]string{"--deck-bg": bg.hex(), "--deck-ink": ink.hex(), "--deck-mute": ink.mix(bg, 0.32).toward(ink, panel, 5).hex(),
		"--deck-acc": acc.hex(), "--deck-on-acc": on.hex(), "--deck-acc-soft": bg.mix(acc, 0.16).hex(),
		"--deck-acc-ink": acc.readable(ink, bg, 4.6).hex(), "--deck-panel": panel.hex(), "--deck-line": bg.mix(ink, 0.2).hex()}, nil
}
