package review

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// The gateway authorizes the source offer. Recheck its durable disposition under
// the same store lock as every source page and bind.
func (d *document) requireOpenQuestionUpload(action, group string, target api.ReviewTarget) error {
	q, err := d.questionWinner(group, action, target)
	if err == nil && q.ActionID != "" {
		return ErrStale
	}
	return err
}

func (s *Store) checkQuestionUpload(action, group string, target api.ReviewTarget) error {
	d, err := s.load()
	if err != nil {
		return err
	}
	return d.requireOpenQuestionUpload(action, group, target)
}

func (s *Store) stagedQuestionDir(action, group string, source api.ReviewTarget, epoch string, parts []api.ReviewAttachment) (string, error) {
	if !api.ValidUUID(action) || !api.ValidUUID(group) || !api.ValidUUID(epoch) ||
		!validTarget(source) || source.Session.Machine != s.machine || source.Foreground.Provider != "Codex" ||
		!api.ValidUUID(source.Thread) || !api.ValidSHA256(source.Account) {
		return "", ErrInvalid
	}
	if err := ValidateAttachments(source.Foreground.Provider, parts); err != nil {
		return "", err
	}
	return filepath.Join(s.attachmentRoot(), messageQuestionSpool, action), nil
}

// VerifyStagedMessageQuestion proves the complete caller selection before the
// gateway can wake a writer. Even a surviving manifest cannot stand in for bytes.
func (s *Store) VerifyStagedMessageQuestion(action, group string, target api.ReviewTarget, epoch string, parts []api.ReviewAttachment) error {
	dir, err := s.stagedQuestionDir(action, group, target, epoch, parts)
	if err != nil {
		return err
	}
	return s.read(func(d *document) error {
		if err := d.requireOpenQuestionUpload(action, group, target); err != nil {
			return err
		}
		if err := verifyAttachmentManifests(dir, target, epoch, messageQuestionFile(group), parts); err != nil {
			return err
		}
		if err := verifyQuestionBytes(dir, parts); err != nil || len(parts) == 0 {
			return err
		}
		// Sweep uses the action directory's mtime. Renew it while still
		// holding the lock so the cold writer can reopen and bind these parts.
		now := time.Now()
		return os.Chtimes(dir, now, now)
	})
}

func verifyQuestionBytes(dir string, parts []api.ReviewAttachment) error {
	for i, a := range parts {
		file, err := privatefile.OpenSealed(filepath.Join(dir, strconv.Itoa(i)+".input"))
		if errors.Is(err, os.ErrNotExist) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(file, int64(a.Length)+1))
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		if n != int64(a.Length) || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
			return ErrContextChecksum
		}
	}
	return nil
}

// BindMessageQuestionAttachments runs before ReserveMessageQuestion. The frozen
// delivery then uses normal worker custody and its consumption journal.
func (s *Store) BindMessageQuestionAttachments(socket, action, group string, source api.ReviewTarget, sourceEpoch string, target api.ReviewTarget, targetEpoch string, parts []api.ReviewAttachment) error {
	from, err := s.stagedQuestionDir(action, group, source, sourceEpoch, parts)
	if err != nil {
		return err
	}
	if !validTarget(target) || !api.ValidUUID(targetEpoch) {
		return ErrInvalid
	}
	if questionScope(source) != questionScope(target) {
		return ErrStale
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return err
	}
	question := messageQuestionFile(group)
	return s.read(func(d *document) (result error) {
		if err := d.requireOpenQuestionUpload(action, group, source); err != nil {
			return err
		}
		if err := verifyAttachmentManifests(from, source, sourceEpoch, question, parts); err != nil || len(parts) == 0 {
			return err
		}
		to := filepath.Join(dir, action)
		if _, err := os.Stat(to); err == nil {
			// An earlier pre-reservation bind can outlive its worker epoch on
			// this very socket. Rebind only identical parts in the same group.
			if err := verifyQuestionBytes(from, parts); err != nil {
				return err
			}
			if err := verifyQuestionBytes(to, parts); err != nil {
				return err
			}
			for i, a := range parts {
				path := filepath.Join(to, strconv.Itoa(i)+".json")
				record, err := readAttachment(path)
				if err != nil {
					return err
				}
				m := &record.Manifest
				if !record.Sealed || record.retiredGroup != "" || m.Question == nil || !m.Question.Valid() ||
					m.Question.Kind != api.AttachmentMessageQuestion || m.Question.MessageQuestion.ID != group ||
					m.Attachment != a || questionScope(m.Target) != questionScope(target) {
					return ErrStale
				}
			}
			for i, a := range parts {
				want := api.ReviewAttachmentManifest{Target: target, Epoch: targetEpoch, Question: question, Attachment: a}
				if err := saveAttachment(filepath.Join(to, strconv.Itoa(i)+".json"), stagedAttachment{Manifest: want, Sealed: true}); err != nil {
					return err
				}
			}
		} else {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			// Publish a new copy as a unit. One private work directory per
			// action bounds interrupted copies and shares the source's expiry.
			tmp := filepath.Join(from, ".bind")
			if err := os.RemoveAll(tmp); err != nil {
				return err
			}
			defer func() { result = errors.Join(result, os.RemoveAll(tmp)) }()
			for i, a := range parts {
				want := api.ReviewAttachmentManifest{Target: target, Epoch: targetEpoch, Question: question, Attachment: a}
				if _, err := stageRetainedPart(d, tmp, filepath.Join(from, strconv.Itoa(i)), action, i, want); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				return err
			}
			if err := os.Rename(filepath.Join(tmp, action), to); err != nil {
				return err
			}
		}
		parent, err := os.Open(dir)
		if err != nil {
			return err
		}
		return errors.Join(parent.Sync(), parent.Close())
	})
}

func messageQuestionFile(group string) *api.AttachmentQuestion {
	return &api.AttachmentQuestion{Kind: api.AttachmentMessageQuestion, MessageQuestion: &api.MessageQuestionFile{ID: group}}
}
