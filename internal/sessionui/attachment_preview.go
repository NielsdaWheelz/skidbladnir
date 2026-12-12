package sessionui

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type attachmentPreview struct {
	name, body, problem string
	top                 int
	cancel              context.CancelFunc
}

type attachmentPreviewRead struct {
	slot    **attachmentPreview
	preview *attachmentPreview
	body    string
	err     error
}

// A late completion belongs only to the dialog that requested it.
func (r attachmentPreviewRead) apply() {
	if *r.slot != r.preview {
		return
	}
	if r.err != nil {
		r.preview.body, r.preview.problem = "", reviewError(r.err)
		return
	}
	if r.body == "" {
		*r.slot = nil
		return
	}
	r.preview.body = r.body
}

func (v *attachmentPreview) page(title string, width int) pageContent {
	return pageContent{
		title: title + " · " + displaytext.SingleLine(v.name),
		rows:  pageTextRows(wrapped(v.body, width-2)),
	}
}

func (v *attachmentPreview) scroll(key string, width, height int) {
	if step := pageReadStep(key, height-pageBody); step != 0 {
		last := max(0, len(wrapped(v.body, width-2))-1)
		v.top = min(max(0, min(v.top, last)+step), last)
	}
}

func (p *passageView) previewAttachment(part passageAttachment) tea.Cmd {
	local := p.attachmentPath(part)
	target, epoch := p.latest.Target, p.latest.Epoch
	if q := p.attachmentPicker.queue; q != nil {
		target, epoch = &q.target, q.epoch
	}
	online := p.workCurrent && p.latest.Activity != "offline" && p.latestFailure == "" && target != nil
	client, ref := p.client, p.ref
	environment := p.latest.EnvironmentID
	if local != "" && environment == "" {
		// A cold journal already owns this local copy. Expiry still applies.
		environment = part.StashEnvironment
	}
	stashErr := part.stashUsable(environment, time.Now())
	return readAttachmentPreview(p.ctx, &p.attachmentPreview, part.Descriptor, func(ctx context.Context, dst string) error {
		if stashErr != nil {
			return stashErr
		}
		if local != "" {
			if part.CacheID != "" && !api.ValidUUID(part.CacheID) {
				return errors.New("invalid attachment snapshot")
			}
			info, err := os.Stat(local)
			if err != nil || !info.Mode().IsRegular() || info.Size() != int64(part.Descriptor.Length) {
				return errors.New("attachment changed or unavailable")
			}
			f, err := os.Open(local)
			if err != nil {
				return errors.New("attachment unavailable")
			}
			defer f.Close()
			return privatefile.WriteStream(dst, func(out io.Writer) error {
				_, err := io.Copy(out, io.LimitReader(f, int64(part.Descriptor.Length)+1))
				return err
			})
		}
		if part.Source.Action == "" {
			return errors.New("attachment snapshot unavailable")
		}
		if !online {
			return errors.New("reconnect to preview")
		}
		return privatefile.WriteStream(dst, func(out io.Writer) error {
			err := client.ReadAttachmentPreview(ctx, ref, *target, epoch, part.Source, part.Descriptor, out)
			var failure *fleetclient.Failure
			if errors.As(err, &failure) && failure.Code == "unavailable" {
				return errors.New("reconnect to preview")
			}
			return err
		})
	})
}

// Keep all parser and viewer input in a private scratch directory. The original
// name supplies a format hint only. Check the complete selected bytes first.
func readAttachmentPreview(parent context.Context, slot **attachmentPreview, part api.ReviewAttachment, snapshot func(context.Context, string) error) tea.Cmd {
	ctx, cancel := context.WithCancel(parent)
	v := &attachmentPreview{name: part.Name, body: "opening preview…", cancel: cancel}
	*slot = v
	return func() tea.Msg {
		defer cancel()
		body, err := inspectAttachment(ctx, part, snapshot)
		return attachmentPreviewRead{slot, v, body, err}
	}
}

func inspectAttachment(ctx context.Context, part api.ReviewAttachment, snapshot func(context.Context, string) error) (string, error) {
	if !part.ValidQuestionFile() && !part.Valid("Claude") {
		return "", errors.New("invalid attachment")
	}
	dir, err := os.MkdirTemp("", "skid-attachment-preview-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, part.Name)
	read, finish := context.WithTimeout(ctx, 2*time.Minute)
	err = snapshot(read, path)
	finish()
	if err != nil {
		return "", err
	}
	f, err := privatefile.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, int64(part.Length)+1))
	if err != nil || n != int64(part.Length) || hex.EncodeToString(h.Sum(nil)) != part.SHA256 {
		return "", errors.New("attachment changed · preview unavailable")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return renderAttachment(ctx, f, part)
}

const attachmentTextLimit = 32 << 10

func attachmentText(text string, clipped bool) string {
	if len(text) > attachmentTextLimit {
		at := attachmentTextLimit
		for !utf8.RuneStart(text[at]) {
			at--
		}
		text, clipped = text[:at], true
	}
	if clipped {
		return "preview truncated · showing beginning\n" + text
	}
	if text == "" {
		return "no text in preview"
	}
	return text
}

func renderAttachment(ctx context.Context, file *os.File, part api.ReviewAttachment) (string, error) {
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		return "", err
	}
	mime := http.DetectContentType(header[:n])
	// Private copies have opaque names and users may pick extensionless files.
	// Prefer an identified native format to a misleading suffix.
	name := part.Name
	switch mime {
	case "image/png", "image/gif", "image/jpeg", "image/webp", "image/bmp", "application/pdf":
		name = "part." + strings.SplitN(mime, "/", 2)[1]
	}
	text, clipped, pin, err := workdir.InspectFile(file, name, nil)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(mime, "text/html") {
		return attachmentText(text, clipped), nil
	}
	// Raw HTML, markdown and SVG are terminal source. No browser, dependency
	// reader, or workspace HTML broker is reachable from this branch.
	if pin == nil {
		if mime == "application/zip" {
			return attachmentZip(file, part.Length)
		}
		return attachmentText(text, clipped), nil
	}
	ext := strings.ToLower(filepath.Ext(part.Name))
	switch pin.Kind {
	case "archive":
		if ext != ".zip" && ext != ".jar" && mime != "application/zip" {
			return "unsupported archive format", nil
		}
		return attachmentZip(file, part.Length)
	case "document":
		if visualDesktopAvailable() && (ext == ".odt" || ext == ".ods" || ext == ".odp" || ext == ".epub") {
			path := filepath.Join(filepath.Dir(file.Name()), "preview.html")
			if err := renderDesktopOffice(ctx, file.Name(), ext, path); err != nil {
				return "", err
			}
			return "", openLocalVisual(ctx, "attachment-office", part.Name, path, "")
		}
		lib, err := fleetclient.InstalledManagedLibexec()
		if err != nil {
			return "", err
		}
		read, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		// The ordinary bundled document reader bounds archive expansion and output.
		cmd := exec.CommandContext(read, filepath.Join(lib, "skid-workflow-node"), "--max-old-space-size=192", filepath.Join(lib, "skid-document-text.cjs"), file.Name(), ext, "file-preview")
		out, err := cmd.Output()
		if err != nil {
			return "document preview unavailable on this device", nil
		}
		return attachmentText(string(out), false), nil
	case "image", "audio", "video", "pdf":
		// An extension alone must never hand an HTML document or a playlist
		// to an OS-selected application.
		if strings.HasPrefix(mime, "text/") {
			return attachmentText(text, clipped), nil
		}

		if pin.Kind == "pdf" {
			if mime != "application/pdf" {
				return "unsupported document format", nil
			}
			if runtime.GOOS != "darwin" || !visualDesktopAvailable() {
				return attachmentPDFText(ctx, file.Name())
			}
			return "", openLocalVisual(ctx, "attachment-pdf", part.Name, file.Name(), "")
		}
		if !visualDesktopAvailable() {
			return fmt.Sprintf("%s · %d bytes\nvisual preview unavailable on this terminal", attachmentText(text, clipped), part.Length), nil
		}
		if pin.Kind == "image" {
			lib, err := fleetclient.InstalledManagedLibexec()
			if err != nil {
				return "", err
			}
			// Ordinary file attachments may exceed image limits. The intake
			// inspector owns supported formats and the cumulative frame budget.
			read, stop := context.WithTimeout(ctx, 30*time.Second)
			err = exec.CommandContext(read, filepath.Join(lib, "skid-image-prepare"), "--inspect", file.Name()).Run()
			stop()
			if err != nil {
				return "image viewer unavailable for this format or size", nil
			}
			if runtime.GOOS == "darwin" {
				return "", openLocalVisual(ctx, "attachment-image", part.Name, file.Name(), "")
			}
		}
		return "", openAttachmentMedia(ctx, file, part.Name, *pin)
	default:
		return attachmentText(text, clipped), nil
	}
}

// Poppler is optional on headless and Linux desktops. Bound pages, wall time,
// and output even for PDFs with no useful text.
func attachmentPDFText(ctx context.Context, path string) (string, error) {
	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(read, "pdftotext", "-f", "1", "-l", "32", "-enc", "UTF-8", path, "-")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "pdf text viewer unavailable on this terminal", nil
	}
	data, err := io.ReadAll(io.LimitReader(out, attachmentTextLimit+1))
	if len(data) > attachmentTextLimit || err != nil {
		cancel()
	}
	done := cmd.Wait()
	if err != nil || done != nil && len(data) <= attachmentTextLimit {
		return "pdf text preview unavailable", nil
	}
	return "pdf text · first 32 pages at most\n" + attachmentText(string(data), false), nil
}

// The browser sees a fixed image or media element. Its only permitted resource
// is the embedded data. It cannot resolve references to a site or local file.
func openAttachmentMedia(ctx context.Context, source *os.File, title string, pin api.WorkspaceFilePreview) error {
	tag := pin.Kind
	if tag == "image" {
		tag = "img"
	}
	path := filepath.Join(filepath.Dir(source.Name()), "preview.html")
	if err := privatefile.WriteStream(path, func(out io.Writer) error {
		_, err := fmt.Fprintf(out, `<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; media-src data:; base-uri 'none'; form-action 'none'"><%s controls src="data:%s;base64,`, tag, pin.MediaType)
		if err != nil {
			return err
		}
		enc := base64.NewEncoder(base64.StdEncoding, out)
		if _, err := io.Copy(enc, io.NewSectionReader(source, 0, pin.Length)); err != nil {
			return err
		}
		if err := enc.Close(); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, `"></%s>`, tag)
		return err
	}); err != nil {
		return err
	}
	return openLocalVisual(ctx, "attachment-rendered", title, path, "")
}

func attachmentZip(file *os.File, size int) (string, error) {
	// Bound the number of headers before archive/zip allocates their metadata.
	data, err := io.ReadAll(io.NewSectionReader(file, 0, int64(size)))
	if err != nil {
		return "", err
	}
	if bytes.Count(data, []byte("PK\x01\x02")) > 2048 {
		return "archive exceeds the 2,048-entry preview limit", nil
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "unsupported or invalid zip archive", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d archive entries", len(z.File))
	for _, member := range z.File {
		fmt.Fprintf(&b, "\n%s · %d bytes", displaytext.SingleLine(member.Name), member.UncompressedSize64)
		if b.Len() > attachmentTextLimit {
			break
		}
	}
	return attachmentText(b.String(), false), nil
}

// Show the same order the queue edit will send. Retained originals keep
// their original source index when another row is removed.
func (p *passageView) selectedPickerFiles(picker *passageAttachmentPicker) []passageAttachment {
	if picker.question != nil && picker.question != p.answer {
		return nil
	}
	files := p.pickerFiles(picker)
	if picker.queue == nil {
		return files
	}
	return picker.queue.queueFiles(files)
}
