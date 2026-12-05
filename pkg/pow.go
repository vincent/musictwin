package pkg

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

// PowDifficulty is the number of leading zero bits required.
// 40 bits ≈ 1 trillion hashes; ~15 minutes on a single modern CPU core.
// Cheap for a human joining once; prohibitive for a bot farm joining thousands.
const PowDifficulty = 40

// PowChallenge is the data a joining instance must hash against.
// challenge = SHA256(instanceURL + joiningURL)
// nonce is incremented until SHA256(challenge + nonce) has PowDifficulty leading zero bits.

// PowSolve finds a nonce satisfying the difficulty for the given challenge string.
// challenge should be SHA256(seedURL + joiningURL) in hex.
// Returns the hex nonce string.
func PowSolve(challenge string) string {
	target := challenge
	var nonce uint64
	for {
		candidate := fmt.Sprintf("%s%d", target, nonce)
		h := sha256.Sum256([]byte(candidate))
		if leadingZeroBits(h[:]) >= PowDifficulty {
			return fmt.Sprintf("%d", nonce)
		}
		nonce++
	}
}

// PowVerify checks that SHA256(challenge + nonce) has at least PowDifficulty leading zero bits.
func PowVerify(challenge, nonce string) bool {
	candidate := challenge + nonce
	h := sha256.Sum256([]byte(candidate))
	return leadingZeroBits(h[:]) >= PowDifficulty
}

// PowChallenge returns the challenge string for a joining instance.
// seedURL is this instance's canonical URL; joiningURL is the peer announcing itself.
func MakePowChallenge(seedURL, joiningURL string) string {
	h := sha256.Sum256([]byte(strings.ToLower(seedURL) + strings.ToLower(joiningURL)))
	return hex.EncodeToString(h[:])
}

// leadingZeroBits counts the number of leading zero bits in b.
func leadingZeroBits(b []byte) int {
	count := 0
	for _, byt := range b {
		if byt == 0 {
			count += 8
			continue
		}
		// count leading zeros in this byte
		for i := 7; i >= 0; i-- {
			if byt&(1<<uint(i)) == 0 {
				count++
			} else {
				return count
			}
		}
		return count
	}
	return count
}

// PowHash returns the hex SHA256 of challenge+nonce (for display/debugging).
func PowHash(challenge, nonce string) string {
	h := sha256.Sum256([]byte(challenge + nonce))
	return hex.EncodeToString(h[:])
}

// powNonceToBytes converts a decimal nonce string to 8 bytes (little-endian).
// Used for compact storage.
func powNonceToBytes(nonce string) ([]byte, error) {
	var n uint64
	_, err := fmt.Sscanf(nonce, "%d", &n)
	if err != nil {
		return nil, err
	}
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, n)
	return b, nil
}
