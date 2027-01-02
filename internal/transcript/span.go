package transcript

import (
	"math"
	"os"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// A span is a stretch of a transcript that begins at a line of its own: one conversation can hold several stretches of
// one file (an agent's session it left for another agent and came back to), and a page of one must not show the lines
// of the other. Entries keep the ids a read of the whole file gives them.

// ReadClaudeSpan is up to max entries of the lines of [from, before), the last ones.
func ReadClaudeSpan(path string, from, before int64, max int) Chunk {
	out := Chunk{Entries: []*jsvalue.Object{}, StartByteOffset: from}
	if claudeCatch(func() {
		size, ok := spanEnd(path, before)
		if !ok || size <= from {
			return
		}
		buf, err := readRangeBytes(path, from, size)
		if err != nil {
			return
		}
		content, partial := wholeLines(claudeDecode(buf))
		r := parseClaude(content, textAt{start: from, firstLine: -1})
		c := r.chunk(max, from, false)
		c.FileSize, c.HasMore = size-partial, len(r.entries) > max
		c.Summary, c.CustomTitle, c.Carry = r.summary, r.customTitle, r.carry
		out = c
	}) {
		return Chunk{Entries: []*jsvalue.Object{}, StartByteOffset: from}
	}
	return out
}

// ReadCodexSpan is up to max entries of the lines of [from, before), the last ones, read on to until (< 0 for the end
// of the file) so that its calls meet their ends: as ReadCodexBefore, the page holds what those lines add as well.
func ReadCodexSpan(path string, from, before int64, max int, until int64, opts CodexOptions) (out Chunk) {
	none := emptyCodexChunk()
	none.StartByteOffset = from
	defer recoverCodex(func() { out = none })
	size, err := fileSize(path)
	if err != nil || min(before, size) <= from {
		return none
	}
	before = min(before, size)
	// From its end by growing windows, as ReadCodexBefore does: only a page that reaches the span's own start needs the
	// read that stops there.
	if max < math.MaxInt32 {
		if c := ReadCodexBefore(path, before, max, until, opts); len(c.Entries) > 0 && c.StartByteOffset >= from {
			c.FileSize, c.HasMore = before, c.StartByteOffset > from
			return c
		}
	}
	end := size
	if until >= 0 {
		end = min(until, size)
	}
	if max == math.MaxInt32 {
		c := readCodexRange(path, from, max64(end, before), from, opts)
		c.FileSize, c.HasMore = before, false
		return c
	}
	content, err := readCodexExact(path, from, before)
	if err != nil {
		return none
	}
	cut := from
	r := parseCodexWithOffsets(content, from, newCodexState(opts.ImageURL))
	if at := len(r.entries) - max; at > 0 && at < len(r.entryOffsets) {
		cut = r.entryOffsets[at]
	}
	c := readCodexRange(path, from, max64(end, before), cut, opts)
	c.FileSize, c.HasMore = before, cut > from
	return c
}

// ReadAntigravitySpan is up to max entries of the lines of [from, before), the last ones.
func ReadAntigravitySpan(path string, from, before int64, max int, roots ...string) Chunk {
	out := Chunk{Entries: []*jsvalue.Object{}, StartByteOffset: from}
	if before <= from {
		return out
	}
	if max > 0 && max < math.MaxInt32 { // by growing windows from its end, as in ReadCodexSpan
		if c := ReadAntigravityBefore(path, before, max, roots...); len(c.Entries) > 0 && c.StartByteOffset >= from {
			c.HasMore = c.StartByteOffset > from
			return c
		}
	}
	f, err := OpenAntigravity(path, roots...)
	if err != nil {
		return out
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return out
	}
	end := min(before, st.Size())
	if end <= from {
		return out
	}
	buf := make([]byte, end-from)
	n, _ := f.ReadAt(buf, from)
	whole, partial := wholeLines(claudeDecode(buf[:n]))
	entries := ParseAntigravityContentAt(whole, from)
	cut := antigravityCut(entries, max)
	out.Entries, out.FileSize, out.HasMore = entries[cut:], end-partial, cut > 0
	if cut > 0 {
		out.StartByteOffset = antigravityEntryOffset(entries[cut].String("id"), from)
	}
	return out
}

func spanEnd(path string, before int64) (int64, bool) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return min(before, st.Size()), true
}
