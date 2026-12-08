package eventbus

import (
	"time"

	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"strings"
)

// The content of an event: the text of a chat message, with what was read from its attachments, which a
// connector hands to the hub for the watchers and the filter of Metis that work from the journal. It lives in a table
// of its own (bus_event_content), sealed at rest with a key of the event's owner, derived from the hub's master key, and
// bound to the event's id, so a copy moved to another row does not open. It lives DefaultContentRetention (14 days) and
// goes at the person's request (DeleteContent) and with the connection that brought it (DeleteConnectionContent). It is
// never in the envelope's JSON, a rule, a fact or a list: only Bus.Content opens it, for the owner's own consumers in the
// hub. Without a master key nothing is kept.

// ContentMax is the longest content a journal keeps, in bytes; a longer one is cut at a rune.
const ContentMax = 24 * 1024

// DefaultContentRetention is how long a content is kept: shorter than the journal's row, which keeps no text.
const DefaultContentRetention = 14 * 24 * time.Hour

const contentInfo = "harnessly-bus-event-content/v1"

// SetContentKey gives the bus the hub's master key; nil keeps no content.
func (b *Bus) SetContentKey(master []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.contentKey = append([]byte(nil), master...)
}

func (b *Bus) contentAEAD(owner string) (cipher.AEAD, bool) {
	b.mu.RLock()
	master := b.contentKey
	b.mu.RUnlock()
	if len(master) == 0 {
		return nil, false
	}
	key, err := hkdf.Key(sha256.New, master, []byte(owner), contentInfo, 32)
	if err != nil {
		return nil, false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, false
	}
	a, err := cipher.NewGCM(block)
	return a, err == nil
}

// sealContent is "v1.<nonce>.<sealed>"; "" without a key or a content.
func (b *Bus) sealContent(owner, id, content string) string {
	if content == "" {
		return ""
	}
	a, ok := b.contentAEAD(owner)
	if !ok {
		return ""
	}
	if len(content) > ContentMax {
		content = strings.ToValidUTF8(content[:ContentMax], "")
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	enc := base64.RawURLEncoding
	return "v1." + enc.EncodeToString(nonce) + "." + enc.EncodeToString(a.Seal(nil, nonce, []byte(content), []byte(id)))
}

func (b *Bus) openContent(owner, id, sealed string) (string, bool) {
	parts := strings.Split(sealed, ".")
	a, ok := b.contentAEAD(owner)
	if !ok || len(parts) != 3 || parts[0] != "v1" {
		return "", false
	}
	enc := base64.RawURLEncoding
	nonce, err1 := enc.DecodeString(parts[1])
	ct, err2 := enc.DecodeString(parts[2])
	if err1 != nil || err2 != nil || len(nonce) != a.NonceSize() {
		return "", false
	}
	plain, err := a.Open(nil, nonce, ct, []byte(id))
	return string(plain), err == nil
}

// keepContent writes the sealed content of the events of one chunk of a batch.
func (b *Bus) keepContent(ctx context.Context, q store.Q, res []Outcome, chunk []int, now time.Time) error {
	keep := b.ContentRetention
	if keep <= 0 {
		keep = DefaultContentRetention
	}
	for _, i := range chunk {
		e := res[i].Event
		sealed := b.sealContent(e.Owner, e.ID, e.Content)
		if sealed == "" {
			continue
		}
		if _, err := q.Exec(ctx, `INSERT INTO bus_event_content (seq, owner_id, event_id, connection, enc, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
			e.Seq, e.Owner, e.ID, e.Connection, sealed, store.Ms(now.Add(keep))); err != nil {
			return err
		}
	}
	return nil
}

// Content is the text of an owner's event by its seq: "" when it has none, was never kept (no key), is past its time
// or does not open.
func (b *Bus) Content(ctx context.Context, owner string, seq int64) (string, error) {
	return b.content(ctx, `seq = ?`, owner, seq)
}

// ContentByID is Content for an event named by its id (the id the events of the hub's consumers carry).
func (b *Bus) ContentByID(ctx context.Context, owner, id string) (string, error) {
	return b.content(ctx, `event_id = ?`, owner, id)
}

func (b *Bus) content(ctx context.Context, where, owner string, key any) (string, error) {
	var id, sealed string
	err := b.db.QueryRow(ctx, `SELECT event_id, enc FROM bus_event_content WHERE owner_id = ? AND expires_at > ? AND `+where,
		owner, store.Ms(b.now()), key).Scan(&id, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	text, _ := b.openContent(owner, id, sealed)
	return text, nil
}

// Contents is Content for several events of one owner: the text by seq, for the events that have one.
func (b *Bus) Contents(ctx context.Context, owner string, seqs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for len(seqs) > 0 {
		chunk := seqs[:min(len(seqs), 200)]
		seqs = seqs[len(chunk):]
		args := []any{owner, store.Ms(b.now())}
		for _, s := range chunk {
			args = append(args, s)
		}
		rows, err := b.db.Query(ctx, `SELECT seq, event_id, enc FROM bus_event_content WHERE owner_id = ? AND expires_at > ? AND seq IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var seq int64
			var id, sealed string
			if err := rows.Scan(&seq, &id, &sealed); err != nil {
				rows.Close()
				return out, err
			}
			if text, ok := b.openContent(owner, id, sealed); ok && text != "" {
				out[seq] = text
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return out, err
		}
		rows.Close()
	}
	return out, nil
}

// DeleteContent drops the contents of an owner: all of them, or the ones before a time (zero: all). The envelopes stay.
func (b *Bus) DeleteContent(ctx context.Context, owner string, before time.Time) (int64, error) {
	q, args := `DELETE FROM bus_event_content WHERE owner_id = ?`, []any{owner}
	if !before.IsZero() {
		q += ` AND expires_at < ?`
		args = append(args, store.Ms(before.Add(b.contentKeep())))
	}
	res, err := b.db.Exec(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteConnectionContent drops the contents of the events a connection brought, when the connection is removed.
func (b *Bus) DeleteConnectionContent(ctx context.Context, owner, connection string) (int64, error) {
	if connection == "" {
		return 0, nil
	}
	res, err := b.db.Exec(ctx, `DELETE FROM bus_event_content WHERE owner_id = ? AND connection = ?`, owner, connection)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (b *Bus) contentKeep() time.Duration {
	if b.ContentRetention > 0 {
		return b.ContentRetention
	}
	return DefaultContentRetention
}
