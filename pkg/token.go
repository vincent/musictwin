package pkg

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// tokenBytes is the length of the raw random token before hex-encoding.
const tokenBytes = 32 // 256 bits → 64-char hex string

// generateToken creates a cryptographically random claim token.
// Returns the plaintext token (shown to the user once) and its SHA-256 hash
// (stored in the DB).
func generateToken() (plaintext, hash string, err error) {
	raw := make([]byte, tokenBytes)
	if _, err = rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate token: %w", err)
	}
	plaintext = hex.EncodeToString(raw)
	h := sha256.Sum256(raw)
	hash = hex.EncodeToString(h[:])
	return plaintext, hash, nil
}

// listenKey derives the federation key for a (mbid, bucket) pair.
// raw should be "mbid:bucket_string", e.g. "b10bbbfc-cf9e-42e0-be17-e2c3e1d2600d:2026-12-06".
func listenKey(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// hashToken returns the SHA-256 hash of a plaintext hex token submitted by a client.
// Returns an error if the token is not valid hex of the right length.
func hashToken(plaintext string) (string, error) {
	raw, err := hex.DecodeString(plaintext)
	if err != nil || len(raw) != tokenBytes {
		return "", fmt.Errorf("invalid token format")
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}
