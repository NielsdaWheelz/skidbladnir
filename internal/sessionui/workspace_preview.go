package sessionui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/workspacehtml"
)

type filePreviewClosed struct {
	operation statusOperation
	view      *checkoutDiff
	err       error
}

func localDesktopHelper(name string) string {
	if runtime.GOOS != "darwin" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return ""
	}
	lib, err := fleetclient.InstalledManagedLibexec()
	if err != nil {
		return ""
	}
	path := filepath.Join(lib, name)
	if file, err := os.Stat(path); err == nil && file.Mode().IsRegular() && file.Mode().Perm()&0o111 != 0 {
		return path
	}
	return ""
}

func visualDesktopAvailable() bool {
	if runtime.GOOS == "darwin" {
		return localDesktopHelper("skid-file-preview") != ""
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	_, err := exec.LookPath("xdg-open")
	return err == nil
}

func (m *checkoutDiff) visualPreview() tea.Cmd {
	preview := m.book.page.FilePreview
	if m.request.Kind != "workspace-file" || m.request.File == nil || preview == nil || !visualDesktopAvailable() {
		return nil
	}
	if m.visualCancel != nil {
		m.visualCancel()
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.visualCancel = cancel
	operation := m.windowStatus().begin()
	m.visualOperation = operation
	request, pin := m.request, *preview
	return func() tea.Msg {
		defer cancel()
		dir, err := os.MkdirTemp("", "skid-file-preview-*")
		if err != nil {
			return filePreviewClosed{operation, m, err}
		}
		defer os.RemoveAll(dir)
		name := filepath.Base(request.File.Path)
		ext := strings.ToLower(filepath.Ext(name))
		nativeDoc := runtime.GOOS == "darwin" && pin.Kind == "document" && (ext == ".rtf" || ext == ".docx" || ext == ".xlsx" || ext == ".pptx")
		inspect := runtime.GOOS == "darwin" && pin.OriginalLimit() > 0 && pin.Kind != "document"
		office := (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && pin.Kind == "document" && (ext == ".odt" || ext == ".ods" || ext == ".odp" || ext == ".epub")
		original := nativeDoc || inspect || office
		rendered := pin.Rendered() && !original
		if rendered {
			name = "preview.html"
		}
		path := filepath.Join(dir, name)
		read, finish := context.WithTimeout(ctx, 2*time.Minute)
		fetch := func(path string, original bool) error {
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			err = m.client.WorkspacePreview(read, m.ref, request, pin, original, f)
			closed := f.Close()
			if err != nil {
				return err
			}
			return closed
		}
		err = fetch(path, original)
		var markdown string
		if err == nil && inspect && pin.Kind == "markdown" && pin.Assets != "" {
			markdown = filepath.Join(dir, "embedded.html")
			err = fetch(markdown, false)
		}
		finish()
		if err != nil {
			return filePreviewClosed{operation, m, err}
		}
		if ctx.Err() != nil {
			return filePreviewClosed{operation, m, ctx.Err()}
		}
		if office {
			output := filepath.Join(dir, "preview.html")
			if err := renderDesktopOffice(ctx, path, ext, output); err != nil {
				return filePreviewClosed{operation, m, err}
			}
			path = output
		}
		var documentURL string
		if pin.Kind == "html" {
			var closePreview func()
			documentURL, closePreview, err = workspacehtml.Open(ctx, name, path,
				func(read context.Context, dependency string, out io.Writer) (string, error) {
					asset := request
					asset.FileDependency = dependency
					return m.client.ReadWorkspacePreview(read, m.ref, asset, pin, false, out)
				})
			if err != nil {
				return filePreviewClosed{operation, m, err}
			}
			defer closePreview()
		}
		mode := "document"
		if office {
			mode = "office"
		} else if inspect || pin.Kind == "image" || pin.Kind == "html" {
			mode = pin.Kind
		} else if pin.Kind == "audio" || pin.Kind == "video" {
			mode = "media"
		} else if rendered {
			mode = "rendered"
		}
		if documentURL != "" {
			markdown = documentURL
		}
		err = openLocalVisual(ctx, mode, filepath.Base(request.File.Path), path, markdown)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return filePreviewClosed{operation, m, err}
	}
}

func openLocalVisual(ctx context.Context, mode, title, path, companion string) error {
	if runtime.GOOS == "darwin" {
		args := []string{mode, title, path}
		if companion != "" {
			args = append(args, companion)
		}
		return exec.CommandContext(ctx, localDesktopHelper("skid-file-preview"), args...).Run()
	}
	if (mode == "html" || mode == "html-output") && companion != "" {
		path = companion
	}
	if err := exec.CommandContext(ctx, "xdg-open", path).Run(); err != nil {
		return err
	}
	// A desktop opener can return before its viewer reads the file.
	<-ctx.Done()
	return ctx.Err()
}

// The receiving machine parses exactly the original selected by this preview.
func renderDesktopOffice(ctx context.Context, source, extension, output string) error {
	lib, err := fleetclient.InstalledManagedLibexec()
	if err != nil {
		return err
	}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	read, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(read, filepath.Join(lib, "skid-workflow-node"), "--max-old-space-size=256",
		filepath.Join(lib, "skid-document-text.cjs"), source, extension, "desktop-office")
	command.Stdout = file
	run := command.Run()
	closed := file.Close()
	if read.Err() == context.DeadlineExceeded {
		return errors.New("this document took too long to preview")
	}
	if run != nil {
		return errors.New("the local document reader could not open this file")
	}
	return closed
}
