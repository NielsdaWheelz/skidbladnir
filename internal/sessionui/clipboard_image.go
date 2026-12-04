package sessionui

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

//go:embed clipboard_image.js
var readMacImage string

// Each reader runs only when the person chooses Paste clipboard image.
func viewerImageReader() string {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return ""
	}
	switch runtime.GOOS {
	case "darwin":
		if viewerClipboard() == "pasteboard" {
			return "/usr/bin/osascript"
		}
	case "linux":
		isSocket := func(name string) bool {
			info, err := os.Stat(name)
			return err == nil && info.Mode()&os.ModeSocket != 0
		}
		if display := os.Getenv("WAYLAND_DISPLAY"); display != "" {
			if !filepath.IsAbs(display) {
				display = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), display)
			}
			if path, err := exec.LookPath("wl-paste"); err == nil && isSocket(display) {
				return path
			}
		}
		if display, ok := strings.CutPrefix(strings.TrimPrefix(os.Getenv("DISPLAY"), "unix"), ":"); ok {
			number, _, _ := strings.Cut(display, ".")
			if index, err := strconv.Atoi(number); err == nil && isSocket(fmt.Sprintf("/tmp/.X11-unix/X%d", index)) {
				if path, err := exec.LookPath("xclip"); err == nil {
					return path
				}
			}
		}
	}
	return ""
}

func (p *passageView) pickClipboardImages(picker *passageAttachmentPicker, target api.ReviewTarget, epoch string, routes []fleetclient.AttachmentRoute, prior []api.ReviewAttachment) passageAttachmentPicked {
	result := passageAttachmentPicked{view: p, picker: picker, pasted: true, captureTarget: &target, epoch: epoch}
	temp, err := os.MkdirTemp("", "skid-clipboard-")
	if err != nil {
		result.err = err
		return result
	}
	defer os.RemoveAll(temp)
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	if filepath.Base(picker.imageReader) == "osascript" {
		answer, err := exec.CommandContext(ctx, picker.imageReader, "-l", "JavaScript", "-e", readMacImage, temp,
			strconv.Itoa(api.QuestionAttachmentCount), strconv.Itoa(api.ReviewFileLimit)).Output()
		switch message := strings.TrimSpace(string(answer)); {
		case err != nil:
			result.err = errors.New("could not read the local pasteboard")
		case message == "empty":
			result.err = errors.New("the clipboard has no image")
		case message == "oversize":
			result.err = errors.New("clipboard selection exceeds the file count or size limit")
		case message != "ready":
			result.err = errors.New("the clipboard changed · paste again")
		}
	} else {
		result.err = readLinuxImage(ctx, picker.imageReader, temp)
	}
	if result.err != nil {
		return result
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		result.err = err
		return result
	}
	for _, entry := range entries {
		file, err := fleetclient.PrepareReviewAttachment(ctx, filepath.Join(temp, entry.Name()), routes, prior)
		if err != nil {
			result.err = err
			break
		}
		part := passageAttachment{CacheID: newUUID(), Descriptor: file.Descriptor, FileOnly: file.FileOnly}
		part.Descriptor.Name = "pasted-image" + filepath.Ext(file.Descriptor.Name)
		if file.SourceName != "" {
			part.SourceName = "pasted-image" + filepath.Ext(entry.Name())
		}
		sealed, err := file.Snapshot(p.attachmentPath(part))
		if sealed != nil {
			_ = sealed.Close()
		}
		_ = file.Close()
		result.files = append(result.files, part)
		if err != nil {
			result.err = err
			break
		}
		prior = append(prior, part.Descriptor)
	}
	return result
}

func readLinuxImage(ctx context.Context, reader, dir string) error {
	wayland := filepath.Base(reader) == "wl-paste"
	args := []string{"-selection", "clipboard", "-out", "-target", "TARGETS"}
	if wayland {
		args = []string{"--list-types"}
	}
	raw, err := exec.CommandContext(ctx, reader, args...).Output()
	if err != nil {
		return errors.New("could not reach the local clipboard")
	}
	offers := strings.Fields(string(raw))
	for _, format := range []struct{ mime, suffix string }{
		{"image/png", ".png"}, {"image/jpeg", ".jpg"}, {"image/gif", ".gif"},
		{"image/webp", ".webp"}, {"image/bmp", ".bmp"}, {"image/x-icon", ".ico"},
	} {
		if !slices.Contains(offers, format.mime) {
			continue
		}
		args = []string{"-selection", "clipboard", "-out", "-target", format.mime}
		if wayland {
			args = []string{"--no-newline", "--type", format.mime}
		}
		cmd := exec.CommandContext(ctx, reader, args...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		file, err := os.Create(filepath.Join(dir, "001"+format.suffix))
		if err != nil {
			return err
		}
		defer file.Close()
		if err = cmd.Start(); err != nil {
			return err
		}
		size, err := io.Copy(file, io.LimitReader(stdout, api.ReviewFileLimit+1))
		_ = stdout.Close()
		if size > api.ReviewFileLimit {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return errors.New("clipboard image exceeds the 50 MiB source limit")
		}
		if err = errors.Join(err, cmd.Wait()); err != nil {
			return fmt.Errorf("could not read the clipboard image: %w", err)
		}
		return nil
	}
	return errors.New("the clipboard has no supported image")
}
