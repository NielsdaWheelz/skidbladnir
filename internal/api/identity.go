package api

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"strings"
)

// NewUUID returns a canonical random generation or action identity.
func NewUUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

// WorkflowID derives a stable uuid-shaped identity for kind from key.
func WorkflowID(kind, key string) string {
	b := sha256.Sum256([]byte("skid workflow " + kind + "\x00" + key))
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ValidUUID accepts the canonical lowercase spelling without imposing a version or variant.
func ValidUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := range len(id) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if id[i] != '-' {
				return false
			}
		} else if !(id[i] >= '0' && id[i] <= '9' || id[i] >= 'a' && id[i] <= 'f') {
			return false
		}
	}
	return true
}

// ValidSHA256 accepts the lowercase hexadecimal spelling of a full digest.
func ValidSHA256(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}
