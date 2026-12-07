package sessionui

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// A result updates only the dialog which issued the read. There is no selection
// by pathname and no transition from a failed open back to confirmation.
type linkedFileView struct {
	attachmentPreview
	ctx    context.Context
	client *fleetclient.Client
	source fleetclient.LinkedFileSource
	pin    *api.LinkedFilePage
	host   string
	text   *linkedText
}

type linkedFileRead struct {
	view *linkedFileView
	text *linkedText
	pin  *api.LinkedFilePage
	body string
	err  error
}

func newLinkedFile(ctx context.Context, c *fleetclient.Client, source fleetclient.LinkedFileSource) (*linkedFileView, tea.Cmd) {
	ctx, cancel := context.WithCancel(ctx)
	v := &linkedFileView{attachmentPreview: attachmentPreview{name: source.Link.Label, body: "locating file…", cancel: cancel}, ctx: ctx, client: c, source: source, host: source.Machine}
	for _, m := range c.Machines() {
		if m.Handle == source.Machine {
			v.host = m.Label
			break
		}
	}
	return v, func() tea.Msg {
		pin, err := source.Select(ctx, c)
		return linkedFileRead{view: v, pin: &pin, err: err}
	}
}

func (v *linkedFileView) accept(r linkedFileRead) {
	if r.view != v || v.ctx.Err() != nil {
		return
	}
	v.top, v.problem = 0, ""
	if r.err != nil {
		v.body = ""
		v.pin = nil
		var failure *fleetclient.Failure
		if errors.As(r.err, &failure) {
			switch failure.Code {
			case "LinkedFileChanged", "ReviewStale":
				v.problem = "file or message changed · select it again"
				return
			case "LinkedFileUnavailable", "AppHistoryUnavailable":
				v.problem = "file or source message unavailable"
				return
			}
		}
		v.problem = reviewError(r.err)
		return
	}
	v.pin, v.body, v.text = r.pin, r.body, r.text
	if v.text != nil {
		v.showText(0)
	}
	if r.pin != nil {
		v.body = v.host + "\n" + r.pin.DisplayPath
	}
}

func (v *linkedFileView) open() tea.Cmd {
	if v.pin == nil {
		return nil
	}
	pin := *v.pin
	v.pin = nil
	v.body = "opening verified file…"
	return func() tea.Msg {
		r := linkedFileRead{view: v}
		r.body, r.err = v.inspect(pin, &r.text)
		return r
	}
}

func (v *linkedFileView) inspect(pin api.LinkedFilePage, source **linkedText) (string, error) {
	dir, err := os.MkdirTemp("", "skid-linked-file-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "snapshot")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	page, err := v.source.Read(v.ctx, v.client, pin, f)
	if err != nil {
		return "", err
	}
	title := filepath.Base(pin.DisplayPath)
	switch page.Kind {
	case "text":
		return "", v.retainText(path, page.Length, source)
	case "pdf":
		if runtime.GOOS != "darwin" || !visualDesktopAvailable() {
			return attachmentPDFText(v.ctx, path)
		}
		err = openLocalVisual(v.ctx, "attachment-pdf", title, path, "")
	case "rendered":
		if runtime.GOOS != "darwin" || !visualDesktopAvailable() {
			return "", v.reportText(f, source)
		}
		report := filepath.Join(dir, "report.html")
		if err = os.Rename(path, report); err == nil {
			err = openLocalVisual(v.ctx, "attachment-rendered", title, report, "")
		}
	case "image", "audio", "video":
		if !visualDesktopAvailable() {
			return fmt.Sprintf("%s · %d bytes\nvisual preview unavailable on this terminal", page.MIMEType, page.Length), nil
		}
		// Only an inert embedded media element sees the verified bytes.
		if !strings.HasPrefix(page.MIMEType, page.Kind+"/") || strings.ContainsAny(page.MIMEType, "\"'<>&; \r\n") {
			return "", errors.New("unsupported media type")
		}
		err = openAttachmentMedia(v.ctx, f, title, api.WorkspaceFilePreview{Kind: page.Kind, MediaType: page.MIMEType, Length: page.Length})
	default:
		return "", errors.New("unsupported file preview")
	}
	return "preview closed", err
}

type linkedText struct {
	file       *os.File
	size, part int64
}

// The detached copy can be unlinked as soon as this read descriptor is held.
// Closing the dialog (including a late completion) releases the descriptor.
func (v *linkedFileView) retainText(path string, size int64, out **linkedText) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	context.AfterFunc(v.ctx, func() { f.Close() })
	*out = &linkedText{file: f, size: size}
	return nil
}

func (v *linkedFileView) showText(delta int64) {
	t := v.text
	if t == nil {
		return
	}
	v.problem = ""
	const block = 32 << 10
	if t.size == 0 {
		v.body = "empty file"
		return
	}
	t.part = min(max(0, t.part+delta), (t.size-1)/block)
	start := t.part * block
	buf := make([]byte, min(t.size-start, block+3))
	n, err := t.file.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		v.body, v.problem = "", "could not read file"
		return
	}
	buf = buf[:n]
	begin, end := 0, min(n, block)
	for begin < len(buf) && !utf8.RuneStart(buf[begin]) {
		begin++
	}
	for end < len(buf) && !utf8.RuneStart(buf[end]) {
		end++
	}
	if !utf8.Valid(buf[begin:end]) {
		v.body, v.problem = "", "invalid text source"
		return
	}
	v.top, v.body = 0, string(buf[begin:end])
}
func (v *linkedFileView) pagedText() bool { return v.text != nil && v.text.size > 32<<10 }

// The host has already rendered this single document. Read the body into the
// same paged text viewer used for source. Never navigate or resolve an attribute.
func (v *linkedFileView) reportText(file *os.File, source **linkedText) error {
	path := filepath.Join(filepath.Dir(file.Name()), "report.txt")
	text, err := os.Create(path)
	if err != nil {
		return err
	}
	defer text.Close()
	writer := bufio.NewWriter(text)
	reader := xml.NewDecoder(io.NewSectionReader(file, 0, api.WorkspaceRenderedLimit))
	reader.Strict = false
	reader.AutoClose, reader.Entity = xml.HTMLAutoClose, xml.HTMLEntity
	body := false
	for {
		token, err := reader.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "body":
				body = true
			case "head", "style", "script", "template":
				if err := reader.Skip(); err != nil {
					return err
				}
			case "br", "hr", "p", "pre", "h1", "h2", "h3", "h4", "h5", "h6":
				if body {
					writer.WriteByte('\n')
				}
			}
		case xml.EndElement:
			if !body {
				continue
			}
			switch t.Name.Local {
			case "body":
				body = false
			case "td", "th":
				writer.WriteString("  ")
			case "p", "div", "pre", "li", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "figcaption", "summary", "dt", "dd":
				writer.WriteByte('\n')
			}
		case xml.CharData:
			if body {
				writer.Write(t)
			}
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	size, err := text.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	return v.retainText(path, size, source)
}
