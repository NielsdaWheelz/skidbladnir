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
	entry, ok := entries[action]
	if !ok {
		return Response{State: "missing"}, nil
	}
	if entry.Thread != thread {
		return Response{}, errors.New("worker receipt belongs to another conversation")
	}
	switch entry.State {
	case "accepted", "steered":
		if entry.ActualRoot == "" {
			return Response{}, errors.New("worker receipt omits its receiving turn")
		}
	case "inserted", "refused", "unknown", "queued":
	case "claimed":
		return Response{State: "unknown"}, nil
	default:
		return Response{}, errors.New("invalid worker receipt state")
	}
	return entry, nil
}

// BindingObservations reads completed associations from one atomically replaced
// worker snapshot. Missing or incomplete entries grant no dispatch authority.
func BindingObservations(stateDir, socket string) (map[string]Response, error) {
	entries, err := receiptEntries(stateDir, socket)
	for action, entry := range entries {
		if (entry.State != "accepted" && entry.State != "steered") || entry.ActualRoot == "" || entry.AcceptedItem == "" {
			delete(entries, action)
		}
	}
	return entries, err
}

func receiptEntries(stateDir, socket string) (map[string]Response, error) {
	data, err := os.ReadFile(filepath.Join(ResultDirectory(stateDir), "managed-"+filepath.Base(socket)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var document struct {
		Entries map[string]Response `json:"entries"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if document.Entries == nil {
		return nil, errors.New("invalid worker receipt document")
	}
	return document.Entries, nil
}
