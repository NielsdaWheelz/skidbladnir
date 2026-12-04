package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
)

// The review cursor walks toward older items. Each record ends in its length,
// so delivery can walk the spool backwards without an in-memory offset table.
type transcriptSpool struct {
	file    *os.File
	end     int64
	size    int64
	partial bool
}

func openTranscriptFile(pattern string) (*os.File, error) {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, err
	}
	// Its open descriptor is the only reference, even if the process dies.
	if err := os.Remove(file.Name()); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (s *transcriptSpool) add(text string, continues bool) error {
	if !continues && s.end != 0 {
		if err := s.appendRecord("\n\n"); err != nil {
			return err
		}
	}
	return s.appendRecord(text)
}

func (s *transcriptSpool) appendRecord(text string) error {
	if _, err := s.file.WriteString(text); err != nil {
		return err
	}
	var length [4]byte
	binary.LittleEndian.PutUint32(length[:], uint32(len(text)))
	if _, err := s.file.Write(length[:]); err != nil {
		return err
	}
	s.end += int64(len(text)) + int64(len(length))
	s.size += int64(len(text))
	return nil
}

func (s *transcriptSpool) gap(reason string) error {
	s.partial = true
	return s.add("[transcript unavailable: "+reason+"]", false)
}

func (s *transcriptSpool) stream(ctx context.Context, dst io.Writer) error {
	var trailer [4]byte
	buffer := make([]byte, 64<<10)
	for end := s.end; end > 0; {
		end -= int64(len(trailer))
		if _, err := s.file.ReadAt(trailer[:], end); err != nil {
			return err
		}
		size := int64(binary.LittleEndian.Uint32(trailer[:]))
		end -= size
		for offset, left := end, size; left > 0; {
			if err := ctx.Err(); err != nil {
				return err
			}
			part := buffer[:min(int64(len(buffer)), left)]
			if _, err := s.file.ReadAt(part, offset); err != nil {
				return err
			}
			n, err := dst.Write(part)
			if err != nil {
				return err
			}
			if n != len(part) {
				return io.ErrShortWrite
			}
			offset += int64(len(part))
			left -= int64(len(part))
		}
	}
	return nil
}

// Track exact cursor cycles and disjoint repeated item identities even after
// the source has evicted its cursor cache. Keep bucket heads in memory. Each
// indexed digest adds one fixed-size record to the request's unlinked file.
type transcriptIndex struct {
	file *os.File
	head [1 << 16]int64
	end  int64
}

func (s *transcriptIndex) seen(key []byte) (bool, error) {
	digest := sha256.Sum256(key)
	bucket := binary.LittleEndian.Uint16(digest[:2])
	var record [sha256.Size + 8]byte
	for pos := s.head[bucket]; pos != 0; pos = int64(binary.LittleEndian.Uint64(record[sha256.Size:])) {
		if _, err := s.file.ReadAt(record[:], pos-1); err != nil {
			return false, err
		}
		if digest == [sha256.Size]byte(record[:sha256.Size]) {
			return true, nil
		}
	}
	copy(record[:], digest[:])
	binary.LittleEndian.PutUint64(record[sha256.Size:], uint64(s.head[bucket]))
	if _, err := s.file.WriteAt(record[:], s.end); err != nil {
		return false, err
	}
	s.head[bucket] = s.end + 1
	s.end += int64(len(record))
	return false, nil
}
