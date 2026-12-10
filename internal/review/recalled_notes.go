package review

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// RecalledMainInput reads the original sealed input after a verified withdrawal.
func (s *Store) RecalledMainInput(socket string, target api.ReviewTarget, action string, proof managedworker.Response) (result *api.ReviewRecalledInput) {
	_ = s.read(func(d *document) error {
		home, err := d.collection(target.Session.Handle())
		if err != nil {
			return err
		}
		old := home.reservation(action)
		if old == nil {
			return nil
		}
		delivery := old.Delivery
		in, claim := delivery.Input, d.Inputs[action]
		if claim.Socket == socket && claim.Home == in.Home && in.Home == target.Session.Handle() &&
			claim.Receipt.ActionID == action && claim.Receipt.Target == in.Target &&
			claim.Receipt.Digest == delivery.Digest && claim.Receipt.Epoch == in.Epoch &&
			in.Target.Session == target.Session && in.Target.Account == target.Account &&
			in.Target.Thread == target.Thread && in.Target.Foreground.Provider == target.Foreground.Provider &&
			in.Scope == "main" && receiptMode(in) == "queue" && in.SessionProtocol == api.ManagedSessionProtocol &&
			delivery.Digest == digest(in) && api.ValidReviewThreadReferences(in.Payload, in.ThreadReferences) {
			if recovered := managedworker.RecoveredQueue(filepath.Dir(s.path), socket, claim.Receipt); recovered != nil {
				result = &api.ReviewRecalledInput{ActionID: action, ThreadReferences: recovered.Message.ThreadReferences, FreshContext: in.FreshContext}
			} else if proof.ActionID == action && proof.Digest == delivery.Digest && proof.Epoch == in.Epoch &&
				proof.State == "interrupted" && proof.Reason == "queue_recalled" && proof.Thread == target.Thread {
				result = &api.ReviewRecalledInput{ActionID: action, ThreadReferences: in.ThreadReferences, FreshContext: in.FreshContext}
			}
		}
		return nil
	})
	return result
}

// RecalledNotes joins durable withdrawal proofs with the exact home reservations.
func (s *Store) RecalledNotes(socket string, target api.ReviewTarget, epoch string, observed map[string]managedworker.Response) (ids []string) {
	_ = s.read(func(d *document) error {
		home, err := d.collection(target.Session.Handle())
		if err != nil {
			return err
		}
		for i := len(home.Deliveries) - 1; i >= 0 && len(ids) < api.ReviewPageEntries; i-- {
			delivery := home.Deliveries[i].Delivery
			input := delivery.Input
			claim, witnessed := d.Inputs[delivery.ID], observed[delivery.ID]
			if delivery.Digest == digest(input) && input.Target == target && input.Epoch == epoch && input.Scope == "note" && canQueue(receiptMode(input)) &&
				claim.Socket == socket && claim.Receipt.Digest == delivery.Digest &&
				witnessed.ActionID == delivery.ID && witnessed.Digest == delivery.Digest &&
				witnessed.Thread == target.Thread && witnessed.Epoch == epoch {
				ids = append(ids, delivery.ID)
			}
		}
		return nil
	})
	return ids
}

// RetainedAttachment joins the caller's selection to custody established by the gateway.
type RetainedAttachment struct {
	Manifest       api.ReviewAttachmentManifest
	Source         api.ReviewAttachmentSource
	Editor         *api.ReviewEditor // current worker snapshot for an edited part
	QueueUpload    string            // selected live queue entry's current upload
	OriginalSocket string            // verified earlier writer of a recalled input
}

// retainedAttachmentPath runs under the store lock, shared by staging and read-only preview.
func (s *Store) retainedAttachmentPath(d *document, socket string, part RetainedAttachment) (string, error) {
	m, src := part.Manifest, part.Source
	if !src.Valid() || !api.ValidUUID(m.Epoch) || !validTarget(m.Target) || m.Target.Thread == "" ||
		m.Target.Session.Machine != s.machine || m.Question != nil || !m.Attachment.Valid(m.Target.Foreground.Provider) {
		return "", ErrInvalid
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return "", err
	}
	index := strconv.Itoa(src.Index)
	if src.Edit != "" {
		if !api.ValidUUID(m.Target.Thread) {
			return "", ErrInvalid
		}
		if part.Editor == nil || !slices.ContainsFunc(part.Editor.RestoredFiles, func(set api.ReviewRestoredFiles) bool {
			return set.Edit == src.Edit && set.Source == src.Action && src.Index < len(set.Files) && !slices.Contains(set.Removed, src.Index) && set.Files[src.Index] == m.Attachment
		}) {
			return "", ErrStale
		}
		if src.Edit != src.Action {
			return filepath.Join(filepath.Dir(s.attachmentRoot()), "prompt-files", m.Target.Thread, src.Action, index), nil
		}
	}
	prior := m
	upload := part.QueueUpload
	if !src.Queue {
		owner, err := s.recalledUpload(d, socket, part)
		if err != nil {
			return "", err
		}
		dir, err = s.attachmentDir(owner.Socket)
		if err != nil {
			return "", err
		}
		upload, prior.Target, prior.Epoch = owner.Receipt.ActionID, owner.Receipt.Target, owner.Receipt.Epoch
	}
	if !api.ValidUUID(upload) {
		return "", ErrStale
	}
	// The verified queue/withdrawal names its upload. A question answer kept
	// the group on that upload's manifest even when it entered the ordinary queue.
	if q := d.Questions[upload]; q.Decision == api.MessageQuestionAnswerDecision {
		prior.Question = messageQuestionFile(q.GroupID)
	}
	from := filepath.Join(dir, upload, index)
	record, err := readAttachment(from + ".json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrStale
		}
		return "", err
	}
	if src.Queue {
		// A live queue can retain a sealed upload across worker epochs.
		prior.Epoch = record.Manifest.Epoch
	}
	// Translate a retired private manifest only when the durable question
	// decision independently proves the group. Never retarget a live old writer.
	if record.retiredGroup != "" {
		if prior.Question == nil || prior.Question.MessageQuestion.ID != record.retiredGroup || record.Manifest.Question != nil {
			return "", ErrStale
		}
		record.Manifest.Question = prior.Question
	}
	if !record.Sealed || !sameAttachmentManifest(record.Manifest, prior) {
		return "", ErrStale
	}
	return from, nil
}

// recalledUpload binds the withdrawal to its home delivery and the worker that owns the sealed bytes.
// Editing a queued input can replace the upload while keeping the original run ID.
func (s *Store) recalledUpload(d *document, socket string, part RetainedAttachment) (InputClaim, error) {
	m, src := part.Manifest, part.Source
	claim := d.Inputs[src.Action]
	r := claim.Receipt
	if claim.Socket != part.OriginalSocket || claim.Home != r.Target.Session.Handle() || r.ActionID != src.Action ||
		r.Target.Thread != m.Target.Thread || r.Target.Session.Machine != m.Target.Session.Machine ||
		r.Target.Account != m.Target.Account || r.Target.Foreground.Provider != m.Target.Foreground.Provider ||
		(src.Edit == "" && part.OriginalSocket == socket && (r.Target != m.Target || r.Epoch != m.Epoch)) {
		return InputClaim{}, ErrStale
	}
	home, err := d.collection(claim.Home)
	if err != nil {
		return InputClaim{}, err
	}
	old := home.reservation(src.Action)
	if old == nil || old.Delivery.Digest != r.Digest || old.Delivery.Input.Target != r.Target ||
		old.Delivery.Input.Epoch != r.Epoch || !canQueue(receiptMode(old.Delivery.Input)) {
		return InputClaim{}, ErrStale
	}
	in := old.Delivery.Input
	files := in.Attachments
	upload := src.Action
	if recovered := managedworker.RecoveredQueue(filepath.Dir(s.path), part.OriginalSocket, r); recovered != nil {
		if in.Scope != "main" && in.Scope != "note" {
			return InputClaim{}, ErrStale
		}
		files, upload = recovered.Message.Attachments, recovered.Upload
	} else if in.Scope != "note" || r.State != "interrupted" || r.Reason != "queue_recalled" {
		return InputClaim{}, ErrStale
	}
	if src.Index >= len(files) || files[src.Index] != m.Attachment {
		return InputClaim{}, ErrStale
	}
	owner := d.Inputs[upload]
	if !api.ValidUUID(upload) || owner.Socket != part.OriginalSocket || owner.Receipt.ActionID != upload ||
		owner.Receipt.Target.Thread != r.Target.Thread {
		return InputClaim{}, ErrStale
	}
	return owner, nil
}

func (s *Store) StageRetainedAttachment(ctx context.Context, socket, action string, index int, part RetainedAttachment) (out api.ReviewContextProgress, err error) {
	if !api.ValidUUID(action) || action == part.Source.Action || index < 0 || index >= api.ReviewAttachmentCount {
		return out, ErrInvalid
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return out, err
	}
	if NeedsStillImage(part.Manifest.Target.Foreground.Provider, part.Manifest.Attachment) {
		// Bind the inspection to the authorized source before running the
		// decoder outside the store lock. Staging below rechecks its digest.
		var source *os.File
		err = s.read(func(d *document) error {
			from, err := s.retainedAttachmentPath(d, socket, part)
			if err == nil {
				source, err = privatefile.OpenSealed(from + ".input")
			}
			return err
		})
		if err != nil {
			return out, err
		}
		defer source.Close()
		if err := VerifyStillImage(ctx, filepath.Join(s.managedLibexec, "skid-image-prepare"), source, part.Manifest.Attachment); err != nil {
			return out, err
		}
	}
	err = s.read(func(d *document) error {
		from, err := s.retainedAttachmentPath(d, socket, part)
		if err != nil {
			return err
		}
		out, err = stageRetainedPart(d, dir, from, action, index, part.Manifest)
		return err
	})
	return out, err
}

func (s *Store) ReadRetainedAttachment(socket string, part RetainedAttachment, offset int) (out api.ReviewAttachmentPreviewPage, err error) {
	length := part.Manifest.Attachment.Length
	if offset < 0 || offset >= length || offset%api.ReviewPageSize != 0 {
		return out, ErrInvalid
	}
	err = s.read(func(d *document) error {
		from, err := s.retainedAttachmentPath(d, socket, part)
		if err != nil {
			return err
		}
		f, err := privatefile.OpenSealed(from + ".input")
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ErrStale
			}
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.Size() != int64(length) {
			return ErrStale
		}
		data := make([]byte, min(api.ReviewPageSize, length-offset))
		if _, err := f.ReadAt(data, int64(offset)); err != nil {
			return err
		}
		out = api.ReviewAttachmentPreviewPage{Offset: &offset, Data: base64.StdEncoding.EncodeToString(data)}
		return nil
	})
	return out, err
}

func stageRetainedPart(d *document, dir, from, action string, index int, want api.ReviewAttachmentManifest) (out api.ReviewContextProgress, err error) {
	attachment := want.Attachment
	to := filepath.Join(dir, action, strconv.Itoa(index))
	if current, err := readAttachment(to + ".json"); err == nil {
		if current.retiredGroup != "" || !sameAttachmentManifest(current.Manifest, want) {
			return out, ErrStale
		}
		if current.Sealed {
			out = api.ReviewContextProgress{NextOffset: attachment.Length, Sealed: true}
			return out, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return out, err
	}
	if _, claimed := d.Inputs[action]; claimed || d.reserved(action) {
		return out, ErrStale
	}
	in, err := privatefile.OpenSealed(from + ".input")
	if err != nil {
		return out, err
	}
	defer in.Close()
	err = privatefile.WriteStream(to+".input", func(w io.Writer) error {
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, hash), io.LimitReader(in, int64(attachment.Length)+1))
		if err != nil {
			return err
		}
		if n != int64(attachment.Length) || hex.EncodeToString(hash.Sum(nil)) != attachment.SHA256 {
			return ErrContextChecksum
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if attachment.Kind == "file" {
		if text, err := privatefile.OpenSealed(from + ".text"); err == nil {
			err = privatefile.WriteStream(to+".text", func(w io.Writer) error {
				_, err := io.Copy(w, text)
				return err
			})
			if err := errors.Join(err, text.Close()); err != nil {
				return out, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
	}
	original := stagedAttachment{Manifest: want, Sealed: true}
	if err := saveAttachment(to+".json", original); err != nil {
		return out, err
	}
	out = api.ReviewContextProgress{NextOffset: attachment.Length, Sealed: true}
	return out, nil
}
