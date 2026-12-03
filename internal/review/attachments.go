package review

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type stagedAttachment struct {
	Manifest api.ReviewAttachmentManifest `json:"manifest"`
	Sealed   bool                         `json:"sealed"`
}

func ValidateAttachments(provider string, attachments []api.ReviewAttachment) error {
	if len(attachments) > api.ReviewAttachmentCount {
		return ErrOversize
	}
	var total int64
	for _, attachment := range attachments {
		if !attachment.Valid(provider) {
			return ErrInvalid
		}
		if attachment.Kind == "file" {
			if len(attachments) > api.ReviewFileCount {
				return ErrOversize
			}
			continue
		}
		total += int64(attachment.Length)
	}
	if strings.EqualFold(provider, "Claude") && total > api.ReviewClaudeMediaLimit {
		return ErrOversize
	}
	return nil
}

func (s *Store) attachmentDir(socket string) (string, error) {
	stateDir := filepath.Dir(s.path)
	if _, err := managedworker.InputKeyPath(stateDir, socket); err != nil {
		return "", ErrStale
	}
	return filepath.Join(s.attachmentRoot(), filepath.Base(socket)), nil
}

func (s *Store) attachmentRoot() string {
	return filepath.Join(filepath.Dir(s.path), "review-passages", "attachments")
}

func readAttachment(path string) (record stagedAttachment, err error) {
	raw, err := privatefile.Read(path, api.RequestBodyLimit)
	if err == nil {
		err = json.Unmarshal(raw, &record)
	}
	return record, err
}

func saveAttachment(path string, record stagedAttachment) error {
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, encoded)
}

// Text is an optional companion to a verified upload. Produce it while staging one
// file so answering a question never waits on the parsers for a whole batch.
func (s *Store) extractDocument(ctx context.Context, path, extension string) error {
	select {
	case s.documentReaders <- struct{}{}:
		defer func() { <-s.documentReaders }()
	case <-ctx.Done():
		return ctx.Err()
	}
	parse, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(parse, filepath.Join(s.managedLibexec, "skid-workflow-node"),
		"--max-old-space-size=192", filepath.Join(s.managedLibexec, "skid-document-text.cjs"), path+".input", extension)
	if text, err := cmd.Output(); err == nil {
		if err := privatefile.WriteFile(path+".text", text); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *Store) StageAttachment(ctx context.Context, socket, action string, index, offset int, stage api.ReviewAttachmentStage) (api.ReviewContextProgress, error) {
	m := api.ReviewAttachmentManifest{Target: stage.Target, Epoch: stage.Epoch, Attachment: stage.Attachment, InteractionID: stage.InteractionID}
	a := m.Attachment
	if !api.ValidUUID(action) || !api.ValidUUID(m.Epoch) || !validTarget(m.Target) ||
		m.Target.Thread == "" || m.Target.Session.Machine != s.machine ||
		index < 0 || index >= api.ReviewAttachmentCount || !m.ValidPart() || (m.InteractionID != "" || a.Kind == "file") && index >= api.ReviewFileCount {
		return api.ReviewContextProgress{}, ErrInvalid
	}
	data, err := decodeSealedPage(offset, a.Length, stage.Page)
	if err != nil {
		return api.ReviewContextProgress{}, err
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return api.ReviewContextProgress{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(dir, action, strconv.Itoa(index))
	record, err := readAttachment(path + ".json")
	if errors.Is(err, os.ErrNotExist) {
		if offset != 0 {
			return api.ReviewContextProgress{}, ErrStale
		}
		d, err := s.load()
		if err != nil {
			return api.ReviewContextProgress{}, err
		}
		if _, claimed := d.Inputs[action]; claimed || d.reserved(action) {
			return api.ReviewContextProgress{}, ErrStale
		}
		if index == 0 {
			// An unreadable journal provides no proof and does not block a new upload.
			consumed, _ := managedworker.AttachmentConsumptions(filepath.Dir(s.path), socket)
			if err := expireAttachments(dir, action, socket, d, consumed); err != nil {
				return api.ReviewContextProgress{}, err
			}
		}
		record.Manifest = m
		if err := saveAttachment(path+".json", record); err != nil {
			return api.ReviewContextProgress{}, err
		}
	} else if err != nil {
		return api.ReviewContextProgress{}, err
	} else if record.Manifest != m {
		return api.ReviewContextProgress{}, ErrStale
	}
	progress, err := stageSealedPage(path+".input", offset, a.Length, a.SHA256, data, record.Sealed)
	if err != nil {
		return api.ReviewContextProgress{}, err
	}
	if progress.Sealed && !record.Sealed {
		file, err := privatefile.Open(path + ".input")
		if err != nil {
			return api.ReviewContextProgress{}, err
		}
		header, err := io.ReadAll(io.LimitReader(file, 512))
		if err = errors.Join(err, file.Close()); err != nil {
			return api.ReviewContextProgress{}, err
		}
		detected := http.DetectContentType(header)
		generic := a.Kind == "file" && a.MediaType == "application/octet-stream" &&
			(stage.InteractionID == "" || !strings.HasPrefix(detected, "image/"))
		if !generic && detected != a.MediaType {
			return api.ReviewContextProgress{}, ErrInvalid
		}
		if (stage.InteractionID != "" || a.Kind == "file") && a.Length <= 16<<20 {
			extension := strings.ToLower(filepath.Ext(a.Name))
			switch extension {
			case ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp", ".rtf", ".epub", ".ipynb":
				// The complete, verified bytes are immutable. Keep the action fresh
				// while the parser runs without holding the review store lock.
				now := time.Now()
				if err := os.Chtimes(filepath.Dir(path), now, now); err != nil {
					return api.ReviewContextProgress{}, err
				}
				s.mu.Unlock()
				err := s.extractDocument(ctx, path, extension)
				s.mu.Lock()
				if err != nil {
					return api.ReviewContextProgress{}, err
				}
			}
		}
		record.Sealed = true
		if err := saveAttachment(path+".json", record); err != nil {
			return api.ReviewContextProgress{}, err
		}
	}
	now := time.Now()
	return progress, os.Chtimes(filepath.Dir(path), now, now)
}

func (s *Store) VerifyAttachments(socket, action string, target api.ReviewTarget, epoch string, attachments []api.ReviewAttachment) error {
	if len(attachments) == 0 {
		return nil
	}
	if !api.ValidUUID(action) || !api.ValidUUID(epoch) || target.Session.Machine != s.machine {
		return ErrInvalid
	}
	if err := ValidateAttachments(target.Foreground.Provider, attachments); err != nil {
		return err
	}
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, a := range attachments {
		record, err := readAttachment(filepath.Join(dir, action, strconv.Itoa(i)+".json"))
		if errors.Is(err, os.ErrNotExist) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		if !record.Sealed || record.Manifest != (api.ReviewAttachmentManifest{Target: target, Epoch: epoch, Attachment: a}) {
			return ErrStale
		}
	}
	return nil
}

// SweepAttachments retires proved consumptions even if the old worker or pane
// has departed and nothing else uploads to its spool.
func (s *Store) SweepAttachments() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.attachmentRoot()
	workers, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(workers) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	d, err := s.load()
	if err != nil {
		return err
	}
	state := filepath.Dir(s.path)
	socketDir := managedworker.SocketDirectory(state)
	var failed error
	for _, worker := range workers {
		if !worker.IsDir() {
			continue
		}
		socket := filepath.Join(socketDir, worker.Name())
		if _, err := managedworker.SocketKey(state, socket); err != nil {
			continue
		}
		consumed, err := managedworker.AttachmentConsumptions(state, socket)
		failed = errors.Join(failed, err, expireAttachments(filepath.Join(root, worker.Name()), "", socket, d, consumed))
	}
	return failed
}

func expireAttachments(dir, staging, socket string, d document, consumed map[string]managedworker.Response) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	before := time.Now().Add(-contextIdle)
	removed := 0
	for _, entry := range entries {
		action := entry.Name()
		if !entry.IsDir() || !api.ValidUUID(action) || action == staging {
			continue
		}
		if claim, claimed := d.Inputs[action]; claimed {
			receipt := claim.Receipt
			proof := consumed[action]
			if claim.Socket != socket || proof.ActionID != action || proof.Digest != receipt.Digest ||
				proof.Epoch != receipt.Epoch || proof.Thread != receipt.Target.Thread {
				continue
			}
		} else {
			if d.reserved(action) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.ModTime().Before(before) {
				continue
			}
		}
		if err := os.RemoveAll(filepath.Join(dir, action)); err != nil {
			return err
		}
		removed++
	}
	if staging == "" && removed == len(entries) {
		return os.Remove(dir)
	}
	return nil
}
