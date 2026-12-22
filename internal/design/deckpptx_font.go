package design

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/tdewolff/font"
)

// Font embedding for PPTX: web fonts (@font-face .woff2/.woff/.ttf/.otf) used on slides are decoded to SFNT
// (TrueType/OpenType), unicode-range subsets of the same family+style (e.g. latin.woff2 + cyrillic.woff2) are merged
// into a single font, and wrapped in an uncompressed EOT v0x00020002 container (.fntdata) so PowerPoint and
// LibreOffice render the presentation with the exact original typeface.

const maxPPTXFontFileBytes = 16 << 20

// pptxEmbeddedFont is one font family embedded in ppt/presentation.xml (<p:embeddedFont>).
// Each style slot holds EOT (.fntdata) bytes ready to write into ppt/fonts/fontN.fntdata.
type pptxEmbeddedFont struct {
	Family     string
	PANOSE     string // 20 hex chars (optional)
	Regular    []byte
	Bold       []byte
	Italic     []byte
	BoldItalic []byte
}

// deckFontFaceDOM is one @font-face rule collected from the slide's stylesheets.
type deckFontFaceDOM struct {
	Family string `json:"family"`
	Weight string `json:"weight"` // e.g. "400", "700", "100 900", "normal", "bold"
	Style  string `json:"style"`  // "normal", "italic", "oblique"
	Src    string `json:"src"`    // resolved URL of the font file
	Data   []byte `json:"-"`      // the file itself, when it is of the open font library (bringFonts)
}

// deckOpenFonts are the addresses of the open font library boards take their fonts from. Its licences let a document
// carry the fonts; those of other sites are not known, and stay out of the file.
var deckOpenFonts = []string{"https://fonts.googleapis.com/", "https://fonts.gstatic.com/"}

// deckOpenFontsMax is how many files of the open font library one presentation takes.
const deckOpenFontsMax = 60

// deckBringFont reads a file the board has shown its words with.
const deckBringFont = `(async (url) => {
  try {
    const got = await fetch(url, { signal: AbortSignal.timeout(15000) });
    if (!got.ok) return '';
    const raw = new Uint8Array(await got.arrayBuffer());
    let text = '';
    for (let i = 0; i < raw.length; i += 32768) text += String.fromCharCode(...raw.subarray(i, i + 32768));
    return btoa(text);
  } catch (e) { return ''; }
})(%s)`

// bringFonts gets the files of the open font library that the slides' words are in, by the browser that has them
// already. A font that does not come is told of with the others that are not in the file.
func (t *deckTab) bringFonts(faces []deckFontFaceDOM, used pptxFontUse) {
	have := map[string][]byte{}
	for i, f := range faces {
		isUsed := slices.ContainsFunc(slices.Collect(maps.Keys(used)), func(u string) bool { return strings.EqualFold(strings.TrimSpace(u), strings.TrimSpace(f.Family)) })
		if !isUsed || !slices.ContainsFunc(deckOpenFonts, func(o string) bool { return strings.HasPrefix(f.Src, o) }) {
			continue
		}
		raw, asked := have[f.Src]
		if !asked && len(have) < deckOpenFontsMax {
			if v, err := t.eval(fmt.Sprintf(deckBringFont, jsString(f.Src))); err == nil {
				text, _ := v.(string)
				raw, _ = base64.StdEncoding.DecodeString(text)
			}
			have[f.Src] = raw
		}
		faces[i].Data = raw
	}
}

// pptxFontUse is how many letters the slides show in each weight of a family.
type pptxFontUse map[string]map[int]int

func (u pptxFontUse) add(r pptxRun) {
	if r.Font == "" {
		return
	}
	if u[r.Font] == nil {
		u[r.Font] = map[int]int{}
	}
	u[r.Font][r.Weight] += utf8.RuneCountInString(r.Text)
}

// weight is the weight most of a family's letters are shown in, of the bold ones or of the others: PowerPoint keeps one
// of each.
func (u pptxFontUse) weight(family string, bold bool) int {
	best, most := 400, 0
	if bold {
		best = 700
	}
	for _, w := range slices.Sorted(maps.Keys(u[family])) {
		if n := u[family][w]; w > 0 && (w >= pptxBoldFrom) == bold && n > most {
			best, most = w, n
		}
	}
	return best
}

// pptxBoldFrom is the least weight that goes to PowerPoint as bold.
const pptxBoldFrom = 600

// faceDistance is how far the weights an @font-face has are from the one asked for.
func faceDistance(face string, weight int) int {
	lo, hi := 400, 400
	switch f := strings.Fields(strings.ToLower(face)); {
	case len(f) == 1 && f[0] == "bold":
		lo, hi = 700, 700
	case len(f) > 0 && atoiSafe(f[0]) > 0:
		lo = atoiSafe(f[0])
		hi = max(lo, atoiSafe(f[len(f)-1]))
	}
	return max(lo-weight, weight-hi, 0)
}

// ttfToEOT wraps raw TrueType/OpenType bytes in an uncompressed, unobfuscated EOT v0x00020002 header
// suitable for PowerPoint ppt/fonts/fontN.fntdata parts.
func ttfToEOT(ttf []byte, family, style string, weight uint32, italic bool, sf *font.SFNT) ([]byte, error) {
	if len(ttf) < 12 {
		return nil, fmt.Errorf("font too short")
	}
	// Extract metadata from raw SFNT tables (OS/2 and head) when available.
	var panose [10]byte
	var uniRange [4]uint32
	var cpRange [2]uint32
	var checkSumAdj uint32
	if sf != nil {
		if os2 := sf.Tables["OS/2"]; len(os2) >= 58 {
			copy(panose[:], os2[32:42])
			for i := 0; i < 4; i++ {
				uniRange[i] = binary.BigEndian.Uint32(os2[42+i*4 : 46+i*4])
			}
			if len(os2) >= 86 {
				cpRange[0] = binary.BigEndian.Uint32(os2[78:82])
				cpRange[1] = binary.BigEndian.Uint32(os2[82:86])
			}
		}
		if head := sf.Tables["head"]; len(head) >= 12 {
			checkSumAdj = binary.BigEndian.Uint32(head[8:12])
		}
		if family == "" && sf.Name != nil {
			if recs := sf.Name.Get(font.NameFontFamily); len(recs) > 0 {
				family = recs[0].String()
			}
		}
	}
	if family == "" {
		family = "CustomFont"
	}
	if style == "" {
		switch {
		case weight >= 600 && italic:
			style = "Bold Italic"
		case weight >= 600:
			style = "Bold"
		case italic:
			style = "Italic"
		default:
			style = "Regular"
		}
	}
	versionName := "Version 1.0"
	fullName := family
	if style != "Regular" {
		fullName = family + " " + style
	}

	utf16LE := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		b := make([]byte, len(u)*2)
		for i, v := range u {
			binary.LittleEndian.PutUint16(b[i*2:], v)
		}
		return b
	}
	famB := utf16LE(family)
	styB := utf16LE(style)
	verB := utf16LE(versionName)
	fullB := utf16LE(fullName)

	var hdr bytes.Buffer
	w32 := func(v uint32) { _ = binary.Write(&hdr, binary.LittleEndian, v) }
	w16 := func(v uint16) { _ = binary.Write(&hdr, binary.LittleEndian, v) }
	wStr := func(b []byte) {
		w16(0) // Padding
		w16(uint16(len(b)))
		hdr.Write(b)
	}

	// Fixed 82-byte prefix before Padding1
	w32(0)                // EOTSize (patched at end)
	w32(uint32(len(ttf))) // FontDataSize
	w32(0x00020002)       // Version 2.2
	w32(0)                // Flags: uncompressed, unobfuscated
	hdr.Write(panose[:])  // FontPANOSE (10 bytes)
	hdr.WriteByte(0x01)   // Charset: DEFAULT_CHARSET
	if italic {
		hdr.WriteByte(1)
	} else {
		hdr.WriteByte(0)
	}
	w32(weight) // Weight
	w16(0)      // fsType: 0 (installable embedding)
	w16(0x504C) // MagicNumber: "LP"
	for _, r := range uniRange {
		w32(r)
	}
	for _, r := range cpRange {
		w32(r)
	}
	w32(checkSumAdj) // CheckSumAdjustment
	w32(0)           // Reserved1
	w32(0)           // Reserved2
	w32(0)           // Reserved3
	w32(0)           // Reserved4

	wStr(famB)
	wStr(styB)
	wStr(verB)
	wStr(fullB)
	w16(0)      // Padding5
	w16(0)      // RootStringSize = 0
	w32(0x504C) // RootStringCheckSum
	w32(1252)   // EUDCCodePage
	w16(0)      // Padding6
	w16(0)      // SignatureSize = 0
	w32(0)      // EUDCFlags = 0
	w32(0)      // EUDCFontSize = 0

	total := hdr.Len() + len(ttf)
	out := make([]byte, total)
	copy(out, hdr.Bytes())
	copy(out[hdr.Len():], ttf)
	binary.LittleEndian.PutUint32(out[0:4], uint32(total))
	return out, nil
}

// fontStyleSlot classifies a CSS @font-face weight/style into OOXML's 4 embedding slots.
type fontStyleSlot int

const (
	slotRegular fontStyleSlot = iota
	slotBold
	slotItalic
	slotBoldItalic
)

func (s fontStyleSlot) bold() bool   { return s == slotBold || s == slotBoldItalic }
func (s fontStyleSlot) italic() bool { return s == slotItalic || s == slotBoldItalic }
func (s fontStyleSlot) name() string {
	return [...]string{"Regular", "Bold", "Italic", "Bold Italic"}[s]
}

func parseCSSFontSlots(weightStr, styleStr string) []fontStyleSlot {
	italic := strings.Contains(strings.ToLower(styleStr), "italic") || strings.Contains(strings.ToLower(styleStr), "oblique")
	w := strings.TrimSpace(strings.ToLower(weightStr))
	if w == "" || w == "normal" {
		if italic {
			return []fontStyleSlot{slotItalic}
		}
		return []fontStyleSlot{slotRegular}
	}
	if w == "bold" {
		if italic {
			return []fontStyleSlot{slotBoldItalic}
		}
		return []fontStyleSlot{slotBold}
	}
	// Variable font range like "100 900" covers both regular and bold.
	parts := strings.Fields(w)
	if len(parts) == 2 {
		lo, hi := atoiSafe(parts[0]), atoiSafe(parts[1])
		if lo > 0 && hi >= lo {
			var slots []fontStyleSlot
			if lo <= 550 {
				if italic {
					slots = append(slots, slotItalic)
				} else {
					slots = append(slots, slotRegular)
				}
			}
			if hi >= 600 {
				if italic {
					slots = append(slots, slotBoldItalic)
				} else {
					slots = append(slots, slotBold)
				}
			}
			if len(slots) > 0 {
				return slots
			}
		}
	}
	n := atoiSafe(parts[0])
	bold := n >= 600
	switch {
	case bold && italic:
		return []fontStyleSlot{slotBoldItalic}
	case bold:
		return []fontStyleSlot{slotBold}
	case italic:
		return []fontStyleSlot{slotItalic}
	default:
		return []fontStyleSlot{slotRegular}
	}
}

func atoiSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func panoseHex(sf *font.SFNT) string {
	if sf == nil {
		return ""
	}
	os2 := sf.Tables["OS/2"]
	if len(os2) < 42 {
		return ""
	}
	p := os2[32:42]
	allZero := true
	for _, b := range p {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return ""
	}
	return fmt.Sprintf("%02X%02X%02X%02X%02X%02X%02X%02X%02X%02X",
		p[0], p[1], p[2], p[3], p[4], p[5], p[6], p[7], p[8], p[9])
}

// buildCmap writes which glyph a letter is, in the two forms Windows reads: the old one for the first 65 thousand
// characters, without which a font there has no letters, and the full one.
func buildCmap(mapping map[rune]uint16) []byte {
	type group struct{ start, end, gid uint32 }
	var groups []group
	for _, r := range slices.Sorted(maps.Keys(mapping)) {
		u, g := uint32(r), uint32(mapping[r])
		if n := len(groups); n > 0 && u != 0x10000 && u == groups[n-1].end+1 && g == groups[n-1].gid+(u-groups[n-1].start) {
			groups[n-1].end = u
		} else {
			groups = append(groups, group{start: u, end: u, gid: g})
		}
	}
	short := make([]group, 0, len(groups)+1)
	for _, g := range groups {
		if g.end < 0xFFFF {
			short = append(short, g)
		}
	}
	short = append(short, group{start: 0xFFFF, end: 0xFFFF})
	var b bytes.Buffer
	w16 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, uint16(v)) }
	w32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }
	n := uint32(len(short))
	size := 16 + 8*n
	// Both tables are Windows's (3): the characters of the first plane (1), all of them (10).
	for _, v := range []uint32{0, 2, 3, 1} {
		w16(v)
	}
	w32(20)
	w16(3)
	w16(10)
	w32(20 + size)

	half, log := uint32(1), uint32(0)
	for half*2 <= n {
		half, log = half*2, log+1
	}
	for _, v := range []uint32{4, size, 0, n * 2, half * 2, log, (n - half) * 2} {
		w16(v)
	}
	for _, g := range short {
		w16(g.end)
	}
	w16(0)
	for _, g := range short {
		w16(g.start)
	}
	for _, g := range short {
		if g.start == 0xFFFF {
			w16(1)
		} else {
			w16(g.gid - g.start)
		}
	}
	for range short {
		w16(0)
	}

	w16(12)
	w16(0)
	w32(uint32(16 + 12*len(groups)))
	w32(0)
	w32(uint32(len(groups)))
	for _, g := range groups {
		w32(g.start)
		w32(g.end)
		w32(g.gid)
	}
	return b.Bytes()
}

// mergeSFNTDisjoint merges glyphs from extra into base whose Unicode codepoints are not already in base.
// This cleanly combines unicode-range subsets (such as latin.woff2 + cyrillic.woff2) without duplicate cmap errors,
// even when Subset pulls in shared composite component glyphs (e.g. Latin 'A' referenced by Cyrillic glyphs).
func mergeSFNTDisjoint(base, extra *font.SFNT) error {
	if base == nil || extra == nil {
		return fmt.Errorf("nil sfnt")
	}
	if base.IsTrueType && extra.IsTrueType {
		return joinFonts(base, extra)
	}
	keep := []uint16{0} // .notdef
	n := extra.NumGlyphs()
	for gid := uint16(1); gid < n; gid++ {
		runes := extra.GlyphToUnicode(gid)
		if len(runes) == 0 {
			continue
		}
		hasNew := false
		for _, r := range runes {
			if r > 0 && base.GlyphIndex(r) == 0 {
				hasNew = true
				break
			}
		}
		if hasNew {
			keep = append(keep, gid)
		}
	}
	if len(keep) <= 1 {
		return nil // nothing new to merge
	}
	// Only what stands for the letters themselves: other tables speak of the glyphs by their old numbers.
	sub, err := extra.Subset(keep, font.SubsetOptions{Tables: font.KeepMinTables})
	if err != nil {
		return err
	}
	// Strip any codepoints already present in base (e.g. composite components pulled in by Subset) from sub's cmap.
	mapping := map[rune]uint16{}
	sn := sub.NumGlyphs()
	for gid := uint16(1); gid < sn; gid++ {
		for _, r := range sub.GlyphToUnicode(gid) {
			if r > 0 && base.GlyphIndex(r) == 0 {
				if _, exists := mapping[r]; !exists {
					mapping[r] = gid
				}
			}
		}
	}
	if len(mapping) == 0 {
		return nil
	}
	sub.Tables["cmap"] = buildCmap(mapping)
	subClean, err := font.ParseSFNT(sub.Write(), 0)
	if err != nil {
		return err
	}
	return base.Merge(subClean, font.MergeOptions{})
}

// buildPPTXFonts puts the fonts of the slides' words into the file: the files of a family (one for each alphabet) become
// one font for its regular and one for its bold, each of the weight the slides show. broken names the families that are
// not whole in it.
func buildPPTXFonts(l *Library, artifact string, faces []deckFontFaceDOM, used pptxFontUse) (fonts []pptxEmbeddedFont, broken []string) {
	type slotKey struct {
		family string
		slot   fontStyleSlot
	}
	// Preserve canonical family casing from used (case-insensitive match).
	canonFamily := map[string]string{}
	for f := range used {
		canonFamily[strings.ToLower(strings.TrimSpace(f))] = f
	}

	// The files of each family and slot: those whose weight is the nearest to the one shown.
	type files struct {
		far   int
		paths []string
	}
	bySlot := map[slotKey]*files{}
	brought := map[string][]byte{}
	for _, face := range faces {
		fam, ok := canonFamily[strings.ToLower(strings.TrimSpace(face.Family))]
		if !ok {
			continue
		}
		localPath := face.Src
		if len(face.Data) > 0 {
			brought[localPath] = face.Data
		} else if localPath = l.resolveDeckAsset(artifact, "", face.Src); localPath == "" {
			continue
		}
		for _, sl := range parseCSSFontSlots(face.Weight, face.Style) {
			k, far := slotKey{fam, sl}, faceDistance(face.Weight, used.weight(fam, sl.bold()))
			f := bySlot[k]
			if f == nil || far < f.far {
				f = &files{far: far}
				bySlot[k] = f
			}
			if far == f.far && !slices.Contains(f.paths, localPath) {
				f.paths = append(f.paths, localPath)
			}
		}
	}

	load := func(p string, weight int) (*font.SFNT, error) {
		raw, err := brought[p], error(nil)
		if raw == nil {
			st, err := os.Stat(p)
			if err != nil || st.Size() == 0 || st.Size() > maxPPTXFontFileBytes {
				return nil, fmt.Errorf("font unavailable: %s", filepath.Base(p))
			}
			if raw, err = os.ReadFile(p); err != nil {
				return nil, err
			}
		}
		if raw, err = font.ToSFNT(raw); err != nil {
			return nil, err
		}
		sf, err := font.ParseSFNT(raw, 0)
		if err != nil {
			return nil, err
		}
		return fontOfWeight(sf, weight)
	}

	byFam := map[string]*pptxEmbeddedFont{}
	for k, f := range bySlot {
		// In one order every time, so that the same deck gives the same file.
		sort.Strings(f.paths)
		weight, style := used.weight(k.family, k.slot.bold()), k.slot.name()
		var whole *font.SFNT
		for _, p := range f.paths {
			sf, err := load(p, weight)
			if err == nil && whole != nil {
				err = mergeSFNTDisjoint(whole, sf)
			}
			if err != nil {
				if l.cfg.Log != nil {
					l.cfg.Log("warn", "deck pptx font", fmt.Errorf("%s: %w", filepath.Base(p), err))
				}
				if !slices.Contains(broken, k.family) {
					broken = append(broken, k.family)
				}
				continue
			}
			if whole == nil {
				whole = sf
			}
		}
		if whole == nil {
			continue
		}
		office := 400
		if k.slot.bold() {
			office = 700
		}
		nameFont(whole, k.family, style, office, k.slot.italic())
		eot, err := ttfToEOT(whole.Write(), k.family, style, uint32(office), k.slot.italic(), whole)
		if err != nil {
			continue
		}
		ef := byFam[k.family]
		if ef == nil {
			ef = &pptxEmbeddedFont{Family: k.family, PANOSE: panoseHex(whole)}
			byFam[k.family] = ef
		}
		switch k.slot {
		case slotRegular:
			ef.Regular = eot
		case slotBold:
			ef.Bold = eot
		case slotItalic:
			ef.Italic = eot
		case slotBoldItalic:
			ef.BoldItalic = eot
		}
	}
	for _, f := range slices.Sorted(maps.Keys(byFam)) {
		fonts = append(fonts, *byFam[f])
	}
	slices.Sort(broken)
	return fonts, broken
}
