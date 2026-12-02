package sessions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// Record explicit closure only for writers bound to this exact terminal lifetime.
// The app owns the decision about which closed conversations still have history.
func (manager *Manager) recordClosedWriters(input KillInput) error {
	state := filepath.Dir(manager.recovery.path)
	directory := filepath.Join(state, "agent-writers")
	files, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" {
			continue
		}
		data, err := privatefile.Read(filepath.Join(directory, file.Name()), 1<<16)
		if err != nil {
			return err
		}
		var held agentWriter
		if err := json.Unmarshal(data, &held); err != nil {
			return err
		}
		if held.Target == nil || held.Target.TmuxID != input.TmuxID || held.Target.IdentityToken != input.IdentityToken {
			continue
		}
		if _, err := managedworker.SocketKey(state, held.Socket); err != nil {
			return err
		}
		marker := filepath.Join(managedworker.ResultDirectory(state), "managed-"+filepath.Base(held.Socket)+".closed")
		if err := privatefile.WriteFile(marker, []byte(held.Conversation.Thread)); err != nil {
			return err
		}
	}
	return nil
}
