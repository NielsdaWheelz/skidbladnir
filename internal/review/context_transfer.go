package review

import (
	"bytes"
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
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

var ErrContextChecksum = errors.New("context checksum failed; restart staging from offset zero")

const contextIdle = 24 * time.Hour

type contextTransfer struct {
	Citations     *api.ReviewCitationManifest `json:"citationManifest,omitempty"`
	Manifest      api.ReviewContextManifest   `json:"manifest"`
	RequestDigest string                      `json:"requestDigest,omitempty"`
	Sealed        bool                        `json:"sealed,omitempty"`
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
	projection := r.Candidates[0].Projection
	for _, item := range r.Candidates {
		if !validContextItem(item, r.Target, projection) {
			return false
		}
	}
	return r.Start == nil || validContextItem(*r.Start, r.Target, projection)
}

func validContextItem(item api.ReviewSource, target api.ReviewTarget, projection int) bool {
	return item.Kind == "item" && item.Thread == target.Thread &&
		strings.EqualFold(item.Provider, target.Foreground.Provider) && item.Account == target.Account &&
		projection > 0 && item.Projection == projection &&
		item.Turn != "" && item.Item != "" && item.ItemKind != "" && item.Cutoff != ""
}

func ValidContextManifest(m api.ReviewContextManifest) bool {
	if !api.ValidUUID(m.ActionID) || m.Source != m.Destination.Supervisor || m.Length <= 0 ||
		!api.ValidSHA256(m.SHA256) || m.CitationSHA256 != "" && !api.ValidSHA256(m.CitationSHA256) || !ValidContextDestination(m.Destination) || !validContextRange(m.Source, m.Range) {
		return false
	}
	if m.Range == nil {
		return m.Bounds == nil && !m.MissingBefore
	}
	rangeSpec, bounds := m.Range, m.Bounds
	if bounds == nil || m.MissingBefore != bounds.MissingBefore {
		return false
	}
	projection := rangeSpec.Candidates[0].Projection
	return validContextItem(bounds.First, rangeSpec.Target, projection) &&
		validContextItem(bounds.Last, rangeSpec.Target, projection) && bounds.Last.IsReply() &&
		(rangeSpec.Start == nil || bounds.First == *rangeSpec.Start && !bounds.MissingBefore) &&
		slices.ContainsFunc(rangeSpec.Candidates, func(item api.ReviewSource) bool {
			if item.IsReply() {
				return item == bounds.Last
			}
			return bounds.Last.Turn == item.Turn && bounds.Last.Cutoff == item.Cutoff
		})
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
		(req.Range == nil) != (history == nil) {
		return zero, ErrInvalid
	}
	question, markers, err := renderSegments(req.Question)
	if err != nil {
		return zero, err
	}
	if strings.TrimSpace(question) == "" || strings.ContainsRune(question, 0) {
		return zero, ErrInvalid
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
		Length: int(length), SHA256: hex.EncodeToString(hasher.Sum(nil)), Bounds: bounds,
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
		encoded, err := api.EncodeJSON(api.ReviewAsideTurnRequest{Context: &m, Mode: "direct", CitationManifest: citations})
		if err != nil {
			return zero, err
		}
		if len(encoded) > api.RequestBodyLimit {
			return zero, ErrOversize
		}
	}
	// A preview cannot be actionable if its largest serialized page exceeds the ordinary request envelope.
	pageBytes := base64.StdEncoding.EncodedLen(min(m.Length, api.JobPageSize))
	encoded, err := api.EncodeJSON(api.ReviewContextStage{Manifest: m, Page: strings.Repeat("A", pageBytes)})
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
	data := make([]byte, min(api.JobPageSize, record.Manifest.Length-offset))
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
	return offset >= 0 && offset%api.JobPageSize == 0
}

func (s *Store) StageContext(aside, action string, offset int, stage api.ReviewContextStage) (out api.ReviewContextProgress, err error) {
	m := stage.Manifest
	data, decodeErr := base64.StdEncoding.Strict().DecodeString(stage.Page)
	if decodeErr != nil || base64.StdEncoding.EncodeToString(data) != stage.Page || !api.ValidUUID(aside) || aside == action || m.ActionID != action || !ValidContextManifest(m) ||
		m.Destination.Machine != s.machine || !validContextOffset(offset) || offset >= m.Length ||
		len(data) != min(api.JobPageSize, m.Length-offset) {
		return out, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.contextPath("staged", aside, action)
	record, err := readContext(path)
	if errors.Is(err, os.ErrNotExist) {
		if offset != 0 {
			return out, ErrStale
		}
		d, err := s.load()
		if err != nil {
			return out, err
		}
		child := d.AsideLaunches[aside]
		if _, exists := d.Inputs[action]; exists || child.ContextAction == action && child.State == "refused" {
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
		if err := saveContext(path, record); err != nil {
			return out, err
		}
	} else if err != nil {
		return out, err
	} else if record.Canceled || !reflect.DeepEqual(record.Manifest, m) {
		return out, ErrStale
	}
	f, err := os.OpenFile(path+".input", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return out, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return out, err
	}
	if info.Size() > int64(m.Length) || record.Sealed && info.Size() != int64(m.Length) {
		return out, ErrStale
	}
	next := int(info.Size())
	if !record.Sealed && next != m.Length {
		next -= next % api.JobPageSize
		if int64(next) != info.Size() {
			if err := f.Truncate(int64(next)); err != nil {
				return out, err
			}
		}
	}
	switch {
	case offset > next:
		return out, ErrStale
	case offset < next:
		prior := make([]byte, len(data))
		if _, err := f.ReadAt(prior, int64(offset)); err != nil {
			return out, err
		}
		if !bytes.Equal(data, prior) {
			return out, ErrStale
		}
	default:
		if _, err := f.WriteAt(data, int64(offset)); err != nil {
			return out, err
		}
		next += len(data)
	}
	if err := f.Sync(); err != nil {
		return out, err
	}
	if next == m.Length && !record.Sealed {
		if err := privatefile.Sync(path + ".input"); err != nil {
			return out, err
		}
		reopened, err := privatefile.Open(path + ".input")
		if err != nil {
			return out, err
		}
		h := sha256.New()
		n, err := io.Copy(h, reopened)
		if err = errors.Join(err, reopened.Close()); err != nil {
			return out, err
		}
		if n != int64(m.Length) || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
			if err := errors.Join(f.Truncate(0), f.Sync()); err != nil {
				return out, err
			}
			return out, ErrContextChecksum
		}
		record.Sealed = true
		if err := saveContext(path, record); err != nil {
			return out, err
		}
	}
	return api.ReviewContextProgress{NextOffset: next, Sealed: record.Sealed}, renewContext(path)
}

func (s *Store) VerifyStagedContext(aside string, m api.ReviewContextManifest) error {
	if !api.ValidUUID(aside) || !ValidContextManifest(m) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.verifyStagedContext(aside, m)
}

func (s *Store) verifyStagedContext(aside string, m api.ReviewContextManifest) error {
	record, err := readContext(s.contextPath("staged", aside, m.ActionID))
	if errors.Is(err, os.ErrNotExist) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	if !record.Sealed || !reflect.DeepEqual(record.Manifest, m) {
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
	return errors.Join(privatefile.Remove(path+".input"), privatefile.Remove(path+".json"))
}

func (s *Store) cleanupStagedContext(action, aside string) error {
	if !api.ValidUUID(action) || !api.ValidUUID(aside) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return removeContext(s.contextPath("staged", aside, action))
}
