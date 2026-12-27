// Package settings keeps the runtime's settings files as the previous runtime did: the person's preferences in the
// config file (with the pair's secret and the automation token beside them), keyboard shortcuts, quick prompts, sidebar
// items and each workspace's sent messages. Same files, same bytes, same locks: this package is the one writer of
// these files in the process.
package settings

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// Store is the settings files of one data folder.
type Store struct {
	DataDir    string
	ConfigFile string
	Now        func() time.Time
	// RandomBytes are n random bytes (crypto/rand when nil).
	RandomBytes func(n int) []byte

	config  sync.Mutex // the config lock: every read-change-write of the config file
	written string     // what this process last wrote to the config (without updatedAt): the same again is not written
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) random(n int) []byte {
	if s.RandomBytes != nil {
		return s.RandomBytes(n)
	}
	return cryptoRandom(n)
}

func cryptoRandom(n int) []byte {
	b := make([]byte, n)
	_, _ = io.ReadFull(rand.Reader, b)
	return b
}

// isoNow is new Date().toISOString().
func (s *Store) isoNow() string {
	iso, _ := jscompat.ISOString(float64(s.now().UnixMilli()))
	return iso
}

// Secret is 32 random bytes in hex, as the previous runtime made its secrets.
func (s *Store) Secret() string { return hex.EncodeToString(s.random(32)) }

// HashPassword is a stored password for plain, salted from the store's randomness.
func (s *Store) HashPassword(plain string) string { return hashPassword(plain, s.random(scryptSalt)) }

// readJSON is a file read as UTF-8 and parsed as JSON.parse would; ok is false when it is missing or does not parse.
func readJSON(file string) (any, bool) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	v, err := jsvalue.Parse([]byte(jscompat.DecodeUTF8(raw)))
	if err != nil {
		return nil, false
	}
	return v, true
}

// Spread copies what {...v} copies of a JSON value onto o: an object's keys, an array's or a string's elements under
// their indices; nothing of a number, a boolean or null.
func Spread(o *jsvalue.Object, v any) {
	switch x := v.(type) {
	case *jsvalue.Object:
		o.Assign(x)
	case []any:
		for i, e := range x {
			o.Set(itoa(i), e)
		}
	case string:
		for i, u := range utf16.Encode([]rune(x)) {
			o.Set(itoa(i), string(utf16.Decode([]uint16{u})))
		}
	}
}

func itoa(i int) string { return jscompat.Number(float64(i)) }

// writeAtomic writes beside the file under a fixed temporary name and renames it over, as the config and the message
// history were written.
func writeAtomic(file string, data []byte, mode os.FileMode) error {
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
