// Package keymaterial derives deployment keys from the Hub's random shared secret.
// The v1 labels and byte encoding must stay stable across rolling upgrades.
package keymaterial

import (
	"crypto/sha256"
	"errors"
)

// Master derives the key for existing encrypted Hub data.
func Master(secret string) ([]byte, error) { return derive("harnessly-hub/secret-key/v1\x00", secret) }

// AppSeed derives the Ed25519 seed shared by the Hub replicas.
func AppSeed(secret string) ([]byte, error) { return derive("harnessly-hub/app-token/v1\x00", secret) }

func derive(label, secret string) ([]byte, error) {
	// Config requires a random deployment key, never a user's password.
	if len(secret) < 32 {
		return nil, errors.New("HUB_SECRET_KEY must contain at least 32 bytes")
	}
	h := sha256.New()
	h.Write([]byte(label))
	material := []byte(secret)
	defer clear(material)
	h.Write(material)
	return h.Sum(nil), nil
}
