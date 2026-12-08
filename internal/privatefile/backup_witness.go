package privatefile

import (
	"errors"
	"os"
)

// SpendBackupWitness seals the invalidation before an authority can grant
// a later write. Missing or previously spent evidence cannot attest continuity.
func SpendBackupWitness(path string) error {
	b, err := Read(path, 128)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if string(b) == "spent" {
		return nil
	}
	return WriteAuthority(path, []byte("spent"))
}
