package sessionui

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// Only the desktop chooser supplies a path. Its ticket names one reviewed byte sequence in this viewer.
type linuxAppFiles struct {
	chooser             string
	mu                  sync.Mutex
	ticket, destination string
	data                []byte
}

func linuxAppSaveChooser() string {
	for _, name := range []string{"zenity", "kdialog"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func (f *linuxAppFiles) handle(ctx context.Context, method string, params json.RawMessage, authorize func() error) (json.RawMessage, error) {
	if f.chooser == "" || !f.mu.TryLock() {
		return nil, errors.New("local file chooser unavailable")
	}
	defer f.mu.Unlock()
	if method == "client/choose-file" {
		f.ticket, f.destination, f.data = "", "", nil
		var file struct {
			Name string
			Data []byte
		}
		if json.Unmarshal(params, &file) != nil || file.Name == "" || file.Name == "." || file.Name == ".." ||
			filepath.Base(file.Name) != file.Name || len(file.Name) > 800 || file.Data == nil || len(file.Data) > 25<<20 {
			return nil, errors.New("invalid app file")
		}
		if err := authorize(); err != nil {
			return nil, err
		}
		args := []string{"--file-selection", "--save", "--confirm-overwrite", "--title=Save app file", "--filename=" + file.Name}
		if filepath.Base(f.chooser) == "kdialog" {
			start, err := filepath.Abs(file.Name)
			if err != nil {
				return nil, err
			}
			args = []string{"--title", "Save app file", "--getsavefilename", start}
		}
		out, err := exec.CommandContext(ctx, f.chooser, args...).Output()
		if err != nil {
			return json.RawMessage(`{"isError":true}`), nil
		}
		path := strings.TrimSuffix(string(out), "\n")
		if !filepath.IsAbs(path) || ctx.Err() != nil {
			return nil, errors.New("invalid local destination")
		}
		f.ticket, f.destination, f.data = api.NewUUID(), path, file.Data
		return json.Marshal(map[string]string{"ticket": f.ticket})
	}
	var selected struct{ Ticket string }
	if json.Unmarshal(params, &selected) != nil || f.ticket == "" || selected.Ticket != f.ticket {
		return nil, errors.New("no selected local destination")
	}
	path, data := f.destination, f.data
	f.ticket, f.destination, f.data = "", "", nil
	if err := authorize(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := privatefile.WriteFile(path, data); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}
