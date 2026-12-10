package managedworker

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// DepartedReceipt reads the worker's last durable claim after the gateway has
// proved that its pinned process is gone. Only the worker writes this file.
func DepartedReceipt(stateDir, socket, action, thread string) (Response, error) {
	entries, err := receiptEntries(stateDir, socket)
	if err != nil {
		return Response{}, err
	}
	record, ok := entries[action]
	if !ok {
		return Response{State: "missing"}, nil
	}
	entry := record.Response
	if entry.Thread != thread {
		return Response{}, errors.New("worker receipt belongs to another conversation")
	}
	switch entry.State {
	case "accepted", "steered":
		if entry.ActualRoot == "" {
			return Response{}, errors.New("worker receipt omits its receiving turn")
		}
	case "refused", "unknown", "queued", "applied", "failed", "interrupted", "invalid", "conflict":
	case "claimed":
		entry.State = "unknown"
	default:
		return Response{}, errors.New("invalid worker receipt state")
	}
	return entry, nil
}

// BindingObservations reads completed associations from one atomically replaced
// worker snapshot. Missing or incomplete entries grant no dispatch authority.
func BindingObservations(stateDir, socket string) (map[string]Response, error) {
	entries, err := receiptEntries(stateDir, socket)
	out := make(map[string]Response)
	for action, entry := range entries {
		if entry.bound() {
			out[action] = entry.Response
		}
	}
	return out, err
}

// AttachmentConsumptions reports only explicit last-use proofs from the
// durable worker journal. Older entries can prove delivery without this proof.
func AttachmentConsumptions(stateDir, socket string) (map[string]Response, error) {
	entries, err := receiptEntries(stateDir, socket)
	out := make(map[string]Response)
	for action, entry := range entries {
		if entry.AttachmentsConsumed && entry.bound() || entry.QueueUploadReleased {
			out[action] = entry.Response
		}
	}
	return out, err
}

// RecalledInputs reads confirmed queue withdrawals from the worker's atomic journal.
func RecalledInputs(stateDir, socket string) (map[string]Response, error) {
	entries, err := receiptEntries(stateDir, socket)
	var out map[string]Response
	for id, entry := range entries {
		if entry.State == "interrupted" && entry.Reason == "queue_recalled" && entry.ActualRoot == "" && entry.AcceptedItem == "" {
			if out == nil {
				out = make(map[string]Response)
			}
			out[id] = entry.Response
		}
	}
	return out, err
}

// QueueSources reports the references and text provenance committed for this exact run.
func QueueSources(stateDir, socket string, receipt api.ReviewReceipt) ([]api.ReviewThreadReference, bool, error) {
	entries, err := receiptEntries(stateDir, socket)
	if err != nil {
		return nil, false, err
	}
	entry := entries[receipt.ActionID]
	if entry.ActionID != receipt.ActionID || entry.RequestDigest != receipt.Digest || entry.Thread != receipt.Target.Thread || entry.Epoch != receipt.Epoch {
		return nil, false, errors.New("queue reference custody changed")
	}
	return entry.ThreadReferences, entry.QueueTextChanged, nil
}

// QuestionQueueEdited compares the waiting answer's immutable and effective
// text/files in the original receiving worker's atomic journal.
func QuestionQueueEdited(stateDir, socket string, receipt api.ReviewReceipt, group string) (bool, error) {
	entries, err := receiptEntries(stateDir, socket)
	if err != nil {
		return false, err
	}
	entry, ok := entries[receipt.ActionID]
	if !ok || receipt.State != "queued" || entry.State != "queued" ||
		!api.ValidUUID(group) || entry.MessageQuestion != group || entry.ActionID != receipt.ActionID ||
		entry.RequestDigest != receipt.Digest || entry.Thread != receipt.Target.Thread || entry.Epoch != receipt.Epoch {
		return false, errors.New("question queue receipt changed")
	}
	if entry.QueueRevision == "" {
		return false, nil
	}
	if !api.ValidSHA256(entry.QuestionOriginalSHA256) || !api.ValidSHA256(entry.QuestionEffectiveSHA256) {
		return false, errors.New("question queue content digest missing")
	}
	return entry.QuestionOriginalSHA256 != entry.QuestionEffectiveSHA256, nil
}

// QueueRecovery describes the input that the writer kept for a reversible
// refusal or recall. Upload is the sealed spool that still owns its bytes.
type QueueRecovery struct {
	Edited      bool                    `json:"-"`
	Segments    []api.ReviewSegment     `json:"segments,omitempty"`
	Message     api.ReviewQueuedMessage `json:"message"`
	Upload      string                  `json:"upload"`
	TextChanged bool                    `json:"textChanged"`
}

func RecoveredQueue(stateDir, socket string, receipt api.ReviewReceipt) *QueueRecovery {
	entries, err := receiptEntries(stateDir, socket)
	entry := entries[receipt.ActionID]
	recovered := entry.QueueRecovery
	if err != nil || recovered == nil || entry.ActionID != receipt.ActionID || entry.Digest != receipt.Digest ||
		entry.Thread != receipt.Target.Thread || entry.Epoch != receipt.Epoch ||
		entry.ActualRoot != "" || entry.AcceptedItem != "" ||
		!(entry.State == "refused" || entry.State == "interrupted" && entry.Reason == "queue_recalled") ||
		!api.ValidSHA256(recovered.Message.Digest) || !api.ValidReviewThreadReferences(recovered.Message.Text, recovered.Message.ThreadReferences) ||
		len(recovered.Message.Attachments) > 0 && !api.ValidUUID(recovered.Upload) {
		return nil
	}
	recovered.Edited = entry.QueueRevision != ""
	return recovered
}

type durableReceipt struct {
	MessageQuestion         string                      `json:"message_question"`
	QueueRevision           string                      `json:"queue_revision"`
	QuestionOriginalSHA256  string                      `json:"question_original_sha256"`
	QuestionEffectiveSHA256 string                      `json:"question_effective_sha256"`
	QueueRecovery           *QueueRecovery              `json:"queue_recovery"`
	QueueTextChanged        bool                        `json:"queue_text_changed"`
	ThreadReferences        []api.ReviewThreadReference `json:"thread_references"`
	Response
	QueueUploadReleased bool   `json:"queue_upload_released"`
	RequestDigest       string `json:"request_digest"`
	AttachmentsConsumed bool   `json:"attachments_consumed"`
}

func (r durableReceipt) bound() bool {
	return (r.State == "accepted" || r.State == "steered") && r.ActualRoot != "" && r.AcceptedItem != ""
}

func receiptEntries(stateDir, socket string) (map[string]durableReceipt, error) {
	data, err := os.ReadFile(filepath.Join(ResultDirectory(stateDir), "managed-"+filepath.Base(socket)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var document struct {
		Entries map[string]durableReceipt `json:"entries"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if document.Entries == nil {
		return nil, errors.New("invalid worker receipt document")
	}
	for action, entry := range document.Entries {
		// The private fingerprint and the gateway request digest serve different
		// replay boundaries. Only the latter can match a gateway receipt.
		entry.Response.Digest = entry.RequestDigest
		document.Entries[action] = entry
	}
	return document.Entries, nil
}
