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
			proof.ActionID == action && proof.Digest == delivery.Digest && proof.Epoch == in.Epoch &&
			proof.State == "interrupted" && proof.Reason == "queue_recalled" &&
			proof.Thread == target.Thread && delivery.Digest == digest(in) &&
			api.ValidReviewThreadReferences(in.Payload, in.ThreadReferences) {
			result = &api.ReviewRecalledInput{ActionID: action, ThreadReferences: in.ThreadReferences, FreshContext: in.FreshContext}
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
	if source == nil || !api.ValidUUID(source.Action) || source.Action == action || source.Index < 0 ||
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
			r.State != "interrupted" || r.Reason != "queue_recalled" || r.Target.Thread != stage.Target.Thread ||
			r.Target.Session.Machine != stage.Target.Session.Machine ||
			(originalSocket == socket && (r.Target != stage.Target || r.Epoch != stage.Epoch)) {
			return ErrStale
		}
		home, err := d.collection(claim.Home)
		if err != nil {
			return err
		}
		old := home.reservation(source.Action)
		if old == nil || old.Delivery.Digest != r.Digest || old.Delivery.Input.Scope != "note" ||
			receiptMode(old.Delivery.Input) != "queue" || source.Index >= len(old.Delivery.Input.Attachments) ||
			old.Delivery.Input.Attachments[source.Index] != attachment {
			return ErrStale
		}

		want := api.ReviewAttachmentManifest{Target: stage.Target, Epoch: stage.Epoch, Attachment: attachment}
		sourceDir, err := s.attachmentDir(originalSocket)
		if err != nil {
			return err
		}
		from := filepath.Join(sourceDir, source.Action, strconv.Itoa(source.Index))
		original, err := readAttachment(from + ".json")
		if err != nil {
			return err
		}
		prior := api.ReviewAttachmentManifest{Target: r.Target, Epoch: r.Epoch, Attachment: attachment}
		if !original.Sealed || original.Manifest != prior {
			return ErrStale
		}
		to := filepath.Join(dir, action, strconv.Itoa(index))
		if current, err := readAttachment(to + ".json"); err == nil {
			if current.Manifest != want {
				return ErrStale
			}
			if current.Sealed {
				out = api.ReviewContextProgress{NextOffset: attachment.Length, Sealed: true}
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if d.reserved(action) {
			return ErrStale
		}
		in, err := privatefile.Open(from + ".input")
		if err != nil {
			return err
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
			return err
		}
		if attachment.Kind == "file" {
			// The original upload already prepared any readable text.
			if text, err := privatefile.ReadAll(from + ".text"); err == nil {
				if err := privatefile.WriteFile(to+".text", text); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		original.Manifest = want
		if err := saveAttachment(to+".json", original); err != nil {
			return err
		}
		out = api.ReviewContextProgress{NextOffset: attachment.Length, Sealed: true}
		return nil
	})
	return out, err
}
