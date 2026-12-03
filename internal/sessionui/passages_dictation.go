package sessionui

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	tea "charm.land/bubbletea/v2"
)

// The helper reads one finish command and emits a recording acknowledgment and a transcript.
type speechCapture struct {
	cancel    context.CancelFunc
	control   *os.File
	events    chan passageDictation
	recording bool
	finishing bool
}

type passageDictation struct {
	view      *passageView
	capture   *speechCapture
	Recording bool
	Text      string
	Error     string
}

func localDesktopHelper(name string) string {
	if runtime.GOOS != "darwin" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return ""
	}
	lib, err := installedManagedLibexec()
	if err != nil {
		return ""
	}
	path := filepath.Join(lib, name)
	if file, err := os.Stat(path); err == nil && file.Mode().IsRegular() && file.Mode().Perm()&0o111 != 0 {
		return path
	}
	return ""
}

func installedManagedLibexec() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "managed", "libexec"), nil
}

func (p *passageView) cancelDictation() {
	if active := p.speech; active != nil {
		active.cancel()
		p.speech = nil
		p.notice = "dictation canceled"
	}
}

func (p *passageView) startDictation() tea.Cmd {
	ctx, cancel := context.WithCancel(p.ctx)
	r, w, err := os.Pipe()
	if err != nil {
		cancel()
		p.notice = "could not start the local speech recorder"
		return nil
	}
	active := &speechCapture{cancel: cancel, control: w, events: make(chan passageDictation, 2)}
	p.speech = active
	helper := p.speechHelper
	go func() {
		defer cancel()
		defer r.Close()
		defer w.Close()
		result := passageDictation{view: p, capture: active}
		defer func() { active.events <- result }()
		dir, err := os.MkdirTemp("", "skid-dictation-")
		if err != nil {
			result.Error = "could not create a temporary recording"
			return
		}
		defer os.RemoveAll(dir)
		cmd := exec.CommandContext(ctx, helper, "dictate", filepath.Join(dir, "recording.wav"))
		cmd.Stdin = r
		out, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			result.Error = "could not start local speech"
			return
		}
		reader := json.NewDecoder(out)
		err = reader.Decode(&result)
		if err == nil && result.Recording {
			active.events <- result
			result = passageDictation{view: p, capture: active}
			err = reader.Decode(&result)
		}
		if err != nil && err != io.EOF {
			cancel()
		}
		if cmd.Wait() != nil || err != nil {
			result.Error = "local dictation stopped"
		} else if result.Error == "" && result.Text == "" {
			result.Error = "no speech recognized"
		}
	}()
	return func() tea.Msg { return <-active.events }
}
