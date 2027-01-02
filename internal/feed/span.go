package feed

import (
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/transcript"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Span reads the stretch [From, To) of one transcript, by the byte offsets of the file; To < 0 is a stretch that still
// grows. A conversation whose agent left its session and came back to it holds two stretches of one file: read whole,
// each would show the turns of the other a second time.
type Span struct {
	Provider wire.Provider
	Path     string
	// Root is the folder an Antigravity transcript outside the CLI's own must lie in.
	Root     string
	From, To int64
}

// Read is up to max entries of the stretch whose lines start before the byte, the last ones.
func (s Span) Read(before int64, max int) transcript.Chunk {
	if s.To >= 0 {
		before = min(before, s.To)
	}
	switch s.Provider {
	case wire.ProviderCodex:
		return transcript.ReadCodexSpan(s.Path, s.From, before, max, s.To, transcript.CodexOptions{})
	case wire.ProviderAntigravity:
		if s.Root != "" {
			return transcript.ReadAntigravitySpan(s.Path, s.From, before, max, filepath.Clean(s.Root))
		}
		return transcript.ReadAntigravitySpan(s.Path, s.From, before, max)
	}
	// From its end by growing windows, as a transcript is read: only a page that reaches the span's own start needs the
	// read that stops there.
	if c := transcript.ReadBefore(s.Path, before, max); len(c.Entries) > 0 && c.StartByteOffset >= s.From {
		c.HasMore = c.StartByteOffset > s.From
		return c
	}
	return transcript.ReadClaudeSpan(s.Path, s.From, before, max)
}

// From reads a live transcript from a byte on: the lines before it belong to an earlier stretch. The reads that go
// forward are the source's own.
type From struct {
	Source
	Span Span
}

// NewFrom limits src, a reader of the whole transcript, to what the span begins with; from 0 it is src itself.
func NewFrom(src Source, span Span) Source {
	if span.From <= 0 {
		return src
	}
	span.To = -1
	return &From{Source: src, Span: span}
}

func (s *From) Tail(max int) transcript.Chunk {
	c := s.Source.Tail(max)
	if c.FileSize < s.Span.From {
		// The file is shorter than where the stretch began (cut, or replaced by another): there is nothing of it to show.
		c.Entries, c.StartByteOffset, c.FileSize, c.HasMore = nil, s.Span.From, s.Span.From, false
		return c
	}
	if c.StartByteOffset < s.Span.From {
		cut := s.Span.Read(c.FileSize, max)
		c.Entries, c.StartByteOffset, c.HasMore = cut.Entries, cut.StartByteOffset, cut.HasMore
		return c
	}
	c.HasMore = c.StartByteOffset > s.Span.From
	return c
}

func (s *From) Before(beforeByte int64, max int) transcript.Chunk {
	if beforeByte <= s.Span.From {
		return transcript.Chunk{StartByteOffset: s.Span.From}
	}
	c := s.Source.Before(beforeByte, max)
	if c.StartByteOffset < s.Span.From {
		return s.Span.Read(beforeByte, max)
	}
	c.HasMore = c.StartByteOffset > s.Span.From
	return c
}

func (s *From) Close() {
	if c, ok := s.Source.(interface{ Close() }); ok {
		c.Close()
	}
}

// providerKey is where a source of several transcripts says whose an entry is (SetProvider).
const providerKey = "agent"

// SetProvider says which agent wrote a source entry, in a source that reads the transcripts of more than one.
func SetProvider(o *jsvalue.Object, p wire.Provider) { o.Set(providerKey, string(p)) }

// EndOfTurn is a source entry that ends the turn an agent left open when it was stopped for another one: its transcript
// says nothing of that, and the turn would stand as one at work for good.
func EndOfTurn(id string, at float64) *jsvalue.Object {
	o := jsvalue.NewObject()
	o.Set("id", id)
	o.Set("type", "turn-end")
	o.Set("timestamp", at)
	return o
}
