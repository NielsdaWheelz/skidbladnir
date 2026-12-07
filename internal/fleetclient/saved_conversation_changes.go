package fleetclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// A reminder belongs to this client. Only its originating machine owns the outcome.
type SavedConversationChange struct {
	Machine   string                      `json:"machine"`
	ID        string                      `json:"id"`
	Request   api.AgentConversationAction `json:"request"`
	Label     string                      `json:"label"`
	CheckOnly bool                        `json:"checkOnly,omitempty"`
}

type savedChangesFile struct {
	path string
	lock *os.File
	rows []SavedConversationChange
}

func (c *Client) openSavedChanges(ctx context.Context) (*savedChangesFile, error) {
	path := filepath.Join(c.directory, "saved-conversation-changes.json")
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return nil, err
	}
	f := &savedChangesFile{path: path, lock: lock}
	data, err := privatefile.ReadAll(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &f.rows)
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return f, nil
}

func (f *savedChangesFile) save() error {
	if len(f.rows) == 0 {
		return privatefile.Remove(f.path)
	}
	data, err := json.Marshal(f.rows)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(f.path, data)
}

func (c *Client) SavedConversationChanges(ctx context.Context) ([]SavedConversationChange, error) {
	f, err := c.openSavedChanges(ctx)
	if err != nil {
		return nil, err
	}
	defer f.lock.Close()
	return f.rows, nil
}

func (c *Client) RememberConversationChange(ctx context.Context, machine string, request api.AgentConversationAction, label string) (SavedConversationChange, error) {
	f, err := c.openSavedChanges(ctx)
	if err != nil {
		return SavedConversationChange{}, err
	}
	defer f.lock.Close()
	for _, row := range f.rows {
		if !row.CheckOnly && row.Machine == machine && row.Request == request {
			// An earlier WriteFile might have renamed successfully but failed to sync.
			return row, privatefile.Sync(f.path)
		}
	}
	// A later opposite pin is a new intention. Keep the earlier id for
	// observation, even after the opposite reminder itself is retired.
	opposite := map[string]string{"app.pin": "app.unpin", "app.unpin": "app.pin", "thread.pin": "thread.unpin", "thread.unpin": "thread.pin"}[request.Operation]
	if opposite != "" {
		for i, row := range f.rows {
			if row.Machine == machine && row.Request.Conversation == request.Conversation && row.Request.Operation == opposite {
				f.rows[i].CheckOnly = true
			}
		}
	}
	row := SavedConversationChange{Machine: machine, ID: api.NewUUID(), Request: request, Label: label}
	f.rows = append(f.rows, row)
	return row, f.save()
}

func (c *Client) DismissConversationChange(ctx context.Context, machine, id string) error {
	f, err := c.openSavedChanges(ctx)
	if err != nil {
		return err
	}
	defer f.lock.Close()
	for i, row := range f.rows {
		if row.Machine == machine && row.ID == id {
			f.rows = slices.Delete(f.rows, i, i+1)
			return f.save()
		}
	}
	return nil
}
