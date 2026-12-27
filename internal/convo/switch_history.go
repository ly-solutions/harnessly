package convo

import (
	"errors"
	"io"
	"os"

	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/transcript"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A switched conversation keeps its old, closed native transcripts. The new
// CLI gets only the neutral handoff, never another CLI's session or signatures.
type previousTranscript struct {
	Provider  wire.Provider `json:"provider"`
	Path      string        `json:"path"`
	SessionID string        `json:"sessionId,omitempty"`
	Size      int64         `json:"size"`
}

func previousBytes(history []previousTranscript) int64 {
	var total int64
	for _, part := range history {
		total += part.Size
	}
	return total
}

// continuedSource maps byte cursors onto the original files. Only the last
// source is polled. Paging into a previous conversation never seeks the live
// parser or makes its entries look like a new user submission.
type continuedSource struct {
	feed.Source
	previous []previousTranscript
	base     int64
}

func (s *continuedSource) Tail(n int) transcript.Chunk {
	c := s.Source.Tail(n)
	c.FileSize += s.base
	c.StartByteOffset += s.base
	if c.FileSize == s.base && len(c.Entries) == 0 && !c.HasMore {
		past := s.beforePrevious(s.base, n)
		past.FileSize = c.FileSize
		return past
	}
	if len(c.Entries) == 0 && !c.HasMore {
		c.StartByteOffset = s.base
	}
	c.HasMore = c.HasMore || s.base > 0
	return c
}

func (s *continuedSource) Before(offset int64, n int) transcript.Chunk {
	if offset > s.base {
		c := s.Source.Before(offset-s.base, n)
		if len(c.Entries) > 0 {
			c.FileSize += s.base
			c.StartByteOffset += s.base
			c.HasMore = true
			return c
		}
		offset = s.base
	}
	return s.beforePrevious(offset, n)
}

func (s *continuedSource) beforePrevious(offset int64, n int) transcript.Chunk {
	base := s.base
	for i := len(s.previous) - 1; i >= 0; i-- {
		seg := s.previous[i]
		base -= seg.Size
		if seg.Size == 0 || offset <= base {
			continue
		}
		var src feed.Source
		switch seg.Provider {
		case wire.ProviderCodex:
			src = &feed.CodexSource{Path: seg.Path}
		case wire.ProviderAntigravity:
			src = &feed.AntigravitySource{Path: seg.Path}
		default:
			src = &feed.ClaudeSource{Path: seg.Path}
		}
		part := src.Before(min(offset-base, seg.Size), n)
		if len(part.Entries) == 0 {
			continue
		}
		part.StartByteOffset += base
		part.FileSize += base
		part.HasMore = part.HasMore || base > 0
		return part
	}
	return transcript.Chunk{}
}

func (s *continuedSource) Since() transcript.Incremental {
	inc := s.Source.Since()
	inc.NewOffset += s.base
	return inc
}
func (s *continuedSource) Close() {
	if closer, ok := s.Source.(interface{ Close() }); ok {
		closer.Close()
	}
}

// Stream the neutral snapshots in chronological order. Refuse an unavailable
// or changed segment rather than silently sending a partial history.
func switchHistory(store *handoff.ArtifactStore, id string, parts []previousTranscript) (string, error) {
	if store == nil {
		return "", ErrNoTranscript
	}
	var path string
	success := false
	defer func() {
		if !success && path != "" {
			_ = store.Release(id, path)
		}
	}()
	for _, part := range parts {
		if part.Size == 0 {
			continue
		}
		stamp, ok := stampFile(part.Path)
		if !ok || stamp.Size != part.Size || !endsWithNewline(part.Path, stamp.Size) {
			return "", ErrNoTranscript
		}
		art, err := store.Snapshot(id, part.Path, id)
		if err != nil {
			return "", err
		}
		file, _, err := store.Claim(id, art.ID, id)
		if err != nil {
			return "", err
		}
		if path == "" {
			path = file
		} else {
			err = appendSegment(path, file)
			_ = store.Release(id, file)
			if err != nil {
				return "", err
			}
		}
		if current, ok := stampFile(part.Path); !ok || current != stamp {
			return "", ErrNoTranscript
		}
	}
	success = true
	return path, nil
}

func appendSegment(path, segment string) error {
	in, err := os.Open(segment)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
