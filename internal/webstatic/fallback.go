package webstatic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// maxFallbackAssetBytes caps how much of one object Fallback will buffer in memory.
	maxFallbackAssetBytes = 32 << 20
	// maxFallbackEntries caps the in-memory cache of objects fetched from the shared store.
	maxFallbackEntries = 128
	// fallbackReadTimeout bounds how long a single request waits on the shared store.
	fallbackReadTimeout = 5 * time.Second
	// publishConcurrency limits parallel uploads on pod start.
	publishConcurrency = 6
)

// BlobStore is the subset of sites.Blobs used to share hashed build assets across replicas during rolling updates.
type BlobStore interface {
	Has(ctx context.Context, hash string) (bool, error)
	Put(ctx context.Context, hash string, r io.Reader, size int64) error
	Open(ctx context.Context, hash string) (io.ReadCloser, int64, error)
}

type fallbackEntry struct {
	raw  []byte
	gz   []byte
	etag string
	ct   string
	comp bool
}

// Fallback publishes hashed build assets to a shared store (such as S3) and serves assets missing from a replica's
// local embed.FS during a rolling update.
type Fallback struct {
	store BlobStore

	mu    sync.Mutex
	cache map[string]*fallbackEntry
}

// NewFallback wraps store; nil store returns nil.
func NewFallback(store BlobStore) *Fallback {
	if store == nil {
		return nil
	}
	return &Fallback{store: store}
}

// AssetKey returns the sha256 key under which scope/name is stored in BlobStore.
func AssetKey(scope, name string) string {
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	sum := sha256.Sum256([]byte(scope + "/" + clean))
	return hex.EncodeToString(sum[:])
}

// Publish uploads every regular file under assets/ in fsys to the shared store under scope. A manifest marker lets
// additional replicas of the same build finish in a single Has check.
func (f *Fallback) Publish(ctx context.Context, scope string, fsys fs.FS) error {
	if f == nil || f.store == nil || fsys == nil {
		return nil
	}
	type item struct {
		name string
		size int64
	}
	var items []item
	err := fs.WalkDir(fsys, "assets", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		items = append(items, item{name: p, size: info.Size()})
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })

	mh := sha256.New()
	for _, it := range items {
		_, _ = fmt.Fprintf(mh, "%s:%d\n", it.name, it.size)
	}
	manifestDigest := hex.EncodeToString(mh.Sum(nil))
	manifestKey := AssetKey(scope, "_manifest/"+manifestDigest)
	if ok, err := f.store.Has(ctx, manifestKey); err == nil && ok {
		return nil
	}

	jobs := make(chan item)
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	recordErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		errMu.Unlock()
	}

	workers := publishConcurrency
	if len(items) < workers {
		workers = len(items)
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if ctx.Err() != nil {
					recordErr(ctx.Err())
					return
				}
				key := AssetKey(scope, it.name)
				if ok, err := f.store.Has(ctx, key); err == nil && ok {
					continue
				}
				raw, err := fs.ReadFile(fsys, it.name)
				if err != nil {
					recordErr(err)
					continue
				}
				if err := f.store.Put(ctx, key, bytes.NewReader(raw), int64(len(raw))); err != nil {
					recordErr(err)
				}
			}
		}()
	}

	for _, it := range items {
		select {
		case <-ctx.Done():
			recordErr(ctx.Err())
		case jobs <- it:
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return f.store.Put(ctx, manifestKey, bytes.NewReader([]byte(manifestDigest)), int64(len(manifestDigest)))
}

// Serve serves a hashed asset from the shared store when it is not present in the local build. Only paths under
// assets/ are eligible; false means the caller should answer 404.
func (f *Fallback) Serve(w http.ResponseWriter, r *http.Request, scope, name string) bool {
	if f == nil || f.store == nil {
		return false
	}
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	if !strings.HasPrefix(clean, "assets/") || clean == "assets/" {
		return false
	}
	entry := f.getCached(scope, clean)
	if entry == nil {
		var ok bool
		entry, ok = f.fetch(r.Context(), scope, clean)
		if !ok {
			return false
		}
	}

	h := w.Header()
	h.Set("Content-Type", entry.ct)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	if entry.comp && len(entry.raw) >= MinBytes {
		h.Add("Vary", "Accept-Encoding")
	}
	body, tag := entry.raw, entry.etag
	if entry.gz != nil && r.Header.Get("Range") == "" && AcceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		body, tag = entry.gz, strings.TrimSuffix(entry.etag, `"`)+`-gz"`
		h.Set("Content-Length", strconv.Itoa(len(body)))
	}
	h.Set("ETag", tag)
	http.ServeContent(w, r, clean, time.Time{}, bytes.NewReader(body))
	return true
}

func (f *Fallback) getCached(scope, clean string) *fallbackEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		return nil
	}
	return f.cache[scope+"/"+clean]
}

func (f *Fallback) fetch(parent context.Context, scope, clean string) (*fallbackEntry, bool) {
	ctx, cancel := context.WithTimeout(parent, fallbackReadTimeout)
	defer cancel()
	rc, size, err := f.store.Open(ctx, AssetKey(scope, clean))
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	if size > maxFallbackAssetBytes {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(rc, maxFallbackAssetBytes+1))
	if err != nil || len(raw) > maxFallbackAssetBytes {
		return nil, false
	}
	ext := path.Ext(clean)
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = http.DetectContentType(raw)
	}
	sum := sha256.Sum256(raw)
	entry := &fallbackEntry{
		raw:  raw,
		etag: `"` + hex.EncodeToString(sum[:12]) + `"`,
		ct:   ct,
		comp: compressible[ext],
	}
	if entry.comp && len(raw) >= MinBytes {
		if z := Gzip(raw); len(z) < len(raw) {
			entry.gz = z
		}
	}

	f.mu.Lock()
	if f.cache == nil || len(f.cache) >= maxFallbackEntries {
		f.cache = map[string]*fallbackEntry{}
	}
	f.cache[scope+"/"+clean] = entry
	f.mu.Unlock()
	return entry, true
}
