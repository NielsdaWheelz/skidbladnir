package sessionui

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

//go:embed window_portal.py
var windowPortal string

func localWindowPicker() string {
	if runtime.GOOS == "darwin" {
		return localDesktopHelper("skid-file-preview")
	}
	if runtime.GOOS != "linux" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return ""
	}
	display := os.Getenv("WAYLAND_DISPLAY")
	if display == "" || os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return ""
	}
	if !filepath.IsAbs(display) {
		display = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), display)
	}
	info, err := os.Stat(display)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return ""
	}
	if info, err = os.Stat("/usr/bin/python3"); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
		return "/usr/bin/python3"
	}
	return ""
}

// The native picker writes into a fresh local directory. The returned open file
// owns the selected bytes even after a later choice or a change of window title.
func captureWindow(ctx context.Context, picker string) (*fleetclient.ReviewAttachmentFile, error) {
	dir, err := os.MkdirTemp("", "skid-window-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "window.png")
	args := []string{"capture-window", path}
	if runtime.GOOS == "linux" {
		args = []string{"-I", "-c", windowPortal, path}
	}
	cmd := exec.CommandContext(ctx, picker, args...)
	// EOF dismisses the OS picker even if the client is killed before its cleanup can run.
	lifetime, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer lifetime.Close()
	raw, err := cmd.Output()
	var failure *exec.ExitError
	if ctx.Err() != nil || errors.As(err, &failure) && failure.ExitCode() == 2 {
		return nil, errors.New("window capture canceled")
	}
	if err != nil {
		if errors.As(err, &failure) && failure.ExitCode() == 3 {
			return nil, errors.New("this desktop does not offer a single-window capture")
		}
		return nil, errors.New("the desktop could not capture the selected window")
	}
	var source api.CapturedWindow
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, errors.New("could not read the selected window's source")
	}
	if info, err := os.Stat(path); err == nil && info.Size() > api.ReviewImageLimit {
		// Re-encode the selected frame, keeping its dimensions and its original source.
		// Both native readers already constrain the image to 2560 by 1600.
		path, err = compressWindow(path)
		if err != nil {
			return nil, errors.New("captured image is too large to attach")
		}
	}
	file, err := fleetclient.OpenReviewAttachment(path, "image")
	if err != nil {
		return nil, errors.New("captured image could not be attached")
	}
	name, title := []rune(source.AppName), []rune(source.WindowTitle)
	source.AppName = string(name[:min(len(name), 255)])
	source.WindowTitle = string(title[:min(len(title), 1000)])
	file.Descriptor.Window = source
	return file, nil
}

func compressWindow(path string) (string, error) {
	input, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer input.Close()
	bitmap, err := png.Decode(input)
	if err != nil {
		return "", err
	}
	name := filepath.Join(filepath.Dir(path), "window.jpg")
	output, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	return name, errors.Join(jpeg.Encode(output, bitmap, &jpeg.Options{Quality: 90}), output.Close())
}

func attachmentLabel(a api.ReviewAttachment) string {
	label := a.Name
	for _, provenance := range []string{a.Window.AppName, a.Window.WindowTitle} {
		if line := strings.TrimSpace(displaytext.SingleLine(provenance)); line != "" {
			label += " · " + line
		}
	}
	return label
}

func (p *passageView) offerWindowCapture(picker *passageAttachmentPicker) {
	if !slices.Contains(p.latest.Capabilities, api.ReviewAttachmentsCapability) ||
		picker.question == nil && !slices.Contains(p.composerAttachmentTypes(), "image/png") {
		return
	}
	if program := localWindowPicker(); program != "" {
		picker.windowPicker = program
		picker.choices = append(picker.choices, "window")
	}
}

func (m *model) captureInitialWindow() tea.Cmd {
	p := m.form.send
	scope, _ := m.retainedScope()
	if scope.machine == "" || m.form.retained != nil {
		p.notice = "choose a destination for the initial message"
		return nil
	}
	if len(p.files) >= api.ReviewAttachmentCount {
		p.notice = "attachment limit reached"
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	p.waiting, p.captureCancel, p.notice = true, cancel, "choose a window in the system picker"
	cwd, program := m.newThreadCWD(), p.windowPicker
	return func() tea.Msg {
		defer cancel()
		event := draftPromptRead{owner: p, captureScope: scope, captureCWD: cwd}
		file, err := captureWindow(ctx, program)
		if err != nil {
			event.problem = err.Error()
		} else {
			event.file = file
		}
		return event
	}
}

func (p *passageView) pickWindow(picker *passageAttachmentPicker) tea.Cmd {
	if p.latest.Target == nil {
		return nil
	}
	target, epoch := *p.latest.Target, p.latest.Epoch
	ctx, cancel := context.WithCancel(p.ctx)
	picker.cancelCapture, picker.loading = cancel, true
	p.notice = "choose a window in the system picker"
	return func() tea.Msg {
		defer cancel()
		event := passageAttachmentPicked{view: p, picker: picker, captureTarget: &target, epoch: epoch}
		file, err := captureWindow(ctx, picker.windowPicker)
		if err != nil {
			event.err = err
			return event
		}
		defer file.Close()
		part := passageAttachment{CacheID: newUUID(), Descriptor: file.Descriptor}
		event.files = []passageAttachment{part}
		sealed, err := file.Snapshot(p.attachmentPath(part))
		if err != nil {
			event.err = errors.New("could not keep the selected window image")
		} else {
			_ = sealed.Close()
		}
		return event
	}
}
