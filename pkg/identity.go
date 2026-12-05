package pkg

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Identity holds this instance's Ed25519 keypair.
// Generated once on first start, persisted in the DB.
type Identity struct {
	PublicKey  ed25519.PublicKey
	PrivateKey ed25519.PrivateKey
}

// Fingerprint returns a stable hex string derived from the public key.
func (id *Identity) Fingerprint() string {
	h := sha256.Sum256(id.PublicKey)
	return hex.EncodeToString(h[:16]) // 32-char hex
}

// Sign signs msg and returns the signature.
func (id *Identity) Sign(msg []byte) []byte {
	return ed25519.Sign(id.PrivateKey, msg)
}

// Verify checks a signature against a public key.
func Verify(pubKey ed25519.PublicKey, msg, sig []byte) bool {
	return ed25519.Verify(pubKey, msg, sig)
}

// GenerateIdentity creates a fresh Ed25519 keypair.
func GenerateIdentity() (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate identity: %w", err)
	}
	return &Identity{PublicKey: pub, PrivateKey: priv}, nil
}

// LoadOrCreateIdentity loads the keypair from the store, or generates and saves one.
func LoadOrCreateIdentity(store *Store) (*Identity, error) {
	pub, priv, err := store.GetIdentity()
	if err == nil {
		return &Identity{PublicKey: pub, PrivateKey: priv}, nil
	}
	id, err := GenerateIdentity()
	if err != nil {
		return nil, err
	}
	if err := store.SaveIdentity(id.PublicKey, id.PrivateKey); err != nil {
		return nil, fmt.Errorf("save identity: %w", err)
	}
	return id, nil
}

// SignedEnvelope is a JSON-serialisable signed payload.
type SignedEnvelope struct {
	Payload   json.RawMessage `json:"payload"`
	PublicKey string          `json:"public_key"` // hex
	Signature string          `json:"signature"`  // hex
}

// Seal signs payload bytes and wraps them in a SignedEnvelope.
func (id *Identity) Seal(payload []byte) SignedEnvelope {
	sig := id.Sign(payload)
	return SignedEnvelope{
		Payload:   json.RawMessage(payload),
		PublicKey: hex.EncodeToString(id.PublicKey),
		Signature: hex.EncodeToString(sig),
	}
}

// Open verifies a SignedEnvelope and returns the raw payload.
func (e SignedEnvelope) Open() ([]byte, error) {
	pubBytes, err := hex.DecodeString(e.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("envelope: bad public key: %w", err)
	}
	sigBytes, err := hex.DecodeString(e.Signature)
	if err != nil {
		return nil, fmt.Errorf("envelope: bad signature: %w", err)
	}
	if !Verify(ed25519.PublicKey(pubBytes), e.Payload, sigBytes) {
		return nil, fmt.Errorf("envelope: invalid signature")
	}
	return e.Payload, nil
}
