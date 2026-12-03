package sessionui

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func readMarkdownEditorFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, api.WorkspaceMarkdownWireLimit+1))
	if len(raw) > api.WorkspaceMarkdownWireLimit {
		return nil, fmt.Errorf("edited markdown exceeds the %d byte request limit", api.WorkspaceMarkdownWireLimit)
	}
	return raw, err
}

// Each local edit has its own action id. Only an applied receipt can remove
// the corresponding changed copy, including after reopening the managed reader.
func (p *passageView) markdownCopyFolder(workspace, path string) string {
	key := sha256.Sum256([]byte(p.ref.Handle() + "\x00" + workspace + "\x00" + path))
	return filepath.Join(p.stateDir, "markdown-edits", fmt.Sprintf("%x", key[:16]))
}

func (p *passageView) reopenMarkdown() tea.Cmd {
	m := p.diff
	pin := m.book.page.FilePreview
	if pin == nil || pin.Kind != "markdown" || m.markdownPath() == "" {
		return nil
	}
	folder := p.markdownCopyFolder(m.workspace, m.markdownPath())
	entries, _ := os.ReadDir(folder)
	m.markdownRecovery = ""
	var latest time.Time
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name(), filepath.Base(m.request.File.Path))
		if f, err := os.Stat(path); err == nil && f.ModTime().After(latest) {
			m.markdownRecovery, latest = path, f.ModTime()
		}
	}
	if resume := m.markdownResume; resume != nil {
		if pin.Revision == resume.revision && p.canWriteMarkdown() {
			_, cmd := p.markdownKey("t")
			return cmd
		}
		m.markdownResume = nil
	}
	return nil
}
