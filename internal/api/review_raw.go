package api

import (
	"crypto/sha256"
	"encoding/hex"
)

// ReviewRawPage contains one page of an exact provider frame, never projected text.
type ReviewRawPage struct {
	Status string `json:"status"`
	Length int    `json:"length,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

func (p ReviewRawPage) Matches(offset int, detail ReviewItemDetail) bool {
	if p.Offset != offset || offset < 0 || offset%ReviewPageSize != 0 {
		return false
	}
	switch p.Status {
	case "unavailable":
		return offset == 0 && p.SHA256 == "" && p.Length == 0 && len(p.Data) == 0
	case "present":
		if offset >= p.Length || p.Length > 16<<20 || p.SHA256 != detail.Revision || !ValidSHA256(p.SHA256) ||
			len(p.Data) != min(ReviewPageSize, p.Length-offset) {
			return false
		}
		if len(p.Data) == p.Length {
			sum := sha256.Sum256(p.Data)
			return hex.EncodeToString(sum[:]) == p.SHA256
		}
		return true
	}
	return false
}
