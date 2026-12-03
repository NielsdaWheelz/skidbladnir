package sessionui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The helper reads one finish command and emits a recording acknowledgment and a transcript.
type speechCapture struct {
	cancel    context.CancelFunc
	control   *os.File
	events    chan passageDictation
	recording bool
	finishing bool
	cleaning  bool
}

type passageDictation struct {
	view      *passageView
	capture   *speechCapture
	Recording bool
	Text      string
	Error     string
}

// The review belongs to one editor. Cleanup also binds the text and selection it used.
type dictationDraft struct {
	owner                   *[]api.ReviewSegment
	segments                []api.ReviewSegment
	start, end              int
	epoch, editor, original string
}

func (p *passageView) ownsDictation() bool {
	d := p.speechDraft
	owner, _ := p.editorText()
	return d != nil && d.owner == owner && d.epoch == p.latest.Epoch && d.editor == p.local.ID
}

func (p *passageView) sameCleanupSelection() bool {
	d := p.speechDraft
	start, end := p.editorRange()
	return d.start == start && d.end == end && slices.EqualFunc(d.segments, *d.owner, passageSameSegment)
}

// Only authored text goes to cleanup. A chip occupies one editor position.
func dictationExcerpt(parts []api.ReviewSegment, suffix bool) string {
	var text strings.Builder
	for _, part := range parts {
		if part.Text != nil {
			text.WriteString(*part.Text)
		} else {
			text.WriteString(" ")
		}
	}
	s := text.String()
	end := 0
	for units := 0; end < len(s); {
		var r rune
		var size int
		if suffix {
			r, size = utf8.DecodeLastRuneInString(s[:len(s)-end])
		} else {
			r, size = utf8.DecodeRuneInString(s[end:])
		}
		units += utf16.RuneLen(r)
		if units > 1024 {
			break
		}
		end += size
	}
	if suffix {
		return s[len(s)-end:]
	}
	return s[:end]
}

func (p *passageView) dictationHint() []string {
	hint := "c  clean transcript and nearby draft text on this mac"
	if p.speechDraft != nil && p.speechText != p.speechDraft.original {
		hint = "r  restore original transcript"
	}
	return wrapped(hint, max(1, p.textW))
}

func (p *passageView) cleanDictation() tea.Cmd {
	d := p.speechDraft
	d.segments = slices.Clone(*d.owner)
	d.start, d.end = p.editorRange()
	before, tail := passageSplit(d.segments, d.start)
	selected, after := passageSplit(tail, d.end-d.start)
	request, err := json.Marshal(map[string]string{
		"transcript": d.original, "before": dictationExcerpt(before, true),
		"selected": dictationExcerpt(selected, false), "after": dictationExcerpt(after, false),
	})
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(p.ctx, 60*time.Second)
	active := &speechCapture{cancel: cancel, cleaning: true}
	p.speech = active
	helper := p.speechHelper
	return func() tea.Msg {
		defer cancel()
		result := passageDictation{view: p, capture: active}
		cmd := exec.CommandContext(ctx, helper, "cleanup")
		cmd.Stdin = bytes.NewReader(request)
		output, err := cmd.Output()
		if err != nil || json.Unmarshal(output, &result) != nil || (result.Error == "" && (strings.TrimSpace(result.Text) == "" || !api.ValidPromptText(result.Text))) {
			result.Error = "local cleanup unavailable"
		}
		return result
	}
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
		if active.cleaning {
			p.notice = "cleanup canceled · original retained"
		} else {
			p.speechDraft = nil
			p.notice = "dictation canceled"
		}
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
	owner, _ := p.editorText()
	p.speechDraft = &dictationDraft{owner: owner, epoch: p.latest.Epoch, editor: p.local.ID}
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
