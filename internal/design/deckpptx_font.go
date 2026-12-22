package design

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"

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

// buildCmapFormat12 encodes a minimal OpenType cmap table (Windows Unicode full repertoire, format 12).
func buildCmapFormat12(mapping map[rune]uint16) []byte {
	runes := make([]rune, 0, len(mapping))
	for r := range mapping {
		runes = append(runes, r)
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })
	type group struct {
		start, end, gid uint32
	}
	var groups []group
	for _, r := range runes {
		u := uint32(r)
		g := uint32(mapping[r])
		if n := len(groups); n > 0 && u == groups[n-1].end+1 && g == groups[n-1].gid+(u-groups[n-1].start) {
			groups[n-1].end = u
		} else {
			groups = append(groups, group{start: u, end: u, gid: g})
		}
	}
	var b bytes.Buffer
	w16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
	w32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }
	// cmap header: version=0, numTables=1
	w16(0)
	w16(1)
	// EncodingRecord: platformID=3 (Windows), encodingID=10 (Unicode full), offset=12
	w16(3)
	w16(10)
	w32(12)
	// Format 12 subtable: format=12, reserved=0, length=16+12*len(groups), language=0, numGroups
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
	sub, err := extra.Subset(keep, font.SubsetOptions{Tables: font.KeepAllTables})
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
	sub.Tables["cmap"] = buildCmapFormat12(mapping)
	subClean, err := font.ParseSFNT(sub.Write(), 0)
	if err != nil {
		return err
	}
	return base.Merge(subClean, font.MergeOptions{})
}

// buildPPTXFonts resolves, decodes, merges unicode-range subsets, and wraps in EOT all local @font-face fonts
// actually referenced by text runs on the slides.
func buildPPTXFonts(l *Library, artifact string, faces []deckFontFaceDOM, usedFamilies map[string]bool) []pptxEmbeddedFont {
	if len(faces) == 0 || len(usedFamilies) == 0 {
		return nil
	}
	type slotKey struct {
		family string
		slot   fontStyleSlot
	}
	// Preserve canonical family casing from usedFamilies (case-insensitive match).
	canonFamily := map[string]string{}
	for f := range usedFamilies {
		canonFamily[strings.ToLower(strings.TrimSpace(f))] = strings.TrimSpace(f)
	}

	// Collect unique local file paths per (family, slot).
	bySlot := map[slotKey][]string{}
	seenFile := map[slotKey]map[string]bool{}
	for _, face := range faces {
		fam, ok := canonFamily[strings.ToLower(strings.TrimSpace(face.Family))]
		if !ok {
			continue
		}
		localPath := l.resolveDeckAsset(artifact, "", face.Src)
		if localPath == "" {
			continue
		}
		for _, sl := range parseCSSFontSlots(face.Weight, face.Style) {
			k := slotKey{family: fam, slot: sl}
			if seenFile[k] == nil {
				seenFile[k] = map[string]bool{}
			}
			if !seenFile[k][localPath] {
				seenFile[k][localPath] = true
				bySlot[k] = append(bySlot[k], localPath)
			}
		}
	}
	if len(bySlot) == 0 {
		return nil
	}

	// Decode and cache SFNT per file path so variable fonts used in both regular and bold are parsed once.
	rawCache := map[string][]byte{}
	loadSFNT := func(p string) ([]byte, *font.SFNT, error) {
		raw, ok := rawCache[p]
		if !ok {
			st, err := os.Stat(p)
			if err != nil || st.Size() == 0 || st.Size() > maxPPTXFontFileBytes {
				return nil, nil, fmt.Errorf("font unavailable: %s", filepath.Base(p))
			}
			raw, err = os.ReadFile(p)
			if err != nil {
				return nil, nil, err
			}
			rawCache[p] = raw
		}
		sfntBytes, err := font.ToSFNT(raw)
		if err != nil {
			return nil, nil, err
		}
		sf, err := font.ParseSFNT(sfntBytes, 0)
		if err != nil {
			return sfntBytes, nil, nil
		}
		return sfntBytes, sf, nil
	}

	byFam := map[string]*pptxEmbeddedFont{}
	for k, paths := range bySlot {
		// Sort paths deterministically so latin is merged with cyrillic in a stable order.
		sort.Strings(paths)
		var baseSF *font.SFNT
		var baseBytes []byte
		merged := false
		for _, p := range paths {
			sb, sf, err := loadSFNT(p)
			if err != nil || len(sb) == 0 {
				continue
			}
			if baseBytes == nil {
				baseBytes, baseSF = sb, sf
				continue
			}
			if baseSF != nil && sf != nil {
				if err := mergeSFNTDisjoint(baseSF, sf); err == nil {
					merged = true
				}
			}
		}
		if baseBytes == nil {
			continue
		}
		finalTTF := baseBytes
		if merged && baseSF != nil {
			if out := baseSF.Write(); len(out) > 12 {
				finalTTF = out
			}
		}
		var weight uint32 = 400
		italic := false
		styleName := "Regular"
		switch k.slot {
		case slotBold:
			weight, styleName = 700, "Bold"
		case slotItalic:
			italic, styleName = true, "Italic"
		case slotBoldItalic:
			weight, italic, styleName = 700, true, "Bold Italic"
		}
		eot, err := ttfToEOT(finalTTF, k.family, styleName, weight, italic, baseSF)
		if err != nil {
			continue
		}
		ef := byFam[k.family]
		if ef == nil {
			ef = &pptxEmbeddedFont{Family: k.family, PANOSE: panoseHex(baseSF)}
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

	fams := make([]string, 0, len(byFam))
	for f := range byFam {
		fams = append(fams, f)
	}
	sort.Strings(fams)
	out := make([]pptxEmbeddedFont, 0, len(fams))
	for _, f := range fams {
		ef := byFam[f]
		if len(ef.Regular) > 0 || len(ef.Bold) > 0 || len(ef.Italic) > 0 || len(ef.BoldItalic) > 0 {
			out = append(out, *ef)
		}
	}
	return out
}
