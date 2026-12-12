package review

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

func decodeSealedPage(offset, length int, page string) ([]byte, error) {
	data, err := base64.StdEncoding.Strict().DecodeString(page)
	if err != nil || base64.StdEncoding.EncodeToString(data) != page ||
		offset < 0 || offset%api.ReviewPageSize != 0 || offset >= length ||
		len(data) != min(api.ReviewPageSize, length-offset) {
		return nil, ErrInvalid
	}
	return data, nil
}

// stageSealedPage runs under the spool owner's lock. The caller persists its
// manifest before writing the first page and marks it sealed after success.
func stageSealedPage(path string, offset, length int, digest string, data []byte, sealed bool) (out api.ReviewContextProgress, err error) {
	flags := os.O_RDONLY
	if !sealed {
		flags = os.O_RDWR | os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return out, err
	}
	if info.Size() > int64(length) || sealed && info.Size() != int64(length) {
		return out, ErrStale
	}
	next := int(info.Size())
	if !sealed && next != length {
		next -= next % api.ReviewPageSize
		if int64(next) != info.Size() {
			if err := file.Truncate(int64(next)); err != nil {
				return out, err
			}
		}
	}
	switch {
	case offset > next:
		return out, ErrStale
	case offset < next:
		prior := make([]byte, len(data))
		if _, err := file.ReadAt(prior, int64(offset)); err != nil {
			return out, err
		}
		if !bytes.Equal(data, prior) {
			return out, ErrStale
		}
	default:
		if _, err := file.WriteAt(data, int64(offset)); err != nil {
			return out, err
		}
		next += len(data)
	}
	if sealed {
		return api.ReviewContextProgress{NextOffset: next, Sealed: true}, nil
	}
	if err := file.Sync(); err != nil {
		return out, err
	}
	if next == length {
		if err := privatefile.Sync(path); err != nil {
			return out, err
		}
		reopened, err := privatefile.Open(path)
		if err != nil {
			return out, err
		}
		hash := sha256.New()
		n, err := io.Copy(hash, reopened)
		if err = errors.Join(err, reopened.Close()); err != nil {
			return out, err
		}
		if n != int64(length) || hex.EncodeToString(hash.Sum(nil)) != digest {
			if err := errors.Join(file.Truncate(0), file.Sync()); err != nil {
				return out, err
			}
			return out, ErrContextChecksum
		}
	}
	return api.ReviewContextProgress{NextOffset: next, Sealed: next == length}, nil
}
