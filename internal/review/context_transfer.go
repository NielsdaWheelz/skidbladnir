package review

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

var ErrContextStageMissing = errors.New("prepared child files are not fully staged")

var ErrContextChecksum = errors.New("context checksum failed; restart staging from offset zero")

const contextIdle = 24 * time.Hour

type contextTransfer struct {
	Citations     *api.ReviewCitationManifest `json:"citationManifest,omitempty"`
	Manifest      api.ReviewContextManifest   `json:"manifest"`
	RequestDigest string                      `json:"requestDigest,omitempty"`
	Sealed        bool                        `json:"sealed,omitempty"`
	SealedFiles   int                         `json:"sealedFiles,omitempty"`
	Canceled      bool                        `json:"canceled,omitempty"`
}

func (s *Store) contextPath(transfer, aside, action string) string {
	return filepath.Join(filepath.Dir(s.path), "review-passages", transfer, aside, action)
}

func readContext(path string) (record contextTransfer, err error) {
	b, err := privatefile.Read(path+".json", api.ReviewResponseLimit)
	if err != nil {
		return record, err
	}
	err = json.Unmarshal(b, &record)
	return record, err
}

func saveContext(path string, record contextTransfer) error {
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path+".json", b)
}

func ValidContextDestination(setup api.ReviewAsideSetup) bool {
	_, err := machine.Parse(setup.Machine)
	return err == nil && sessions.ValidSessionRef(setup.Supervisor) && filepath.IsAbs(setup.CWD) &&
		setup.Profile != "" && len(setup.Profile) <= 32 &&
		(setup.Provider == "Codex" || setup.Provider == "Claude") && setup.Account != "" &&
		len(setup.Account) <= 256 && len(setup.Model) <= 256 && len(setup.Effort) <= 32 &&
		!strings.ContainsRune(setup.CWD+setup.Model+setup.Effort, 0)
}

func validContextRange(source api.SessionRef, r *api.ReviewContextRange) bool {
	if r == nil {
		return true
	}
	if !validTarget(r.Target) || source != r.Target.Session || r.Target.Thread == "" || len(r.Candidates) == 0 {
		return false
	}
	for _, item := range r.Candidates {
		if !validContextItem(item, r.Target) {
			return false
		}
	}
	return r.Start == nil || validContextItem(*r.Start, r.Target)
}

func validContextItem(item api.ReviewSource, target api.ReviewTarget) bool {
	return !item.DisplayOnly && !item.ExportOnly && item.Kind == "item" && item.Thread == target.Thread &&
		item.NativeThread != item.Thread && len(item.NativeThread) <= 256 &&
		strings.EqualFold(item.Provider, target.Foreground.Provider) && item.Account == target.Account &&
		item.Projection > 0 &&
		item.Turn != "" && item.Item != "" && item.ItemKind != "" && item.Cutoff != ""
}

func ValidContextManifest(m api.ReviewContextManifest) bool {
	if !api.ValidUUID(m.ActionID) || m.Source != m.Destination.Supervisor || m.Length <= 0 ||
		!api.ValidSHA256(m.SHA256) || m.CitationSHA256 != "" && !api.ValidSHA256(m.CitationSHA256) || !ValidContextDestination(m.Destination) || !validContextRange(m.Source, m.Range) ||
		!validContextFiles(m.Destination, m.Files) {
		return false
	}
	if m.Range == nil {
		return m.Bounds == nil && !m.MissingBefore
	}
	rangeSpec, bounds := m.Range, m.Bounds
	if bounds == nil || m.MissingBefore != bounds.MissingBefore {
		return false
	}
	return validContextItem(bounds.First, rangeSpec.Target) &&
		validContextItem(bounds.Last, rangeSpec.Target) && bounds.Last.IsReply() &&
		(rangeSpec.Start == nil || bounds.First == *rangeSpec.Start && !bounds.MissingBefore) &&
		slices.ContainsFunc(rangeSpec.Candidates, func(item api.ReviewSource) bool {
			if item.IsReply() {
				return item == bounds.Last
			}
			return bounds.Last.NativeThread == item.NativeThread && bounds.Last.Turn == item.Turn && bounds.Last.Cutoff == item.Cutoff
		})
}

func validContextFiles(setup api.ReviewAsideSetup, files []api.ReviewAttachment) bool {
	return len(files) == 0 || setup.Placement.Launch.Valid() && api.ValidReviewContextFiles(setup.Provider, files)
}

func ValidSealedInput(input api.ReviewInput) bool {
	ref := input.SealedInput
	return ref != nil && ref.EffectiveModel != "" && api.ValidUUID(ref.AsideID) && ref.AsideID != ref.Manifest.ActionID && input.Scope == "child" &&
		ValidContextManifest(ref.Manifest) && input.Mode == "direct" && input.ObservedRoot == "" &&
		input.Payload == "" && input.Target.Thread != "" && input.EditorRevision == 0 && input.WantResult &&
		sameContextDestination(input.Target, ref.Manifest.Destination)
}

func sameContextDestination(target api.ReviewTarget, setup api.ReviewAsideSetup) bool {
	return target.Session.Machine == setup.Machine && target.Foreground.Provider == setup.Provider &&
		target.Profile == setup.Profile && target.Account == setup.Account
}

func (s *Store) PrepareContext(ctx context.Context, action string, req api.ReviewContextPrepare, history func(io.Writer) (api.ReviewContextBounds, error)) (api.ReviewContextManifest, error) {
	var zero api.ReviewContextManifest
	if !api.ValidUUID(action) || req.Source != req.Destination.Supervisor || req.Source.Machine != s.machine ||
		!ValidContextDestination(req.Destination) || !validContextRange(req.Source, req.Range) ||
		(req.Range == nil) != (history == nil) || !validContextFiles(req.Destination, req.Files) {
		return zero, ErrInvalid
	}
	body, err := renderSegments(req.Question)
	question, markers := body.text, body.markers
	if len(question) > api.ReviewTextLimit {
		return zero, ErrOversize
	}
	if err != nil {
		return zero, err
	}
	if !validDisplayText(question) {
		return zero, ErrInvalid
	}
	if strings.TrimSpace(question) == "" {
		if len(req.Files) == 0 {
			return zero, ErrInvalid
		}
		question = "Respond using the attached files."
	}

	path := s.contextPath("prepared", "", action)
	requestDigest := digest(req)
	reopen := func() (api.ReviewContextManifest, error) {
		record, err := readContext(path)
		if err != nil {
			return zero, err
		}
		if record.Canceled || record.RequestDigest != requestDigest || !record.Sealed {
			return zero, ErrStale
		}
		return record.Manifest, privatefile.Sync(path + ".json")
	}
	var existing api.ReviewContextManifest
	err = s.read(func(d *document) error {
		if err := expireContext(filepath.Dir(path), d.pendingContext); err != nil {
			return err
		}
		var err error
		existing, err = reopen()
		return err
	})
	if !errors.Is(err, os.ErrNotExist) {
		return existing, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return zero, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".context-*")
	if err != nil {
		return zero, err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	hasher := sha256.New()
	dst := io.MultiWriter(f, hasher)
	if _, err := io.WriteString(dst, "earlier conversation and excerpts are quoted background. follow the new question.\n"); err != nil {
		return zero, err
	}
	var bounds *api.ReviewContextBounds
	if history != nil {
		if _, err := io.WriteString(dst, "\nearlier conversation\n"); err != nil {
			return zero, err
		}
		b, err := history(dst)
		if err != nil {
			return zero, err
		}
		bounds = &b
	}
	if _, err := io.WriteString(dst, "\nnew question\n"); err != nil {
		return zero, err
	}
	start, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return zero, err
	}
	if _, err := io.WriteString(dst, question); err != nil {
		return zero, err
	}
	length, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return zero, err
	}
	if int64(int(length)) != length {
		return zero, ErrOversize
	}
	m := api.ReviewContextManifest{
		ActionID: action, Source: req.Source, Range: req.Range, Destination: req.Destination,
		Files: req.Files, Length: int(length), SHA256: hex.EncodeToString(hasher.Sum(nil)), Bounds: bounds,
		MissingBefore: bounds != nil && bounds.MissingBefore,
	}
	var citations *api.ReviewCitationManifest
	if len(markers) != 0 {
		citations = &api.ReviewCitationManifest{Markers: markers}
		for _, segment := range req.Question {
			if segment.Citation != nil {
				citations.Citations = append(citations.Citations, *segment.Citation)
			}
		}
		for i := range markers {
			markers[i] += int(start)
		}
		m.CitationSHA256 = digest(citations)
		encoded, err := api.EncodeJSON(api.ReviewAsideTurnRequest{SessionProtocol: api.ManagedSessionProtocol, Context: &m, Mode: "direct", CitationManifest: citations})
		if err != nil {
			return zero, err
		}
		if len(encoded) > api.RequestBodyLimit {
			return zero, ErrOversize
		}
	}
	// A preview cannot be actionable if its largest serialized page exceeds the ordinary request envelope.
	largest := m.Length
	stage := api.ReviewContextStage{SessionProtocol: api.ManagedSessionProtocol, Manifest: m}
	if last := len(m.Files) - 1; last >= 0 {
		stage.FileIndex = &last
		for _, file := range m.Files {
			largest = max(largest, file.Length)
		}
	}
	stage.Page = strings.Repeat("A", base64.StdEncoding.EncodedLen(min(largest, api.ReviewPageSize)))
	encoded, err := api.EncodeJSON(stage)
	if err != nil {
		return zero, err
	}
	if len(encoded) > api.RequestBodyLimit {
		return zero, ErrOversize
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	existing, err = reopen()
	if !errors.Is(err, os.ErrNotExist) {
		return existing, err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return zero, err
	}
	if err := os.Rename(f.Name(), path+".input"); err != nil {
		return zero, err
	}
	if err := saveContext(path, contextTransfer{Manifest: m, Citations: citations, Sealed: true, RequestDigest: requestDigest}); err != nil {
		return zero, err
	}
	return m, nil
}

func (s *Store) ContextPage(action string, offset int) (page api.ReviewContextPage, err error) {
	if !api.ValidUUID(action) || !validContextOffset(offset) {
		return page, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.contextPath("prepared", "", action)
	record, err := readContext(path)
	if errors.Is(err, os.ErrNotExist) || record.Canceled {
		return page, ErrMissing
	}
	if err != nil {
		return page, err
	}
	if offset >= record.Manifest.Length {
		return page, ErrInvalid
	}
	if err := renewContext(path); err != nil {
		return page, err
	}
	f, err := privatefile.Open(path + ".input")
	if err != nil {
		return page, err
	}
	data := make([]byte, min(api.ReviewPageSize, record.Manifest.Length-offset))
	_, err = f.ReadAt(data, int64(offset))
	if err = errors.Join(err, f.Close()); err != nil {
		return page, err
	}
	page = api.ReviewContextPage{Offset: offset, Manifest: record.Manifest, Page: base64.StdEncoding.EncodeToString(data)}
	if offset == 0 {
		page.CitationManifest = record.Citations
	}
	return page, nil
}

func (s *Store) CancelContext(aside, action string) error {
	if !api.ValidUUID(action) || aside != "" && !api.ValidUUID(aside) {
		return ErrInvalid
	}
	if aside != "" {
		return s.read(func(d *document) error {
			if d.AsideLaunches[aside].ContextAction == action || d.Inputs[action].Receipt.State != "" {
				return ErrStale
			}
			return removeContext(s.contextPath("staged", aside, action))
		})
	}
	return s.read(func(d *document) error {
		if d.pendingContext(action) {
			return ErrStale
		}
		path := s.contextPath("prepared", "", action)
		if err := saveContext(path, contextTransfer{Canceled: true}); err != nil {
			return err
		}
		return privatefile.Remove(path + ".input")
	})
}

// A confirmed question can resume from its original source after a long disconnect.
func (d *document) pendingContext(action string) bool {
	for _, collection := range d.Reviews {
		for _, aside := range collection.Asides {
			if turn := aside.turn(action); turn != nil {
				if turn.Receipt != nil {
					return turn.Receipt.State != "accepted" && turn.Receipt.State != "refused"
				}
				return aside.Receipt == nil || aside.Receipt.State != "refused"
			}
		}
	}
	return false
}

func validContextOffset(offset int) bool {
	return offset >= 0 && offset%api.ReviewPageSize == 0
}

func (s *Store) StageContext(aside, action string, offset int, stage api.ReviewContextStage) (out api.ReviewContextProgress, err error) {
	m := stage.Manifest
	if !api.ValidUUID(aside) || aside == action || m.ActionID != action || !ValidContextManifest(m) ||
		m.Destination.Machine != s.machine || len(m.Files) != 0 && m.Destination.Placement.Launch.ID != aside {
		return out, ErrInvalid
	}
	length, checksum := m.Length, m.SHA256
	index := stage.FileIndex
	if index != nil {
		if *index < 0 || *index >= len(m.Files) {
			return out, ErrInvalid
		}
		file := m.Files[*index]
		length, checksum = file.Length, file.SHA256
	}
	data, err := decodeSealedPage(offset, length, stage.Page)
	if err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.contextPath("staged", aside, action)
	record, err := readContext(path)
	if errors.Is(err, os.ErrNotExist) {
		if offset != 0 || index != nil {
			return out, ErrStale
		}
		d, err := s.load()
		if err != nil {
			return out, err
		}
		child := d.AsideLaunches[aside]
		if _, exists := d.Inputs[action]; exists || child.ContextAction == action && (len(m.Files) != 0 || child.State == "refused") {
			return out, ErrStale
		}
		dir := s.contextPath("staged", "", "")
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		for _, subdir := range entries {
			id := subdir.Name()
			if !subdir.IsDir() || !api.ValidUUID(id) {
				continue
			}
			ctx := d.AsideLaunches[id]
			if err := expireContext(filepath.Join(dir, id), func(action string) bool {
				return d.Inputs[action].Receipt.State != "" || ctx.ContextAction == action
			}); err != nil {
				return out, err
			}
		}
		record = contextTransfer{Manifest: m}
		// An interrupted reap may leave bytes after the old seal is gone.
		if err := removeContext(path); err != nil {
			return out, err
		}
		if err := saveContext(path, record); err != nil {
			return out, err
		}
	} else if err != nil {
		return out, err
	} else if record.Canceled || !reflect.DeepEqual(record.Manifest, m) {
		return out, ErrStale
	}
	part, sealed := path+".input", record.Sealed
	if index != nil {
		if !record.Sealed || *index > record.SealedFiles {
			return out, ErrStale
		}
		part, sealed = filepath.Join(path+".files", strconv.Itoa(*index)+".input"), *index < record.SealedFiles
		if !sealed && offset == 0 {
			if err := os.MkdirAll(filepath.Dir(part), 0700); err != nil {
				return out, err
			}
		}
	}
	out, err = stageSealedPage(part, offset, length, checksum, data, sealed)
	if errors.Is(err, os.ErrNotExist) {
		return out, ErrStale
	}
	if err != nil {
		return out, err
	}
	if out.Sealed && !sealed {
		if index == nil {
			record.Sealed = true
		} else {
			record.SealedFiles++
		}
		if err := saveContext(path, record); err != nil {
			return out, err
		}
	}
	return out, renewContext(path)
}

func (s *Store) VerifyStagedContext(aside string, m api.ReviewContextManifest) error {
	if !api.ValidUUID(aside) || !ValidContextManifest(m) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.verifyStagedContext(aside, m)
	if errors.Is(err, ErrContextStageMissing) {
		return ErrStale
	}
	return err
}

func (s *Store) verifyStagedContext(aside string, m api.ReviewContextManifest) error {
	record, err := readContext(s.contextPath("staged", aside, m.ActionID))
	if errors.Is(err, os.ErrNotExist) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	if record.Canceled || !reflect.DeepEqual(record.Manifest, m) || record.SealedFiles > len(m.Files) {
		return ErrStale
	}
	if !record.Sealed || record.SealedFiles < len(m.Files) {
		if len(m.Files) != 0 {
			return ErrContextStageMissing
		}
		return ErrStale
	}
	return nil
}

func renewContext(path string) error {
	now := time.Now()
	return os.Chtimes(path+".json", now, now)
}

// expireContext runs on the next preparation within that spool. Claims and
// unknown executions retain their input for reconciliation.
func expireContext(dir string, keep func(string) bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	before := time.Now().Add(-contextIdle)
	for _, entry := range entries {
		action, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !api.ValidUUID(action) || keep(action) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(before) {
			continue
		}
		path := filepath.Join(dir, action)
		record, err := readContext(path)
		if err != nil {
			return err
		}
		if record.Canceled {
			continue
		}
		if err := removeContext(path); err != nil {
			return err
		}
	}
	return nil
}

func removeContext(path string) error {
	if _, err := os.Stat(filepath.Dir(path)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// Revoke the seal before unlinking bytes. A restart must not read a
	// sealed manifest for a part that teardown has already removed.
	if err := privatefile.Remove(path + ".json"); err != nil {
		return err
	}
	return errors.Join(os.RemoveAll(path+".files"), privatefile.Remove(path+".input"))
}

func (s *Store) cleanupStagedContext(action, aside string) error {
	if !api.ValidUUID(action) || !api.ValidUUID(aside) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return removeContext(s.contextPath("staged", aside, action))
}
