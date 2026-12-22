package design

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"sort"
	"unicode/utf16"

	"github.com/tdewolff/font"
)

// A web font is often one file with every weight in it (a variable font), cut by alphabets into several files.
// PowerPoint has two places for a family, regular and bold, and takes from each only the outlines the file begins with:
// a title of weight 700 came out as thin as the text. So the weight a slide shows is worked out of the variable font
// here, and the file gets a plain font of that weight.

var errFontData = errors.New("the font's data is broken")

// fontReader reads the numbers of a font's table; a read past the end is remembered, not a panic.
type fontReader struct {
	b   []byte
	at  int
	bad bool
}

func (r *fontReader) next(n int) []byte {
	if r.bad || n < 0 || r.at < 0 || r.at+n > len(r.b) {
		r.bad = true
		return make([]byte, max(n, 0))
	}
	r.at += n
	return r.b[r.at-n : r.at]
}
func (r *fontReader) u8() int          { return int(r.next(1)[0]) }
func (r *fontReader) u16() int         { return int(binary.BigEndian.Uint16(r.next(2))) }
func (r *fontReader) i16() int         { return int(int16(binary.BigEndian.Uint16(r.next(2)))) }
func (r *fontReader) u32() int         { return int(binary.BigEndian.Uint32(r.next(4))) }
func (r *fontReader) f2dot14() float64 { return float64(r.i16()) / 16384 }

func fontAt(b []byte, at int) *fontReader {
	return &fontReader{b: b, at: at, bad: at < 0 || at > len(b)}
}

// fontPlace is where on the font's axes (from -1 to 1 each) a weight is; the other axes stay as the file has them. ok is
// false when the font has no axis of weight.
func fontPlace(tables map[string][]byte, weight float64) (place []float64, ok bool, err error) {
	r := fontAt(tables["fvar"], 4)
	from := r.u16()
	r.u16()
	axes, size := r.u16(), r.u16()
	if r.bad || axes == 0 || axes > 64 {
		return nil, false, errFontData
	}
	place = make([]float64, axes)
	for i := range axes {
		r.at = from + i*size
		tag := string(r.next(4))
		least, usual, most := float64(int32(r.u32()))/65536, float64(int32(r.u32()))/65536, float64(int32(r.u32()))/65536
		if tag != "wght" {
			continue
		}
		ok = true
		v := min(max(weight, least), most)
		switch {
		case v < usual && usual > least:
			place[i] = (v - usual) / (usual - least)
		case v > usual && most > usual:
			place[i] = (v - usual) / (most - usual)
		}
	}
	if r.bad {
		return nil, false, errFontData
	}
	if len(tables["avar"]) == 0 {
		return place, ok, nil
	}
	a := fontAt(tables["avar"], 6)
	for i := range min(a.u16(), axes) {
		n, was, now, done := a.u16(), -1.0, -1.0, false
		for range n {
			from, to := a.f2dot14(), a.f2dot14()
			if !done && place[i] <= from {
				if from > was {
					place[i] = now + (place[i]-was)*(to-now)/(from-was)
				} else {
					place[i] = to
				}
				done = true
			}
			was, now = from, to
		}
	}
	if a.bad {
		return nil, false, errFontData
	}
	return place, ok, nil
}

// fontGlyph is an outline: its points, or the glyphs it is put together of (then a point is a part's place).
type fontGlyph struct {
	x, y   []float64
	on     []bool
	ends   []int
	parts  []fontPart
	left   float64
	across float64
}

type fontPart struct {
	flags, glyph int
	turn         []byte // the part's own scale, as it is in the file
	points       bool   // the place is said by numbers of points, not by a distance
	raw          []byte
}

func readGlyph(b []byte) (fontGlyph, error) {
	var g fontGlyph
	if len(b) == 0 {
		return g, nil
	}
	r := fontAt(b, 0)
	contours := r.i16()
	r.next(8)
	if contours < 0 {
		for more := true; more && !r.bad; {
			p := fontPart{flags: r.u16(), glyph: r.u16()}
			var dx, dy float64
			words, distance := p.flags&1 != 0, p.flags&2 != 0
			switch {
			case !distance:
				p.points, p.raw = true, slices.Clone(r.next(2+2*(p.flags&1)))
			case words:
				dx, dy = float64(r.i16()), float64(r.i16())
			default:
				dx, dy = float64(int8(r.u8())), float64(int8(r.u8()))
			}
			switch {
			case p.flags&0x08 != 0:
				p.turn = slices.Clone(r.next(2))
			case p.flags&0x40 != 0:
				p.turn = slices.Clone(r.next(4))
			case p.flags&0x80 != 0:
				p.turn = slices.Clone(r.next(8))
			}
			more = p.flags&0x20 != 0
			g.parts, g.x, g.y = append(g.parts, p), append(g.x, dx), append(g.y, dy)
		}
		if r.bad {
			return g, errFontData
		}
		return g, nil
	}
	n := 0
	for range contours {
		end := r.u16()
		g.ends, n = append(g.ends, end), end+1
	}
	r.next(r.u16())
	flags := make([]int, 0, n)
	for len(flags) < n && !r.bad {
		f, again := r.u8(), 0
		if f&8 != 0 {
			again = r.u8()
		}
		for range again + 1 {
			flags = append(flags, f)
		}
	}
	if r.bad || len(flags) != n {
		return g, errFontData
	}
	along := func(short, same int) []float64 {
		out, at := make([]float64, n), 0
		for i, f := range flags {
			switch {
			case f&short != 0 && f&same != 0:
				at += r.u8()
			case f&short != 0:
				at -= r.u8()
			case f&same == 0:
				at += r.i16()
			}
			out[i] = float64(at)
		}
		return out
	}
	g.x, g.y = along(2, 16), along(4, 32)
	for _, f := range flags {
		g.on = append(g.on, f&1 != 0)
	}
	if r.bad {
		return g, errFontData
	}
	return g, nil
}

// packedPoints reads the numbers of the points a change is given for; nil is all of them.
func packedPoints(r *fontReader) []int {
	n := r.u8()
	if n&0x80 != 0 {
		n = (n&0x7f)<<8 | r.u8()
	}
	if n == 0 {
		return nil
	}
	out, at := make([]int, 0, n), 0
	for len(out) < n && !r.bad {
		c := r.u8()
		for range c&0x7f + 1 {
			if c&0x80 != 0 {
				at += r.u16()
			} else {
				at += r.u8()
			}
			out = append(out, at)
		}
	}
	return out
}

func packedDeltas(r *fontReader, n int) []float64 {
	out := make([]float64, 0, n)
	for len(out) < n && !r.bad {
		c := r.u8()
		for range c&0x3f + 1 {
			switch {
			case c&0x80 != 0:
				out = append(out, 0)
			case c&0x40 != 0:
				out = append(out, float64(r.i16()))
			default:
				out = append(out, float64(int8(r.u8())))
			}
		}
	}
	return out
}

// between fills in the points of a contour a change says nothing of from their neighbours it moves.
func between(at, moved []float64, given []bool, from, to int) {
	var known []int
	for i := from; i <= to; i++ {
		if given[i] {
			known = append(known, i)
		}
	}
	if len(known) == 0 {
		return
	}
	for i := from; i <= to; i++ {
		if given[i] {
			continue
		}
		k := sort.SearchInts(known, i)
		a, b := known[(k+len(known)-1)%len(known)], known[k%len(known)]
		if at[a] > at[b] {
			a, b = b, a
		}
		switch {
		case at[a] == at[b]:
			if moved[a] == moved[b] {
				moved[i] = moved[a]
			}
		case at[i] <= at[a]:
			moved[i] = moved[a]
		case at[i] >= at[b]:
			moved[i] = moved[b]
		default:
			moved[i] = moved[a] + (at[i]-at[a])*(moved[b]-moved[a])/(at[b]-at[a])
		}
	}
}

// vary moves the points of a glyph (the last four are its sides) to a place on the font's axes.
func (g *fontGlyph) vary(data []byte, shared [][]float64, place []float64) error {
	if len(data) == 0 {
		return nil
	}
	r := fontAt(data, 0)
	count := r.u16()
	body := fontAt(data, r.u16())
	var common []int
	if count&0x8000 != 0 {
		common = packedPoints(body)
	}
	n := len(g.x)
	wasX, wasY := slices.Clone(g.x), slices.Clone(g.y)
	at := body.at
	for range count & 0x0fff {
		size, index := r.u16(), r.u16()
		tuple := func() []float64 {
			t := make([]float64, len(place))
			for i := range t {
				t[i] = r.f2dot14()
			}
			return t
		}
		var peak, first, last []float64
		if index&0x8000 != 0 {
			peak = tuple()
		} else if i := index & 0x0fff; i < len(shared) {
			peak = shared[i]
		} else {
			return errFontData
		}
		if index&0x4000 != 0 {
			first, last = tuple(), tuple()
		}
		if r.bad {
			return errFontData
		}
		much := 1.0
		for i, p := range peak {
			v := place[i]
			switch {
			case p == 0 || v == p:
			case first != nil && (v <= first[i] || v >= last[i]) || first == nil && (v == 0 || v < min(0, p) || v > max(0, p)):
				much = 0
			case first == nil:
				much *= v / p
			case v < p:
				much *= (v - first[i]) / (p - first[i])
			default:
				much *= (last[i] - v) / (last[i] - p)
			}
		}
		d := fontAt(data, at)
		at += size
		if much == 0 {
			continue
		}
		points := common
		if index&0x2000 != 0 {
			points = packedPoints(d)
		}
		count := len(points)
		if points == nil {
			count = n
		}
		dx, dy := packedDeltas(d, count), packedDeltas(d, count)
		if d.bad || len(dx) != count || len(dy) != count {
			return errFontData
		}
		mx, my := dx, dy
		if points != nil {
			given := make([]bool, n)
			mx, my = make([]float64, n), make([]float64, n)
			for i, p := range points {
				if p < n {
					given[p], mx[p], my[p] = true, dx[i], dy[i]
				}
			}
			from := 0
			for _, end := range g.ends {
				between(wasX, mx, given, from, end)
				between(wasY, my, given, from, end)
				from = end + 1
			}
		}
		for i := range n {
			g.x[i] += mx[i] * much
			g.y[i] += my[i] * much
		}
	}
	return nil
}

func roundFont(v float64) int { return int(math.Floor(v + 0.5)) }

type fontBox struct{ x0, y0, x1, y1 int }

// write is the glyph as a font keeps it. boxes are those of the glyphs, for one that is put together of others.
func (g *fontGlyph) write(box fontBox) []byte {
	if len(g.ends) == 0 && len(g.parts) == 0 {
		return nil
	}
	var b bytes.Buffer
	w16 := func(v int) { b.Write([]byte{byte(v >> 8), byte(v)}) }
	head := len(g.ends)
	if len(g.parts) > 0 {
		head = -1
	}
	for _, v := range []int{head, box.x0, box.y0, box.x1, box.y1} {
		w16(v)
	}
	if len(g.parts) > 0 {
		for i, p := range g.parts {
			// The font's instructions for small screens are gone with their tables.
			flags := p.flags &^ 0x0100
			if !p.points {
				flags |= 1
			}
			w16(flags)
			w16(p.glyph)
			if p.points {
				b.Write(p.raw)
			} else {
				w16(roundFont(g.x[i]))
				w16(roundFont(g.y[i]))
			}
			b.Write(p.turn)
		}
	} else {
		for _, e := range g.ends {
			w16(e)
		}
		w16(0)
		var xs, ys bytes.Buffer
		atX, atY := 0, 0
		put := func(out *bytes.Buffer, d, short, same int) int {
			switch {
			case d == 0:
				return same
			case d > 0 && d < 256:
				out.WriteByte(byte(d))
				return short | same
			case d < 0 && d > -256:
				out.WriteByte(byte(-d))
				return short
			}
			out.Write([]byte{byte(d >> 8), byte(d)})
			return 0
		}
		for i := range g.x {
			x, y := roundFont(g.x[i]), roundFont(g.y[i])
			f := put(&xs, x-atX, 2, 16) | put(&ys, y-atY, 4, 32)
			if g.on[i] {
				f |= 1
			}
			b.WriteByte(byte(f))
			atX, atY = x, y
		}
		b.Write(xs.Bytes())
		b.Write(ys.Bytes())
	}
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// fontAlone are the tables a plain font does without: those of its axes, of its way down the page, and the instructions
// for small screens, which are written for the outlines and the numbers of the one file they came in.
var fontAlone = []string{"fvar", "gvar", "avar", "cvar", "HVAR", "VVAR", "MVAR", "STAT", "vhea", "vmtx", "VORG", "cvt ", "fpgm", "prep",
	"hdmx", "LTSH", "VDMX", "DSIG"}

// fontOfWeight makes a plain font of one weight out of a variable one; a font with one weight only loses what stands in
// the way of putting its alphabets together.
func fontOfWeight(sf *font.SFNT, weight int) (*font.SFNT, error) {
	if !sf.IsTrueType {
		return sf, nil
	}
	tables := map[string][]byte{}
	for tag, b := range sf.Tables {
		if !slices.Contains(fontAlone, tag) {
			tables[tag] = slices.Clone(b)
		}
	}
	if len(sf.Tables["fvar"]) > 0 && len(sf.Tables["gvar"]) > 0 {
		place, ok, err := fontPlace(sf.Tables, float64(weight))
		if err != nil {
			return nil, err
		}
		if ok {
			if err := varyFont(sf.Tables, tables, place); err != nil {
				return nil, err
			}
		}
	}
	return font.ParseSFNT((&font.SFNT{IsTrueType: true, Tables: tables}).Write(), 0)
}

// varyFont writes the outlines and widths of was at a place on its axes into now.
func varyFont(was, now map[string][]byte, place []float64) error {
	if len(was["head"]) < 54 || len(was["hhea"]) < 36 {
		return errFontData
	}
	total := fontAt(was["maxp"], 4).u16()
	long := fontAt(was["head"], 50).u16() != 0
	loca, glyf, hmtx := fontAt(was["loca"], 0), was["glyf"], fontAt(was["hmtx"], 0)
	wide := fontAt(was["hhea"], 34).u16()

	gv := fontAt(was["gvar"], 4)
	axes, sharedN, sharedAt, varied, flags, dataAt := gv.u16(), gv.u16(), gv.u32(), gv.u16(), gv.u16(), gv.u32()
	if gv.bad || axes != len(place) || wide == 0 {
		return errFontData
	}
	sizes := make([]int, varied+1)
	for i := range sizes {
		if flags&1 != 0 {
			sizes[i] = gv.u32()
		} else {
			sizes[i] = gv.u16() * 2
		}
	}
	sr := fontAt(was["gvar"], sharedAt)
	shared := make([][]float64, sharedN)
	for i := range shared {
		for range axes {
			shared[i] = append(shared[i], sr.f2dot14())
		}
	}

	place2 := func() int {
		if long {
			return loca.u32()
		}
		return loca.u16() * 2
	}
	glyphs := make([]fontGlyph, total)
	from, across := place2(), 0
	for i := range glyphs {
		to := place2()
		if loca.bad || from > to || to > len(glyf) {
			return errFontData
		}
		g, err := readGlyph(glyf[from:to])
		if err != nil {
			return err
		}
		if i < wide {
			across = hmtx.u16()
		}
		least := 0
		if to > from {
			least = fontAt(glyf, from+2).i16()
		}
		// The sides of a glyph are points of it too: they move with its weight.
		side := float64(least - hmtx.i16())
		n := len(g.x)
		g.x, g.y = append(g.x, side, side+float64(across), 0, 0), append(g.y, 0, 0, 0, 0)
		if i < varied && !gv.bad && dataAt+sizes[i+1] <= len(was["gvar"]) && sizes[i] < sizes[i+1] {
			if err := g.vary(was["gvar"][dataAt+sizes[i]:dataAt+sizes[i+1]], shared, place); err != nil {
				return err
			}
		}
		g.left, g.across = g.x[n], g.x[n+1]-g.x[n]
		g.x, g.y = g.x[:n], g.y[:n]
		if len(g.parts) == 0 {
			for j := range g.x {
				g.x[j] -= g.left
			}
		}
		glyphs[i], from = g, to
	}
	if hmtx.bad || gv.bad || sr.bad {
		return errFontData
	}

	var outGlyf, outLoca, outHmtx bytes.Buffer
	w16 := func(b *bytes.Buffer, v int) { b.Write([]byte{byte(v >> 8), byte(v)}) }
	most := 0
	whole := fontBox{math.MaxInt16, math.MaxInt16, math.MinInt16, math.MinInt16}
	for i := range glyphs {
		g := &glyphs[i]
		xs, ys := outline(glyphs, i, 0)
		box := fontBox{}
		if len(xs) > 0 {
			box = fontBox{roundFont(slices.Min(xs)), roundFont(slices.Min(ys)), roundFont(slices.Max(xs)), roundFont(slices.Max(ys))}
			whole = fontBox{min(whole.x0, box.x0), min(whole.y0, box.y0), max(whole.x1, box.x1), max(whole.y1, box.y1)}
		}
		_ = binary.Write(&outLoca, binary.BigEndian, uint32(outGlyf.Len()))
		outGlyf.Write(g.write(box))
		w := max(0, roundFont(g.across))
		most = max(most, w)
		w16(&outHmtx, w)
		w16(&outHmtx, box.x0)
	}
	_ = binary.Write(&outLoca, binary.BigEndian, uint32(outGlyf.Len()))
	now["glyf"], now["loca"], now["hmtx"] = outGlyf.Bytes(), outLoca.Bytes(), outHmtx.Bytes()
	binary.BigEndian.PutUint16(now["hhea"][34:], uint16(total))
	binary.BigEndian.PutUint16(now["hhea"][10:], uint16(most))
	binary.BigEndian.PutUint16(now["head"][50:], 1)
	if whole.x0 <= whole.x1 {
		for i, v := range []int{whole.x0, whole.y0, whole.x1, whole.y1} {
			binary.BigEndian.PutUint16(now["head"][36+2*i:], uint16(int16(v)))
		}
	}
	return nil
}

// outline is every point of a glyph, with those of the glyphs it is put together of, for its box.
func outline(glyphs []fontGlyph, i, deep int) (xs, ys []float64) {
	if i >= len(glyphs) || deep > 8 {
		return nil, nil
	}
	g := glyphs[i]
	if len(g.parts) == 0 {
		return g.x, g.y
	}
	for j, p := range g.parts {
		px, py := outline(glyphs, p.glyph, deep+1)
		m := [4]float64{1, 0, 0, 1}
		r := fontAt(p.turn, 0)
		switch len(p.turn) {
		case 2:
			m[0] = r.f2dot14()
			m[3] = m[0]
		case 4:
			m[0], m[3] = r.f2dot14(), r.f2dot14()
		case 8:
			m[0], m[1], m[2], m[3] = r.f2dot14(), r.f2dot14(), r.f2dot14(), r.f2dot14()
		}
		dx, dy := g.x[j], g.y[j]
		if p.points {
			dx, dy = 0, 0
		}
		for k := range px {
			xs = append(xs, px[k]*m[0]+py[k]*m[2]+dx)
			ys = append(ys, px[k]*m[1]+py[k]*m[3]+dy)
		}
	}
	return xs, ys
}

// joinFonts adds the letters of extra base has none of. The outlines are put after those of base as they are.
func joinFonts(base, extra *font.SFNT) error {
	letters, added := map[rune]uint16{}, 0
	n, m := int(base.NumGlyphs()), int(extra.NumGlyphs())
	if n+m > math.MaxUint16 {
		return errors.New("too many glyphs for one font")
	}
	for i := range n {
		for _, r := range base.GlyphToUnicode(uint16(i)) {
			letters[r] = uint16(i)
		}
	}
	for i := range m {
		for _, r := range extra.GlyphToUnicode(uint16(i)) {
			if _, ok := letters[r]; !ok && r > 0 && i > 0 {
				letters[r] = uint16(n + i)
				added++
			}
		}
	}
	if added == 0 {
		return nil
	}
	upem := func(t map[string][]byte) int { return fontAt(t["head"], 18).u16() }
	if upem(base.Tables) != upem(extra.Tables) || len(base.Tables["head"]) < 54 || len(base.Tables["hhea"]) < 36 || len(base.Tables["maxp"]) < 32 || len(extra.Tables["maxp"]) < 32 {
		return errors.New("the fonts are of different measures")
	}
	var glyf, loca, hmtx bytes.Buffer
	add := func(t map[string][]byte, count, first int) error {
		long := fontAt(t["head"], 50).u16() != 0
		at, sides, wide := fontAt(t["loca"], 0), fontAt(t["hmtx"], 0), fontAt(t["hhea"], 34).u16()
		offset := func() int {
			if long {
				return at.u32()
			}
			return at.u16() * 2
		}
		from, across := offset(), 0
		for i := range count {
			to := offset()
			if at.bad || from > to || to > len(t["glyf"]) {
				return errFontData
			}
			b := slices.Clone(t["glyf"][from:to])
			if g, err := readGlyph(b); err != nil {
				return err
			} else if len(g.parts) > 0 && first > 0 {
				p := 10
				for _, part := range g.parts {
					binary.BigEndian.PutUint16(b[p+2:], uint16(part.glyph+first))
					p += 6 + 2*(part.flags&1) + len(part.turn)
				}
			}
			_ = binary.Write(&loca, binary.BigEndian, uint32(glyf.Len()))
			glyf.Write(b)
			for glyf.Len()%4 != 0 {
				glyf.WriteByte(0)
			}
			if i < wide {
				across = sides.u16()
			}
			_ = binary.Write(&hmtx, binary.BigEndian, [2]uint16{uint16(across), uint16(sides.i16())})
			from = to
		}
		if sides.bad {
			return errFontData
		}
		return nil
	}
	if err := add(base.Tables, n, 0); err != nil {
		return err
	}
	if err := add(extra.Tables, m, n); err != nil {
		return err
	}
	_ = binary.Write(&loca, binary.BigEndian, uint32(glyf.Len()))

	out := map[string][]byte{}
	for tag, b := range base.Tables {
		out[tag] = slices.Clone(b)
	}
	out["glyf"], out["loca"], out["hmtx"], out["cmap"] = glyf.Bytes(), loca.Bytes(), hmtx.Bytes(), buildCmap(letters)
	delete(out, "post")
	if post := base.Tables["post"]; len(post) >= 32 {
		// The names of single glyphs are of no use, and there are more glyphs now than names.
		out["post"] = slices.Clone(post[:32])
		binary.BigEndian.PutUint32(out["post"], 0x00030000)
	}
	binary.BigEndian.PutUint16(out["head"][50:], 1)
	binary.BigEndian.PutUint16(out["hhea"][34:], uint16(n+m))
	binary.BigEndian.PutUint16(out["maxp"][4:], uint16(n+m))
	// What a reader sets aside for one glyph, the box of all of them and the alphabets: the most of the two.
	most := func(table string, at int, less bool) {
		a, b := out[table], extra.Tables[table]
		if x, y := fontAt(a, at).i16(), fontAt(b, at).i16(); len(b) >= at+2 && (y > x) != less && x != y {
			copy(a[at:at+2], b[at:at+2])
		}
	}
	for at := 6; at < 32; at += 2 {
		most("maxp", at, false)
	}
	most("hhea", 10, false)
	most("head", 36, true)
	most("head", 38, true)
	most("head", 40, false)
	most("head", 42, false)
	if a, b := out["OS/2"], extra.Tables["OS/2"]; len(a) >= 86 && len(b) >= 86 {
		for i := range a {
			if i >= 42 && i < 58 || i >= 78 && i < 86 {
				a[i] |= b[i]
			}
		}
	}
	whole, err := font.ParseSFNT((&font.SFNT{IsTrueType: true, Tables: out}).Write(), 0)
	if err != nil {
		return err
	}
	*base = *whole
	return nil
}

// nameFont makes a font say what it is in the file: its family, whether it is the bold or the italic of it, and that it
// may be kept in a document. An office program that finds another name or weight inside puts a font of its own.
func nameFont(sf *font.SFNT, family, style string, weight int, italic bool) {
	if os2 := sf.Tables["OS/2"]; len(os2) >= 64 {
		binary.BigEndian.PutUint16(os2[4:], uint16(weight))
		binary.BigEndian.PutUint16(os2[8:], 0)
		sel := binary.BigEndian.Uint16(os2[62:]) &^ (1 | 1<<5 | 1<<6)
		if italic {
			sel |= 1
		}
		if weight >= 600 {
			sel |= 1 << 5
		}
		if !italic && weight < 600 {
			sel |= 1 << 6
		}
		binary.BigEndian.PutUint16(os2[62:], sel)
	}
	if head := sf.Tables["head"]; len(head) >= 46 {
		mac := uint16(0)
		if weight >= 600 {
			mac |= 1
		}
		if italic {
			mac |= 2
		}
		binary.BigEndian.PutUint16(head[44:], mac)
	}
	full := family
	if style != "Regular" {
		full += " " + style
	}
	post := make([]rune, 0, len(full))
	for _, r := range family + "-" + style {
		if r > 32 && r < 127 && !slices.Contains([]rune("[](){}<>/%"), r) {
			post = append(post, r)
		}
	}
	names := []struct {
		id   int
		text string
	}{{1, family}, {2, style}, {3, full + " 1.0"}, {4, full}, {5, "Version 1.0"}, {6, string(post)}}
	var head, text bytes.Buffer
	w16 := func(v int) { head.Write([]byte{byte(v >> 8), byte(v)}) }
	w16(0)
	w16(len(names))
	w16(6 + 12*len(names))
	for _, n := range names {
		u := utf16.Encode([]rune(n.text))
		for _, v := range []int{3, 1, 0x409, n.id, 2 * len(u), text.Len()} {
			w16(v)
		}
		for _, c := range u {
			text.Write([]byte{byte(c >> 8), byte(c)})
		}
	}
	sf.Tables["name"] = append(head.Bytes(), text.Bytes()...)
}
