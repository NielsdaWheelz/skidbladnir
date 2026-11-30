package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
)

const bearerBytes = 32

var bearerEncoding = base64.RawURLEncoding.Strict()

type Credential struct{ raw [bearerBytes]byte }

func (c Credential) CanonicalBearer() string { return bearerEncoding.EncodeToString(c.raw[:]) }
func (c Credential) Equal(other Credential) bool {
	return subtle.ConstantTimeCompare(c.raw[:], other.raw[:]) == 1
}

// NewCredential mints one device credential without publishing it to a file.
func NewCredential() (Credential, error) {
	var credential Credential
	_, err := rand.Read(credential.raw[:])
	return credential, err
}

func ParseCredential(value string) (Credential, error) {
	var c Credential
	b, e := bearerEncoding.DecodeString(value)
	if e != nil || len(b) != bearerBytes {
		return c, errors.New("credential is invalid")
	}
	copy(c.raw[:], b)
	return c, nil
}

// Verifier is sha256 of the random bearer bytes, shared without the credential.
func (c Credential) Verifier() string {
	sum := sha256.Sum256(c.raw[:])
	return bearerEncoding.EncodeToString(sum[:])
}
func ValidVerifier(value string) bool {
	b, e := bearerEncoding.DecodeString(value)
	return e == nil && len(b) == sha256.Size
}
func EqualVerifiers(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
