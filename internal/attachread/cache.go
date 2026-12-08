package attachread

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The cache keeps what was read, encrypted and apart for each owner: a folder named by a keyed hash of the owner, a
// key of its own derived from a master key that never leaves the machine (<dir>/master.key, 0600), files named by the
// hash of the file (a result is shared by the same file sent twice) or by a keyed hash of the item's key (what a reader
// of a chat looks up). Nobody's result is readable with another's key; a file of the cache says nothing of what it
// holds. Entries older than cacheTTL are removed.
type cache struct {
	dir string
	now func() time.Time

	mu     sync.Mutex
	master []byte
	pruned bool
}

const cacheTTL = 14 * 24 * time.Hour

func newCache(dir string, now func() time.Time) *cache { return &cache{dir: dir, now: now} }

func (c *cache) masterKey() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.master != nil {
		return c.master, nil
	}
	if c.dir == "" {
		return nil, errors.New("no folder for the cache")
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(c.dir, "master.key")
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		c.master = b
		return b, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return nil, err
	}
	c.master = b
	return b, nil
}

func mac(key []byte, parts ...string) []byte {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return h.Sum(nil)
}

// slot gives the owner's folder, the owner's key and the file's name for a purpose and a name.
func (c *cache) slot(owner, purpose, name string) (path string, key []byte, err error) {
	m, err := c.masterKey()
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(c.dir, hex.EncodeToString(mac(m, "dir", owner))[:24])
	file := hex.EncodeToString(mac(m, "file", owner, purpose, name))[:40]
	return filepath.Join(dir, file), mac(m, "key", owner), nil
}

func seal(key, plain []byte) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, plain, nil), nil
}

func open(key, sealed []byte) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	if len(sealed) < g.NonceSize() {
		return nil, errors.New("short")
	}
	return g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], nil)
}

func (c *cache) get(owner, purpose, name string) (Result, bool) {
	path, key, err := c.slot(owner, purpose, name)
	if err != nil {
		return Result{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Result{}, false
	}
	plain, err := open(key, raw)
	if err != nil {
		return Result{}, false
	}
	var r Result
	if json.Unmarshal(plain, &r) != nil {
		return Result{}, false
	}
	return r, true
}

func (c *cache) put(owner, purpose, name string, r Result) {
	path, key, err := c.slot(owner, purpose, name)
	if err != nil {
		return
	}
	plain, _ := json.Marshal(r)
	sealed, err := seal(key, plain)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, sealed, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
	c.prune()
}

func (c *cache) getHash(owner, hash string) (Result, bool) { return c.get(owner, "h", hash) }
func (c *cache) putHash(owner, hash string, r Result)      { c.put(owner, "h", hash, r) }
func (c *cache) getKey(owner, key string) (Result, bool)   { return c.get(owner, "k", key) }
func (c *cache) putKey(owner, key string, r Result)        { c.put(owner, "k", key, r) }

// prune removes the entries nobody asked for in cacheTTL, once in a run.
func (c *cache) prune() {
	c.mu.Lock()
	if c.pruned {
		c.mu.Unlock()
		return
	}
	c.pruned = true
	c.mu.Unlock()
	old := c.now().Add(-cacheTTL)
	go func() {
		_ = filepath.WalkDir(c.dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() == "master.key" || filepath.Ext(d.Name()) == ".json" {
				return nil
			}
			if info, err := d.Info(); err == nil && info.ModTime().Before(old) {
				_ = os.Remove(p)
			}
			return nil
		})
	}()
}
