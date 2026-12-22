package usagefeed

import (
	"bufio"
	"encoding/json"
	"io"
	"os"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The spool is the spend the runtime counts itself, from the usage events of a stream rather than from a transcript:
// a live session (internal/livesession) keeps no transcript, for its context holds pictures of the person's screen.
// The runtime appends call and session records to the spool file (SpoolFile), one JSON line each, holding numbers and
// ids and no text; the feed copies the lines it has not copied yet into the outbox.

// SpoolFile is the spool's name in the runtime's data folder ("v2/<SpoolFile>").
const SpoolFile = "live-usage.jsonl"

// spoolMax is the most records one pass copies from the spool.
const spoolMax = 5000

// spoolState is how far the spool was copied: its first Off bytes.
type spoolState struct {
	Off int64 `json:"off"`
}

// readSpool is the records after off in path and the offset after the last whole line. A file shorter than off was
// made anew (the runtime rotated it): it is read from its start. A record of a session without an account is the CLI's
// own sign-in's (idents).
func readSpool(path string, off int64, idents map[string]Identity) ([]hubproto.UsageRecord, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, off
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() < off {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, off
	}
	var out []hubproto.UsageRecord
	r := bufio.NewReaderSize(f, 64<<10)
	for len(out) < spoolMax {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break // the last line is not whole yet: it is read next time
		}
		off += int64(len(line))
		var rec hubproto.UsageRecord
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		switch {
		case rec.Kind == hubproto.UsageCall && rec.Call != nil && rec.Call.MsgKey != "":
			rec.Session = nil
		case rec.Kind == hubproto.UsageSession && rec.Session != nil && rec.Session.SessionKey != "":
			if rec.Session.AccountRef == "" {
				id := idents[rec.Session.Provider]
				rec.Session.AccountRef, rec.Session.AuthMode = id.AccountRef, id.AuthMode
				if rec.Session.BaseURLHost == "" {
					rec.Session.BaseURLHost = id.BaseURLHost
				}
			}
			rec.Call = nil
		default:
			continue
		}
		rec.Seq, rec.At = 0, 0
		rec.Window, rec.Balance, rec.Tool = nil, nil, nil
		out = append(out, rec)
	}
	return out, off
}
