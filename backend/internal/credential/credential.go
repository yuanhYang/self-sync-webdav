// Package credential generates the random passwords handed to users.
//
// Both the administrator path and the self-service path issue DAV credentials.
// Keeping generation here means the alphabet, the length and the bcrypt cost are
// decided once, so a credential issued to a user is exactly as strong regardless
// of which endpoint produced it.
package credential

import (
	"crypto/rand"

	"golang.org/x/crypto/bcrypt"
)

// passwordBytes is the number of characters in a generated password. Each
// character carries log2(31) ≈ 4.95 bits, so 16 characters is about 79 bits —
// far beyond guessing, and short enough to paste into Zotero's field.
const passwordBytes = 16

// alphabet excludes I, L, O and 0/1 so a password read aloud or retyped by hand
// cannot be confused.
const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// Generate returns a new plaintext password and its bcrypt hash.
//
// The plaintext is returned to the caller exactly once, for a single response.
// The hash is what may be stored; the plaintext must not be logged or persisted.
func Generate() (plaintext, hash string, err error) {
	raw := make([]byte, passwordBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	// Map each byte into the reduced alphabet. The slight modulo bias is
	// irrelevant here: the alphabet size does not divide 256, but the resulting skew is far
	// smaller than the margin any brute-force attack would need.
	out := make([]byte, passwordBytes)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	plaintext = string(out)
	encoded, err := bcrypt.GenerateFromPassword([]byte(plaintext), bcrypt.DefaultCost)
	if err != nil {
		return "", "", err
	}
	return plaintext, string(encoded), nil
}

// Hash produces a bcrypt hash for a caller-supplied password.
func Hash(password string) (string, error) {
	encoded, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
