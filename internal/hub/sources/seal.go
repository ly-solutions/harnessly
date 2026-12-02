package sources

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// The memo of a source is sealed at rest (docs/hub/sources.md, «Тела, трасса, шифрование»): a key of its own per owner,
// derived from the hub's master key, and the source's id bound in, so a memo copied to another row does not open.
const memoInfo = "harnessly-source-memo/v1"

type sealer struct{ master []byte }

func newSealer(master []byte) *sealer {
	if len(master) == 0 {
		return nil
	}
	return &sealer{master: master}
}

// aeadFor is the owner's key for one use (info): the memo's and the webhook spool's are apart.
func (s *sealer) aeadFor(info, owner string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, s.master, []byte(owner), info, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seal is "v1.<nonce>.<sealed>"; "" without a key or a memo: nothing is kept in the clear.
func (s *sealer) seal(owner, source string, memo []byte) string {
	return s.sealWith(memoInfo, owner, source, memo)
}

// sealWith seals data with the owner's key for info, bound to the row's id.
func (s *sealer) sealWith(info, owner, row string, memo []byte) string {
	if s == nil || len(memo) == 0 {
		return ""
	}
	a, err := s.aeadFor(info, owner)
	if err != nil {
		return ""
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	enc := base64.RawURLEncoding
	return "v1." + enc.EncodeToString(nonce) + "." + enc.EncodeToString(a.Seal(nil, nonce, memo, []byte(row)))
}

// open is the memo sealed by seal; nil when it does not open (another key, another row).
func (s *sealer) open(owner, source, sealed string) []byte {
	return s.openWith(memoInfo, owner, source, sealed)
}

// openWith opens what sealWith sealed; nil when it does not open.
func (s *sealer) openWith(info, owner, source, sealed string) []byte {
	if s == nil {
		return nil
	}
	parts := strings.Split(sealed, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return nil
	}
	enc := base64.RawURLEncoding
	nonce, err1 := enc.DecodeString(parts[1])
	ct, err2 := enc.DecodeString(parts[2])
	a, err3 := s.aeadFor(info, owner)
	if err1 != nil || err2 != nil || err3 != nil || len(nonce) != a.NonceSize() {
		return nil
	}
	out, err := a.Open(nil, nonce, ct, []byte(source))
	if err != nil {
		return nil
	}
	return out
}
