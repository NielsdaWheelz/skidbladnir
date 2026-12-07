package fleetclient

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

// AttachmentRoute describes one possible delivery at the time of selection.
// Actual upload still checks the current route against the chosen descriptor.
type AttachmentRoute struct {
	Provider, Operation string
	Types               []string
}

const fileMediaType = "application/octet-stream"

var stillMediaTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}
var errSelectionDoesNotFit = errors.New("this attachment does not fit the selected route")

func selectionFailure(err error) Result {
	switch {
	case errors.Is(err, review.ErrImageHelper):
		return Failed("AttachmentPreparationUnavailable", "not_sent")
	case errors.Is(err, errSelectionDoesNotFit):
		return Failed("ReviewAttachmentLimit", "not_sent")
	default:
		return Failed("invalid_attachment", "not_sent")
	}
}

func QuestionAttachmentRoute() AttachmentRoute {
	return AttachmentRoute{Operation: "question", Types: append(slices.Clone(stillMediaTypes), fileMediaType)}
}

// An initial prompt has no live writer yet. The new writer verifies this
// provisional selection against its qualified offers before the first send.
func InitialAttachmentRoute(provider string) AttachmentRoute {
	types := append(slices.Clone(stillMediaTypes), fileMediaType)
	if strings.EqualFold(provider, "Claude") {
		types = append(types, "application/pdf")
	}
	return AttachmentRoute{Provider: provider, Operation: "send", Types: types}
}

func (route AttachmentRoute) room(mime string, previous []api.ReviewAttachment) int {
	if !slices.Contains(route.Types, mime) || len(previous) >= api.ReviewAttachmentCount {
		return 0
	}
	for _, part := range previous {
		if !slices.Contains(route.Types, part.MediaType) {
			return 0
		}
	}
	kind, limit := "image", api.ReviewImageLimit
	switch mime {
	case fileMediaType:
		kind, limit = "file", api.ReviewFileLimit
	case "application/pdf":
		kind, limit = "document", api.ReviewClaudeMediaLimit
	}
	parts := append(slices.Clone(previous), api.ReviewAttachment{Kind: kind})
	// Use the same monotone byte and wire checks as final dispatch. Search for
	// the first size that cannot fit; encoded bytes round every three bytes.
	return sort.Search(limit, func(i int) bool {
		parts[len(previous)].Length = i + 1
		return api.ReviewAttachmentLimitError(route.Provider, parts) != "" ||
			route.Operation != "question" && !api.ReviewAttachmentFitsFrame(route.Provider, route.Operation, parts)
	})
}

func selectedMime(header []byte) string {
	if len(header) >= 16 && string(header[4:8]) == "ftyp" {
		// The generic major brand mif1 can carry AVIF or a timed sequence.
		end := min(uint64(binary.BigEndian.Uint32(header[:4])), uint64(len(header)))
		mime := ""
		for i := uint64(8); i+4 <= end; i += 4 {
			if i == 12 { // minor version
				continue
			}
			switch string(header[i : i+4]) {
			case "avif", "avis":
				return "image/avif"
			case "hevc", "hevx", "msf1", "hevm", "hevs":
				mime = "image/heif-sequence"
			case "heic", "heix", "mif1", "heim", "heis":
				if mime == "" {
					mime = "image/heif"
				}
			}
		}
		if mime != "" {
			return mime
		}
	}
	return http.DetectContentType(header)
}

// PrepareReviewAttachment selects the actual bytes once. FileOnly applies to
// a photo or PDF which can only be supplied as its original, path-backed file.
func PrepareReviewAttachment(ctx context.Context, path string, routes []AttachmentRoute, previous []api.ReviewAttachment) (*ReviewAttachmentFile, error) {
	file, err := OpenReviewAttachment(path, "file")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.selected(ctx, routes, previous, false)
}

// PrepareInitialAttachment chooses a single portable payload for every selected initial destination.
func PrepareInitialAttachment(ctx context.Context, path string, routes []AttachmentRoute, previous []api.ReviewAttachment) (*ReviewAttachmentFile, error) {
	f, err := OpenReviewAttachment(path, "file")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.selected(ctx, routes, previous, true)
}

func (file *ReviewAttachmentFile) selected(ctx context.Context, routes []AttachmentRoute, previous []api.ReviewAttachment, all bool) (*ReviewAttachmentFile, error) {
	dir, err := os.MkdirTemp("", "skid-attachment-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, "source")
	sealed, err := file.Snapshot(source)
	if err != nil {
		return nil, err
	}
	if err := sealed.prepare(ctx, source, dir, routes, previous, all); err != nil {
		sealed.Close()
		return nil, err
	}
	return sealed, nil
}

func (file *ReviewAttachmentFile) resolve(ctx context.Context, routes []AttachmentRoute, previous []api.ReviewAttachment) error {
	if !file.automatic {
		return nil
	}
	sealed, err := file.selected(ctx, routes, previous, false)
	if err != nil {
		return err
	}
	file.Close()
	*file = *sealed
	return nil
}

func (request Request) selectedAttachments(ctx context.Context, routes []AttachmentRoute) ([]api.ReviewAttachment, error) {
	var parts []api.ReviewAttachment
	for _, file := range request.Attachments {
		if err := file.resolve(ctx, routes, parts); err != nil {
			return nil, err
		}
		parts = append(parts, file.Descriptor)
	}
	return parts, nil
}

func (file *ReviewAttachmentFile) prepare(ctx context.Context, source, dir string, routes []AttachmentRoute, previous []api.ReviewAttachment, all bool) error {
	var header [512]byte
	n, err := file.file.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		return err
	}
	mime := selectedMime(header[:n])
	var info review.ImageFacts
	budget := func(t string) int {
		var room int
		for i, route := range routes {
			available := route.room(t, previous)
			if info.Frames > 1 && strings.HasPrefix(t, "image/") && strings.EqualFold(route.Provider, "Codex") && route.Operation != "question" {
				available = 0 // The native visual input flattens animations.
			}
			if all && i > 0 {
				room = min(room, available)
			} else {
				room = max(room, available)
			}
		}
		return room
	}
	part := &file.Descriptor
	image := strings.HasPrefix(mime, "image/")
	convertible := slices.Contains(stillMediaTypes, mime) || mime == "image/heif"
	jpegRoom, pngRoom := budget("image/jpeg"), budget("image/png")
	var helper string
	if convertible && (budget(mime) > 0 || jpegRoom > 0 || pngRoom > 0) {
		lib, err := InstalledManagedLibexec()
		if err != nil {
			return fmt.Errorf("%w: %w", review.ErrImageHelper, err)
		}
		helper = filepath.Join(lib, "skid-image-prepare")
		info, err = review.ReadImageFacts(ctx, helper, file.file)
		if err != nil {
			return err
		}
		// AVIF and time-based containers can also carry the generic HEIF brand.
		if info.MediaType != mime && !(mime == "image/heif" && info.MediaType == "image/heic") {
			info = review.ImageFacts{}
		}
		if info.Frames > 0 && slices.Contains(stillMediaTypes, mime) {
			fits := part.Length <= budget(mime)
			valid, err := file.checkImageData(ctx, helper, source, mime, info, fits)
			if err != nil {
				return err
			}
			if !valid {
				info = review.ImageFacts{}
			} else if fits {
				part.MediaType, part.Kind, part.Animated = mime, "image", info.Frames > 1
				return nil
			}
		}
	}
	if mime == "application/pdf" && part.Length <= budget(mime) {
		part.MediaType, part.Kind = mime, "document"
		return nil
	}
	if info.Frames == 1 && (jpegRoom > 0 || pngRoom > 0) && info.Width <= 64_000_000/info.Height {
		dest := filepath.Join(dir, "prepared")
		result, err := review.RunImagePrepare(ctx, helper, source, dest, strconv.Itoa(jpegRoom), strconv.Itoa(pngRoom))
		if err != nil {
			return err
		}
		if result != nil {
			var got struct {
				MediaType string `json:"mediaType"`
			}
			if json.Unmarshal(result, &got) != nil || got.MediaType != "image/jpeg" && got.MediaType != "image/png" {
				return fmt.Errorf("%w: invalid result media type", review.ErrImageHelper)
			}
			prepared, err := OpenReviewAttachment(dest, "image")
			if err != nil {
				return fmt.Errorf("%w: invalid prepared image: %w", review.ErrImageHelper, err)
			}
			if prepared.Descriptor.MediaType != got.MediaType {
				prepared.Close()
				return fmt.Errorf("%w: prepared image type differs", review.ErrImageHelper)
			}
			if prepared.Descriptor.Length <= budget(got.MediaType) {
				ext := ".jpg"
				if got.MediaType == "image/png" {
					ext = ".png"
				}
				file.SourceName = part.Name
				stem := strings.TrimSuffix(part.Name, filepath.Ext(part.Name))
				if stem == "" {
					stem = "image"
				}
				for len(stem)+len(ext) > 255 {
					_, n := utf8.DecodeLastRuneInString(stem)
					stem = stem[:len(stem)-n]
				}
				prepared.Descriptor.Name = stem + ext
				if !prepared.Descriptor.Valid("Codex") {
					prepared.Close()
					return errors.New("prepared image has an invalid name")
				}
				file.file.Close()
				file.file, file.Descriptor = prepared.file, prepared.Descriptor
				return nil
			}
			prepared.Close()
			return fmt.Errorf("%w: prepared image exceeds its offered byte room", review.ErrImageHelper)
		}
	}
	if part.Length <= budget(fileMediaType) {
		file.FileOnly = image || mime == "application/pdf"
		return nil
	}
	return errSelectionDoesNotFit
}

// Keep the data check within the preparation budget. A supported original
// outside that budget can pass its container inspection without a raster copy.
func (file *ReviewAttachmentFile) checkImageData(ctx context.Context, helper, source, mime string, info review.ImageFacts, fits bool) (bool, error) {
	if info.Frames > 1 && mime != "image/gif" && mime != "image/png" && mime != "image/webp" {
		return false, nil
	}
	if info.Width > 64_000_000/info.Height/info.Frames {
		return true, nil
	}
	// Image I/O recovers some incomplete JPEG scans and damaged PNG chunks.
	// Use their standard readers once for a bounded still, before promotion or conversion.
	reader := io.NewSectionReader(file.file, 0, int64(file.Descriptor.Length))
	if info.Frames == 1 {
		switch mime {
		case "image/jpeg":
			_, err := jpeg.Decode(reader)
			return err == nil, nil
		case "image/png":
			_, err := png.Decode(reader)
			return err == nil, nil
		}
	}
	if !fits {
		return true, nil // A derivative must pass its own decoder.
	}
	data, err := review.RunImagePrepare(ctx, helper, "--inspect", source)
	return data != nil, err
}

// InstalledManagedLibexec resolves helpers beside this exact installed client.
func InstalledManagedLibexec() (string, error) {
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
