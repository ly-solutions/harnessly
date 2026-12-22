// Package dbblobs keeps the big binary values of the hub's database in the hub's bucket (docs/hub/db-blobs.md): the
// pictures of the chats' messages and the audio of the dictation recordings, which inline in Postgres are most of its
// size and are written to its log again with every change of their row.
//
// A value is moved only when the operator said so (HUB_DB_BLOBS=s3), and only after the object was read back and
// compared. One that is already in the bucket is read whatever the setting says, so replicas of one release may run
// with different settings while a deployment rolls. Without a bucket the package does nothing: every value stays in
// its row, as it always was.
package dbblobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/sites"
)

// The kinds of values: what scope and item of a row name.
const (
	History = "history" // scope the machine, item the chat
	Voice   = "voice"   // scope the person, item the take
)

const (
	// MaxSize is the largest value kept in the bucket.
	MaxSize = 32 << 20
	// callTimeout bounds one request to the bucket.
	callTimeout = 10 * time.Second
	// breather is how long nothing is sent to a bucket that failed: values stay in their rows meanwhile.
	breather = time.Minute
	// orphanKept is how long an object is kept after the chat or the take it belongs to is gone.
	orphanKept = 24 * time.Hour
)

var (
	// ErrGone: there is no such value in this chat or take.
	ErrGone = errors.New("dbblobs: no such value")
	// ErrNotMoved: the value stays in its row (moving is off, the bucket is not answering).
	ErrNotMoved = errors.New("dbblobs: not moved")
)

// Blobs is the bucket's part of the database. A nil *Blobs moves nothing and holds nothing.
type Blobs struct {
	db     *store.DB
	bucket sites.Blobs
	move   bool
	log    *slog.Logger
	now    func() time.Time
	pause  time.Duration // between two steps of a background pass

	mu    sync.Mutex
	quiet time.Time // nothing is sent to the bucket before then
}

// FromConfig is the hub's bucket for these values: the hub's own (HUB_STORAGE=s3), else the store's; nil when it has none.
func FromConfig(cfg *config.Config, db *store.DB, log *slog.Logger, now func() time.Time) (*Blobs, error) {
	s3, prefix := cfg.S3, cfg.S3.Prefix+"db-blobs/"
	if !cfg.StorageS3() || s3.Endpoint == "" {
		// beside the store's own <prefix>/rooms/, so the store never takes the objects for its garbage
		if s3, prefix = cfg.Store.S3, "db-blobs/"; strings.Trim(s3.Prefix, "/") != "" {
			prefix = strings.Trim(s3.Prefix, "/") + "/db-blobs/"
		}
	}
	if s3.Endpoint == "" {
		return nil, nil
	}
	bucket, err := sites.NewS3Blobs(sites.S3Config{Endpoint: s3.Endpoint, Region: s3.Region, Bucket: s3.Bucket, Prefix: prefix,
		AccessKey: s3.AccessKey, SecretKey: s3.SecretKey})
	if err != nil {
		return nil, err
	}
	return New(db, bucket, cfg.DBBlobs, log, now), nil
}

// New is the values of db in bucket; move says whether new values and those in the rows go there.
func New(db *store.DB, bucket sites.Blobs, move bool, log *slog.Logger, now func() time.Time) *Blobs {
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	return &Blobs{db: db, bucket: bucket, move: move, log: log, now: now, pause: 200 * time.Millisecond}
}

// Moves says whether values go to the bucket.
func (b *Blobs) Moves() bool { return b != nil && b.move }

// Put keeps a value of a chat or a take in the bucket and gives its id there; the same value of the same place has one
// id however often it comes. With ErrNotMoved, or any other error, the caller keeps the value where it is. It must not
// be called inside a transaction: it waits for the network.
func (b *Blobs) Put(ctx context.Context, kind, scope, item string, data []byte) (string, error) {
	if !b.Moves() || len(data) == 0 || len(data) > MaxSize {
		return "", ErrNotMoved
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	var id string
	var orphan sql.NullInt64
	err := b.db.QueryRow(ctx, `SELECT id, orphan_since FROM db_blobs WHERE kind = ? AND scope = ? AND item = ? AND sha256 = ? ORDER BY orphan_since IS NOT NULL, id LIMIT 1`,
		kind, scope, item, sha).Scan(&id, &orphan)
	switch {
	case err == nil && !orphan.Valid:
		return id, nil
	case err == nil:
		// The place was gone and is back. Sweep deletes a row only while it is marked, so either the mark goes first
		// and the object stays, or the row is gone already and the value is put again under an id of its own.
		res, err := b.db.Exec(ctx, `UPDATE db_blobs SET orphan_since = NULL WHERE id = ?`, id)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return id, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	if b.Resting() {
		return "", ErrNotMoved
	}
	if id, err = newID(); err != nil {
		return "", err
	}
	if err := b.send(ctx, id, data); err != nil {
		if ctx.Err() == nil {
			b.rest()
			b.log.Warn("db blobs: the bucket took nothing, the value stays in the database", "kind", kind, "size", len(data), "error", err)
		}
		return "", fmt.Errorf("%w: %w", ErrNotMoved, err)
	}
	// The row comes after the object: a row without its object would lose the value the next time it is sent.
	_, err = b.db.Exec(ctx, `INSERT INTO db_blobs (id, kind, scope, item, sha256, size, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, kind, scope, item, sha, len(data), store.Ms(b.now()))
	return id, err
}

// send puts an object and reads it back: what follows removes the only other copy.
func (b *Blobs) send(ctx context.Context, id string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := b.bucket.Put(ctx, id, bytes.NewReader(data), int64(len(data))); err != nil {
		return err
	}
	got, err := b.fetch(ctx, id)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if !bytes.Equal(got, data) {
		return errors.New("read back: other bytes")
	}
	return nil
}

func (b *Blobs) fetch(ctx context.Context, id string) ([]byte, error) {
	r, _, err := b.bucket.Open(ctx, id)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, MaxSize+1))
}

// Get reads a value of this chat or take. An id that belongs to another place is ErrGone: a body names an id, and a
// body comes from a machine.
func (b *Blobs) Get(ctx context.Context, kind, scope, item, id string) ([]byte, error) {
	if b == nil {
		return nil, errors.New("dbblobs: the value is in the hub's bucket, and this hub has none configured")
	}
	var one int
	if err := b.db.QueryRow(ctx, `SELECT 1 FROM db_blobs WHERE id = ? AND kind = ? AND scope = ? AND item = ?`, id, kind, scope, item).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrGone
		}
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	data, err := b.fetch(ctx, id)
	if errors.Is(err, sites.ErrBlobNotFound) {
		return nil, ErrGone
	}
	return data, err
}

// Resting says that the bucket failed a moment ago and nothing is sent to it: a pass stops and goes on later.
func (b *Blobs) Resting() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.now().Before(b.quiet)
}

func (b *Blobs) rest() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.quiet = b.now().Add(breather)
}

// newID is a random name in the form sites.Blobs takes. It is not the hash of the value, so an object is never shared:
// removing one with its chat takes nothing from another, and an id that is gone is never used again.
func newID() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
