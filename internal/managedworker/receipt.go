package managedworker

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
		if entry.AttachmentsConsumed && entry.bound() {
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

type durableReceipt struct {
	Response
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
