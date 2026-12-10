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

const messageQuestionSpool = "message-questions"

type stagedAttachment struct {
	Manifest     api.ReviewAttachmentManifest `json:"manifest"`
	Sealed       bool                         `json:"sealed"`
	retiredGroup string
}

func ValidateAttachments(provider string, attachments []api.ReviewAttachment) error {
	if api.ReviewAttachmentLimitError(provider, attachments) != "" {
		return ErrOversize
	}
	for _, attachment := range attachments {
		if !attachment.Valid(provider) {
			return ErrInvalid
		}
	}
	return nil
}

func (s *Store) attachmentDir(socket string) (string, error) {
	stateDir := filepath.Dir(s.path)
	if _, err := managedworker.SocketKey(stateDir, socket); err != nil {
		return "", ErrStale
	}
	return filepath.Join(s.attachmentRoot(), filepath.Base(socket)), nil
}

func (s *Store) attachmentRoot() string {
	return filepath.Join(filepath.Dir(s.path), "review-passages", "attachments")
}

func readAttachment(path string) (stagedAttachment, error) {
	raw, err := privatefile.Read(path, api.RequestBodyLimit)
	if err != nil {
		return stagedAttachment{}, err
	}
	var stored struct {
		Manifest struct {
			api.ReviewAttachmentManifest
			RetiredGroup string `json:"interactionId"`
		} `json:"manifest"`
		Sealed bool `json:"sealed"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return stagedAttachment{}, err
	}
	return stagedAttachment{Manifest: stored.Manifest.ReviewAttachmentManifest, Sealed: stored.Sealed, retiredGroup: stored.Manifest.RetiredGroup}, nil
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
	dir, err := s.attachmentDir(socket)
	if err != nil {
		return api.ReviewContextProgress{}, err
	}
	return s.stageAttachment(ctx, dir, socket, action, index, offset, stage)
}

func (s *Store) StageMessageQuestionAttachment(ctx context.Context, action string, index, offset int, stage api.ReviewAttachmentStage) (api.ReviewContextProgress, error) {
	if stage.Question == nil || stage.Question.Kind != api.AttachmentMessageQuestion || stage.Source != nil ||
		stage.SessionProtocol != api.ManagedSessionProtocol || stage.Target.Foreground.Provider != "Codex" ||
		!api.ValidUUID(stage.Target.Thread) || !api.ValidSHA256(stage.Target.Account) {
		return api.ReviewContextProgress{}, ErrInvalid
	}
	return s.stageAttachment(ctx, filepath.Join(s.attachmentRoot(), messageQuestionSpool), "", action, index, offset, stage)
}

func sameAttachmentManifest(a, b api.ReviewAttachmentManifest) bool {
	left, right := a.Question, b.Question
	a.Question, b.Question = nil, nil
	if a != b {
		return false
	}
	if left == nil || right == nil {
		return left == right
	}
	if left.Kind != right.Kind {
		return false
	}
	switch left.Kind {
	case api.AttachmentRequest:
		return left.Request != nil && right.Request != nil && *left.Request == *right.Request
	case api.AttachmentMessageQuestion:
		return left.MessageQuestion != nil && right.MessageQuestion != nil && *left.MessageQuestion == *right.MessageQuestion
	default:
		return false
	}
}

// A socket identifies worker custody. Message-question uploads remain in the
// private action spool until the gateway resolves their actual destination.
func (s *Store) stageAttachment(ctx context.Context, dir, socket, action string, index, offset int, stage api.ReviewAttachmentStage) (api.ReviewContextProgress, error) {
	m := api.ReviewAttachmentManifest{Target: stage.Target, Epoch: stage.Epoch, Attachment: stage.Attachment, Question: stage.Question}
	a := m.Attachment
	if !api.ValidUUID(action) || !api.ValidUUID(m.Epoch) || !validTarget(m.Target) ||
		m.Target.Thread == "" || m.Target.Session.Machine != s.machine ||
		index < 0 || index >= api.ReviewAttachmentCount || !m.ValidPart() ||
		m.Question != nil && (index >= api.QuestionAttachmentCount || stage.Source != nil) ||
		(socket == "") != (m.Question != nil && m.Question.Kind == api.AttachmentMessageQuestion) {
		return api.ReviewContextProgress{}, ErrInvalid
	}
	data, err := decodeSealedPage(offset, a.Length, stage.Page)
	if err != nil {
		return api.ReviewContextProgress{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if socket == "" {
		if err := s.checkQuestionUpload(action, m.Question.MessageQuestion.ID, stage.Target); err != nil {
			return api.ReviewContextProgress{}, err
		}
	}
	path := filepath.Join(dir, action, strconv.Itoa(index))
	record, err := readAttachment(path + ".json")
	if errors.Is(err, os.ErrNotExist) {
		if offset != 0 {
			return api.ReviewContextProgress{}, ErrStale
		}
		if socket != "" {
			d, err := s.load()
			if err != nil {
				return api.ReviewContextProgress{}, err
			}
			if d.reserved(action) {
				return api.ReviewContextProgress{}, ErrStale
			}
			if index == 0 {
				// An unreadable journal provides no proof and does not block a new upload.
				consumed, _ := managedworker.AttachmentConsumptions(filepath.Dir(s.path), socket)
				if err := expireAttachments(dir, action, socket, d, consumed); err != nil {
					return api.ReviewContextProgress{}, err
				}
			}
		}
		record.Manifest = m
		if err := saveAttachment(path+".json", record); err != nil {
			return api.ReviewContextProgress{}, err
		}
	} else if err != nil {
		return api.ReviewContextProgress{}, err
	} else if record.retiredGroup != "" || !sameAttachmentManifest(record.Manifest, m) {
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
		callback := m.Question != nil && m.Question.Kind == api.AttachmentRequest
		generic := a.Kind == "file" && a.MediaType == "application/octet-stream" &&
			(!callback || !strings.HasPrefix(detected, "image/"))
		if !generic && detected != a.MediaType {
			return api.ReviewContextProgress{}, ErrInvalid
		}
		if (callback || a.Kind == "file") && a.Length <= 16<<20 {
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
				if socket == "" {
					if err := s.checkQuestionUpload(action, m.Question.MessageQuestion.ID, stage.Target); err != nil {
						return api.ReviewContextProgress{}, err
					}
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
	return s.verifyAttachments(socket, action, target, epoch, nil, attachments)
}

func (s *Store) VerifyQuestionAttachments(socket, action string, target api.ReviewTarget, epoch, group string, attachments []api.ReviewAttachment) error {
	if !api.ValidUUID(group) {
		return ErrInvalid
	}
	return s.verifyAttachments(socket, action, target, epoch, messageQuestionFile(group), attachments)
}

func (s *Store) verifyAttachments(socket, action string, target api.ReviewTarget, epoch string, question *api.AttachmentQuestion, attachments []api.ReviewAttachment) error {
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
	return verifyAttachmentManifests(filepath.Join(dir, action), target, epoch, question, attachments)
}

func verifyAttachmentManifests(dir string, target api.ReviewTarget, epoch string, question *api.AttachmentQuestion, attachments []api.ReviewAttachment) error {
	for i, a := range attachments {
		record, err := readAttachment(filepath.Join(dir, strconv.Itoa(i)+".json"))
		if errors.Is(err, os.ErrNotExist) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		if !record.Sealed || record.retiredGroup != "" || !sameAttachmentManifest(record.Manifest, api.ReviewAttachmentManifest{Target: target, Epoch: epoch, Question: question, Attachment: a}) {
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
		if worker.Name() == messageQuestionSpool {
			failed = errors.Join(failed, expireAttachments(filepath.Join(root, messageQuestionSpool), "", "", d, nil))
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
		if claim, claimed := d.Inputs[action]; socket != "" && claimed {
			receipt := claim.Receipt
			proof := consumed[action]
			rejectedEdit := claim.QueueEditUpload && (claim.Socket == "" || claim.Socket == socket) &&
				(receipt.State == "refused" || receipt.State == "conflict" || receipt.State == "invalid")
			// A pre-reservation question bind can be retried on a different
			// worker. Only the socket bound to the ordinary claim can consume it.
			otherQuestionWorker := d.Questions[action].Decision == "answer" && claim.Socket != "" && claim.Socket != socket
			if !otherQuestionWorker && !rejectedEdit && (claim.Socket != socket || proof.ActionID != action || proof.Digest != receipt.Digest ||
				proof.Epoch != receipt.Epoch || proof.Thread != receipt.Target.Thread) {
				continue
			}
		} else {
			// A dismissal owns its action id but can never consume a staged file.
			if socket != "" && d.Questions[action].Decision != "dismiss" && d.reserved(action) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			// The stable source has been bound before reservation. Once the
			// disposition exists, only the worker copy can be needed for dispatch.
			if (socket != "" || d.Questions[action].ActionID == "") && !info.ModTime().Before(before) {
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
