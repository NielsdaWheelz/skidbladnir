package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

var ErrFilePreview = errors.New("this file could not be previewed")

func (s *Store) DecodeFileText(ctx context.Context, data []byte, clipped bool) (*workdir.FileText, error) {
	select {
	case s.documentReaders <- struct{}{}:
		defer func() { <-s.documentReaders }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	size := "complete"
	if clipped {
		size = "partial"
	}
	cmd := exec.CommandContext(ctx, filepath.Join(s.managedLibexec, "skid-workflow-node"),
		"--max-old-space-size=192", filepath.Join(s.managedLibexec, "skid-document-text.cjs"), "-", size, "source-preview")
	cmd.Stdin = bytes.NewReader(data)
	result, err := cmd.Output()
	var text *workdir.FileText
	if err != nil || json.Unmarshal(result, &text) != nil {
		return nil, ErrFilePreview
	}
	return text, nil
}

// RenderWorkingFile reads the selected revision into a private parser. Its result contains only passive markup.
func (s *Store) RenderWorkingFile(ctx context.Context, file *os.File, preview api.WorkspaceFilePreview, path string, text *workdir.FileText) ([]byte, error) {
	return s.parseWorkingFile(ctx, file, preview, path, preview.Kind, text)
}

func (s *Store) parseWorkingFile(ctx context.Context, file *os.File, preview api.WorkspaceFilePreview, path, mode string, text *workdir.FileText) ([]byte, error) {
	readLimit := int64(api.WorkspaceDocumentLimit)
	switch mode {
	case "markdown-images":
		readLimit = api.WorkspaceRenderedLimit
		if text == nil && preview.Length > readLimit {
			return nil, ErrOversize
		}
	case "markdown", "html", "table", "mermaid", "text":
		readLimit = (1 << 20) + 1
	case "font":
		if preview.Length > 10<<20 {
			return nil, ErrOversize
		}
	default:
		if preview.Length > api.WorkspaceDocumentLimit {
			return nil, ErrOversize
		}
	}
	select {
	case s.documentReaders <- struct{}{}:
		defer func() { <-s.documentReaders }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	python := filepath.Join(filepath.Dir(s.managedLibexec), "bin", "python3.12")
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-m", "skid_managed._file_preview", mode, filepath.Base(path))
	if text != nil {
		if text.Clipped {
			cmd.Args = append(cmd.Args, "partial", strconv.FormatInt(preview.Length, 10))
		} else {
			cmd.Args = append(cmd.Args, "complete")
		}
		cmd.Stdin = strings.NewReader(text.Text)
	} else {
		source := io.NewSectionReader(file, 0, preview.Length)
		data, err := io.ReadAll(io.LimitReader(source, readLimit))
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, _ = h.Write(data)
		if _, err := io.Copy(h, source); err != nil {
			return nil, err
		}
		if hex.EncodeToString(h.Sum(nil)) != preview.Revision {
			return nil, ErrStale
		}
		cmd.Stdin = bytes.NewReader(data)
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	result, readErr := io.ReadAll(io.LimitReader(pipe, api.WorkspaceRenderedLimit+1))
	if readErr != nil || len(result) > api.WorkspaceRenderedLimit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if readErr != nil {
			return nil, readErr
		}
		return nil, ErrOversize
	}
	if err := cmd.Wait(); err == nil {
		return result, nil
	}
	return nil, ErrFilePreview
}
