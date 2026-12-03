package review

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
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
			if delivery.Digest == digest(input) && input.Target == target && input.Epoch == epoch && input.Scope == "note" && receiptMode(input) == "queue" &&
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

// StageRecalledAttachment copies a verified earlier part into ordinary staging
// under the new action. No original input is replayed or changed.
func (s *Store) StageRecalledAttachment(socket, originalSocket, action string, index int, stage api.ReviewAttachmentStage) (out api.ReviewContextProgress, err error) {
	source, attachment := stage.Source, stage.Attachment
	if source == nil || source.Edit != "" || !api.ValidUUID(source.Action) || source.Action == action || source.Index < 0 ||
		!api.ValidUUID(action) || !api.ValidUUID(stage.Epoch) || stage.Target.Session.Machine != s.machine ||
		index < 0 || index >= api.ReviewAttachmentCount || !attachment.Valid(stage.Target.Foreground.Provider) {
		return out, ErrInvalid
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return out, err
	}
	err = s.read(func(d *document) error {
		claim := d.Inputs[source.Action]
		r := claim.Receipt
		if claim.Socket != originalSocket || claim.Home != r.Target.Session.Handle() || r.ActionID != source.Action ||
			r.Target.Thread != stage.Target.Thread ||
			r.Target.Session.Machine != stage.Target.Session.Machine ||
			(originalSocket == socket && (r.Target != stage.Target || r.Epoch != stage.Epoch)) {
			return ErrStale
		}
		home, err := d.collection(claim.Home)
		if err != nil {
			return err
		}
		old := home.reservation(source.Action)
		if old == nil || old.Delivery.Digest != r.Digest || receiptMode(old.Delivery.Input) != "queue" {
			return ErrStale
		}
		files, upload := old.Delivery.Input.Attachments, source.Action
		if recovered := managedworker.RecoveredQueue(filepath.Dir(s.path), originalSocket, r); recovered != nil {
			if old.Delivery.Input.Scope != "main" && old.Delivery.Input.Scope != "note" {
				return ErrStale
			}
			files, upload = recovered.Message.Attachments, recovered.Upload
		} else if old.Delivery.Input.Scope != "note" || r.State != "interrupted" || r.Reason != "queue_recalled" {
			return ErrStale
		}
		if source.Index >= len(files) || files[source.Index] != attachment {
			return ErrStale
		}

		want := api.ReviewAttachmentManifest{Target: stage.Target, Epoch: stage.Epoch, Attachment: attachment}
		owner := d.Inputs[upload]
		if owner.Socket != originalSocket || owner.Receipt.ActionID != upload || owner.Receipt.Target.Thread != r.Target.Thread {
			return ErrStale
		}
		sourceDir, err := s.attachmentDir(originalSocket)
		if err != nil {
			return err
		}
		from := filepath.Join(sourceDir, upload, strconv.Itoa(source.Index))
		original, err := readAttachment(from + ".json")
		if err != nil {
			return err
		}
		prior := api.ReviewAttachmentManifest{Target: owner.Receipt.Target, Epoch: owner.Receipt.Epoch, Attachment: attachment}
		if !original.Sealed || original.Manifest != prior {
			return ErrStale
		}
		out, err = stageRetainedPart(d, dir, from, action, index, want)
		return err
	})
	return out, err
}

// StageQueuedAttachment copies a selected live queue part from its current sealed upload.
func (s *Store) StageQueuedAttachment(socket, upload, action string, index int, stage api.ReviewAttachmentStage) (out api.ReviewContextProgress, err error) {
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return out, err
	}
	from := filepath.Join(dir, upload, strconv.Itoa(stage.Source.Index))
	want := api.ReviewAttachmentManifest{Target: stage.Target, Epoch: stage.Epoch, Attachment: stage.Attachment}
	err = s.read(func(d *document) error {
		prior, e := readAttachment(from + ".json")
		if e != nil || !prior.Sealed || prior.Manifest.Attachment != want.Attachment || prior.Manifest.Target != want.Target || prior.Manifest.InteractionID != "" {
			return ErrStale
		}
		out, err = stageRetainedPart(d, dir, from, action, index, want)
		return err
	})
	return out, err
}

// StageEditedAttachment reuses only an exact file in the live shared draft.
// The gateway obtains editor directly from this worker and checks the app and epoch.
func (s *Store) StageEditedAttachment(socket, action string, index int, stage api.ReviewAttachmentStage, editor *api.ReviewEditor) (out api.ReviewContextProgress, err error) {
	source := stage.Source
	if editor == nil || source == nil || !api.ValidUUID(source.Edit) || !api.ValidUUID(source.Action) ||
		!api.ValidUUID(stage.Target.Thread) || !api.ValidUUID(action) || source.Action == action || source.Index < 0 ||
		!api.ValidUUID(stage.Epoch) || stage.Target.Session.Machine != s.machine || index < 0 || index >= api.ReviewAttachmentCount ||
		!stage.Attachment.Valid(stage.Target.Foreground.Provider) {
		return out, ErrInvalid
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return out, err
	}
	for _, set := range editor.RestoredFiles {
		if set.Edit != source.Edit || set.Source != source.Action || source.Index >= len(set.Files) || set.Files[source.Index] != stage.Attachment {
			continue
		}
		if source.Edit == source.Action {
			// A recovered queue uses its original run ID as its editor group and source.
			claim, _, err := s.Input(source.Action, false)
			if err != nil {
				return out, err
			}
			restored := *source
			restored.Edit = ""
			stage.Source = &restored
			return s.StageRecalledAttachment(socket, claim.Socket, action, index, stage)
		}
		from := filepath.Join(filepath.Dir(s.attachmentRoot()), "prompt-files", stage.Target.Thread, source.Action, strconv.Itoa(source.Index))
		want := api.ReviewAttachmentManifest{Target: stage.Target, Epoch: stage.Epoch, Attachment: stage.Attachment}
		err = s.read(func(d *document) error { out, err = stageRetainedPart(d, dir, from, action, index, want); return err })
		return out, err
	}
	return out, ErrStale
}

func stageRetainedPart(d *document, dir, from, action string, index int, want api.ReviewAttachmentManifest) (out api.ReviewContextProgress, err error) {
	attachment := want.Attachment
	to := filepath.Join(dir, action, strconv.Itoa(index))
	if current, err := readAttachment(to + ".json"); err == nil {
		if current.Manifest != want {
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
