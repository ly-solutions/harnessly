package history

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/dbblobs"
)

// HRN-2077: the pictures of a message come inline, as a data URL in the id of its attachment, and were most of
// what the chats took in the database. With HUB_DB_BLOBS=s3 they are kept in the hub's bucket and the body names them:
//
//	{"id": "hub-blob:<object>:data:image/png;base64,", ...}
//
// Whoever reads a page gets the data URL back (FillPictures), so nothing outside the hub's tables knows.

const (
	pictureRef = "hub-blob:"
	// pictureMin is the smallest data URL worth an object of its own.
	pictureMin = 32 << 10
)

var pictureHead = regexp.MustCompile(`^data:image/[a-z0-9.+-]{1,40};base64,`)

// movePictures is an entry with its big pictures in the bucket; the entry as it came when it has none, or when the
// bucket did not take one (the picture then stays in the body).
func movePictures(ctx context.Context, b *dbblobs.Blobs, machine, conv string, raw json.RawMessage) (json.RawMessage, bool) {
	if !b.Moves() || len(raw) < pictureMin || !bytes.Contains(raw, []byte("data:image/")) {
		return raw, false
	}
	return eachPicture(raw, func(id string) (string, bool) {
		head := pictureHead.FindString(id)
		if head == "" || len(id) < pictureMin {
			return "", false
		}
		data, err := base64.StdEncoding.DecodeString(id[len(head):])
		if err != nil || base64.StdEncoding.EncodeToString(data) != id[len(head):] {
			return "", false // could not be given back as it came
		}
		blob, err := b.Put(ctx, dbblobs.History, machine, conv, data)
		if err != nil {
			return "", false
		}
		return pictureRef + blob + ":" + head, true
	})
}

// eachPicture changes the ids of an entry's attachments for which fn has another.
func eachPicture(raw json.RawMessage, fn func(id string) (string, bool)) (json.RawMessage, bool) {
	x, ok := object(raw)
	if !ok {
		return raw, false
	}
	var files []json.RawMessage
	if json.Unmarshal(x["attachments"], &files) != nil {
		return raw, false
	}
	changed := false
	for i, f := range files {
		a, ok := object(f)
		if !ok {
			continue
		}
		id, _ := str(a["id"])
		next, ok := fn(id)
		if !ok {
			continue
		}
		a["id"], _ = json.Marshal(next)
		if files[i], _ = json.Marshal(a); files[i] != nil {
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	x["attachments"], _ = json.Marshal(files)
	out, err := json.Marshal(x)
	if err != nil {
		return raw, false
	}
	return out, true
}

// moveEventPictures is movePictures for the entries of a chat's event. It waits for the bucket, so it runs before the
// transaction that stores the event.
func moveEventPictures(ctx context.Context, b *dbblobs.Blobs, o Owner, ch string, events []json.RawMessage) []json.RawMessage {
	conv := convOf(ch)
	if !b.Moves() || conv == "" {
		return events
	}
	out := make([]json.RawMessage, len(events))
	for i, raw := range events {
		out[i] = raw
		if len(raw) < pictureMin || !bytes.Contains(raw, []byte("data:image/")) {
			continue
		}
		e, ok := object(raw)
		if !ok {
			continue
		}
		changed := false
		if next, ok := movePictures(ctx, b, o.MachineID, conv, e["entry"]); ok {
			e["entry"], changed = next, true
		}
		var entries []json.RawMessage
		if json.Unmarshal(e["entries"], &entries) == nil {
			moved := false
			for n, x := range entries {
				if next, ok := movePictures(ctx, b, o.MachineID, conv, x); ok {
					entries[n], moved = next, true
				}
			}
			if moved {
				e["entries"], _ = json.Marshal(entries)
				changed = true
			}
		}
		if !changed {
			continue
		}
		if next, err := json.Marshal(e); err == nil {
			out[i] = next
		}
	}
	return out
}

// FillPictures gives the entries of a page their pictures back. One that cannot be read now (the bucket does not
// answer) stays a name in its attachment: the page shows the message and the picture's name, and the next read tries
// again.
func (s *Service) FillPictures(ctx context.Context, machine, conv string, entries []json.RawMessage) []json.RawMessage {
	var b *dbblobs.Blobs
	if s != nil {
		b = s.blobs
	}
	for i, raw := range entries {
		if !bytes.Contains(raw, []byte(pictureRef)) {
			continue
		}
		entries[i], _ = eachPicture(raw, func(id string) (string, bool) {
			blob, head, ok := strings.Cut(strings.TrimPrefix(id, pictureRef), ":")
			if !ok || !strings.HasPrefix(id, pictureRef) || !pictureHead.MatchString(head) {
				return "", false
			}
			data, err := b.Get(ctx, dbblobs.History, machine, conv, blob)
			if err != nil {
				if s != nil && ctx.Err() == nil {
					s.log.Warn("history: a picture not read from the bucket", "machine", machine, "chat", conv, "error", err)
				}
				return "", false
			}
			return head + base64.StdEncoding.EncodeToString(data), true
		})
	}
	return entries
}

// MovePictures moves the pictures the stored messages still hold into the bucket, a message at a time: one pass over
// the entries in the order of their key. What it cannot move stays as it is and readable.
func (s *Service) MovePictures(ctx context.Context) (int, error) {
	type key struct{ machine, conv, entry string }
	var at key
	n := 0
	for {
		rows, err := s.db.Query(ctx, `SELECT machine_id, conv_id, entry_id, CASE WHEN kind = 'user' AND octet_length(body) >= ? THEN 1 ELSE 0 END
			FROM history_entries WHERE (machine_id, conv_id, entry_id) > (?, ?, ?) ORDER BY machine_id, conv_id, entry_id LIMIT 1000`,
			pictureMin, at.machine, at.conv, at.entry)
		if err != nil {
			return n, err
		}
		var big []key
		read := 0
		for rows.Next() {
			var is int
			if err := rows.Scan(&at.machine, &at.conv, &at.entry, &is); err != nil {
				rows.Close()
				return n, err
			}
			read++
			if is == 1 {
				big = append(big, at)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return n, err
		}
		if read == 0 {
			return n, nil
		}
		for _, k := range big {
			var body string
			err := s.db.QueryRow(ctx, `SELECT body FROM history_entries WHERE machine_id = ? AND conv_id = ? AND entry_id = ?`, k.machine, k.conv, k.entry).Scan(&body)
			if err != nil {
				continue // removed meanwhile
			}
			next, ok := movePictures(ctx, s.blobs, k.machine, k.conv, json.RawMessage(body))
			if !ok {
				if s.blobs.Resting() {
					return n, dbblobs.ErrNotMoved
				}
				continue
			}
			// Only the body that was read: the machine may have sent another since.
			res, err := s.db.Exec(ctx, `UPDATE history_entries SET body = ? WHERE machine_id = ? AND conv_id = ? AND entry_id = ? AND body = ?`,
				string(next), k.machine, k.conv, k.entry, body)
			if err != nil {
				return n, err
			}
			if c, _ := res.RowsAffected(); c > 0 {
				n++
			}
			if err := s.blobs.Step(ctx); err != nil {
				return n, err
			}
		}
		if err := s.blobs.Step(ctx); err != nil {
			return n, err
		}
	}
}
