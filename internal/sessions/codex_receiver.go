package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// One revision describes the input receiver selected by this Codex TUI.
type codexReceiver struct {
	Revision uint64
	Kind     string
	Thread   string
}

var errCodexReceiverUnverified = errors.New("the native codex receiver could not be verified")

func parseCodexReceiver(data []byte, launch string, pid processinfo.PID) (codexReceiver, error) {
	var doc struct {
		Version  int             `json:"version" required:"true"`
		Launch   string          `json:"launch" required:"true"`
		PID      processinfo.PID `json:"pid" required:"true"`
		Revision uint64          `json:"revision" required:"true"`
		Receiver struct {
			Kind   string          `json:"kind" required:"true"`
			Thread json.RawMessage `json:"thread"`
		} `json:"receiver" required:"true"`
	}
	if strictjson.Decode(data, &doc) != nil || doc.Version != 1 || doc.Revision == 0 ||
		!api.ValidUUID(launch) || doc.Launch != launch || pid <= 0 || doc.PID != pid {
		return codexReceiver{}, errCodexReceiverUnverified
	}
	view := codexReceiver{Revision: doc.Revision, Kind: doc.Receiver.Kind}
	switch view.Kind {
	case "unavailable":
		if doc.Receiver.Thread != nil {
			return codexReceiver{}, errCodexReceiverUnverified
		}
	case "read_only", "writable":
		if json.Unmarshal(doc.Receiver.Thread, &view.Thread) != nil || !api.ValidUUID(view.Thread) {
			return codexReceiver{}, errCodexReceiverUnverified
		}
	default:
		return codexReceiver{}, errCodexReceiverUnverified
	}
	return view, nil
}

// CodexReceiverPin reads the qualified digest shipped next to the signed release router.
func CodexReceiverPin(router string) string {
	if !filepath.IsAbs(router) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(router), "codex-receiver.sha256"))
	digest, ok := strings.CutSuffix(string(data), "\n")
	if err != nil || !ok || !api.ValidSHA256(digest) {
		return ""
	}
	return digest
}

// The caller binds this foreground to the dispatched pane and account, and
// rechecks it after resolving the native thread to the expected app conversation.
func (m *Manager) readCodexReceiver(ctx context.Context, generation string, foreground processinfo.Observation, expectedHash string) (codexReceiver, error) {
	if !api.ValidUUID(generation) || foreground.PID <= 0 || foreground.StartIdentity == "" || !api.ValidSHA256(expectedHash) || expectedHash != m.codexReceiverImage ||
		m.codexWriterDigest(ctx, foreground.Executable, foreground.PID, "") != expectedHash {
		return codexReceiver{}, errCodexReceiverUnverified
	}
	data, err := privatefile.Read(m.birthPath(generation)+".receiver", 4096)
	if err != nil {
		return codexReceiver{}, err
	}
	return parseCodexReceiver(data, generation, foreground.PID)
}
