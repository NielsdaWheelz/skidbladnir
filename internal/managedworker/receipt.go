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
	data, err := os.ReadFile(filepath.Join(ResultDirectory(stateDir), filepath.Base(socket)+".review"))
	if errors.Is(err, os.ErrNotExist) {
		return Response{State: "missing"}, nil
	}
	if err != nil {
		return Response{}, err
	}
	var entries map[string]Response
	if err := json.Unmarshal(data, &entries); err != nil {
		return Response{}, err
	}
	if entries == nil {
		return Response{}, errors.New("invalid worker receipt document")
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
	case "inserted", "refused", "unknown":
	case "queued":
		return Response{State: "refused", Reason: "target_changed"}, nil
	case "claimed":
		return Response{State: "unknown"}, nil
	default:
		return Response{}, errors.New("invalid worker receipt state")
	}
	return entry, nil
}
