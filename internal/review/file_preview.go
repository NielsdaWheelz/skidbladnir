package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrFilePreview = errors.New("this file could not be previewed")

// RenderWorkingFile reads the selected revision into a private parser. Its result contains only passive markup.
func (s *Store) RenderWorkingFile(ctx context.Context, file *os.File, preview api.WorkspaceFilePreview, path string) ([]byte, error) {
	return s.parseWorkingFile(ctx, file, preview, path, preview.Kind)
}

func (s *Store) parseWorkingFile(ctx context.Context, file *os.File, preview api.WorkspaceFilePreview, path, mode string) ([]byte, error) {
	readLimit := int64(api.WorkspaceDocumentLimit)
	switch mode {
	case "markdown-images":
		readLimit = api.WorkspaceRenderedLimit
		if preview.Length > readLimit {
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
	python := filepath.Join(filepath.Dir(s.managedLibexec), "bin", "python3.12")
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-m", "skid_managed._file_preview", mode, filepath.Base(path))
	cmd.Stdin = bytes.NewReader(data)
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
