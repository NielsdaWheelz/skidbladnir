package review

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/jobs"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type homeAside struct {
	AdmissionPending bool
	Receipt          *api.ReviewAsideChild
	Target           *api.ReviewTarget
	Turns            []asideTurn
}
type asideTurn struct {
	Citations     *api.ReviewCitationManifest `json:",omitempty"`
	ID            string
	RequestDigest string
	Sequence      uint64
	Context       api.ReviewContextManifest
	Receipt       *api.ReviewReceipt
	Transfer      *api.ReviewAsideResult
	NextOffset    int
	Sealed        bool
	Acknowledged  bool
}

func (t *asideTurn) input(target api.ReviewTarget, id, model string) api.ReviewInput {
	return api.ReviewInput{
		Target: target, Mode: "direct", WantResult: true, Scope: "child",
		SealedInput: &api.ReviewSealedInput{AsideID: id, Manifest: t.Context, EffectiveModel: model},
	}
}

func (a *homeAside) turn(id string) *asideTurn {
	for i := range a.Turns {
		if a.Turns[i].ID == id {
			return &a.Turns[i]
		}
	}
	return nil
}

func (c *collection) asideRefs() []api.ReviewAsideTurnRef {
	type entry struct {
		seq uint64
		ref api.ReviewAsideTurnRef
	}
	var entries []entry
	for id, a := range c.Asides {
		for _, t := range a.Turns {
			entries = append(entries, entry{t.Sequence, api.ReviewAsideTurnRef{AsideID: id, ActionID: t.ID}})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].seq < entries[j].seq })
	refs := make([]api.ReviewAsideTurnRef, len(entries))
	for i, e := range entries {
		refs[i] = e.ref
	}
	return refs
}

func (c *collection) retireAsides(retired map[string]string) error {
	for id, a := range c.Asides {
		if a.AdmissionPending {
			return ErrStale
		}
		launchReleased := a.Receipt != nil && (a.Receipt.State == "refused" || a.Receipt.State == "unknown")
		retired[id] = ""
		for _, t := range a.Turns {
			needsAnswer := t.Receipt == nil || t.Receipt.State != "refused" && t.Receipt.State != "unknown"
			if !launchReleased && needsAnswer && (!t.Sealed || !t.Acknowledged) {
				return ErrStale
			}
			retired[t.ID] = ""
		}
	}
	return nil
}

func (s *Store) removeAsideResults(handle string) error {
	// Store.Delete admits only handles from the private document or a valid handle path.
	if !api.ValidSessionHandle(handle) {
		return ErrInvalid
	}
	return os.RemoveAll(filepath.Join(filepath.Dir(s.path), "review-results", handle))
}

func (t *asideTurn) result() *api.ReviewAsideResult {
	if t.Sealed {
		return t.Transfer
	}
	return nil
}

func (t *asideTurn) progress(revision uint64) api.ReviewAsideProgress {
	return api.ReviewAsideProgress{Revision: revision, NextOffset: t.NextOffset, Result: t.result(), Acknowledged: t.Acknowledged}
}

func (a *homeAside) launch() api.ReviewAsideLaunch {
	initial := &a.Turns[0].Context
	return api.ReviewAsideLaunch{Setup: initial.Destination, Context: initial}
}

func (a *homeAside) view(id string, t *asideTurn, revision uint64) api.ReviewAsideTurn {
	launch := a.launch()
	out := api.ReviewAsideTurn{
		AsideID: id, ActionID: t.ID, Revision: revision,
		Launch: launch, LaunchDigest: digest(launch), LaunchReceipt: a.Receipt, AdmissionPending: a.AdmissionPending,
		Receipt: t.Receipt, NextOffset: t.NextOffset, Result: t.result(),
		Acknowledged: t.Acknowledged, Context: &t.Context,
	}
	if a.Receipt != nil {
		out.Child = a.Receipt.Child
		if a.Target != nil {
			input := t.input(*a.Target, id, a.Receipt.EffectiveModel)
			out.Input = &input
			out.InputDigest = digest(input)
		}
	}
	return out
}

func validateLaunch(l api.ReviewAsideLaunch) error {
	if l.Context == nil || !ValidContextManifest(*l.Context) || l.Context.Destination != l.Setup {
		return ErrInvalid
	}
	data, _ := api.EncodeJSON(l)
	if len(data) > api.RequestBodyLimit {
		return ErrOversize
	}
	return nil
}

// ClaimAsideLaunch commits ownership before tmux can receive a create. A fresh
// gateway can observe an abandoned claim but can never spend it again.
func (s *Store) ClaimAsideLaunch(id string, l api.ReviewAsideLaunch) (out api.ReviewAsideChild, owned bool, err error) {
	if !api.ValidUUID(id) || l.Setup.Machine != s.machine || l.Context != nil && l.Context.ActionID == id {
		return out, false, ErrInvalid
	}
	if err = validateLaunch(l); err != nil {
		return
	}
	key := digest(l)
	owned, err = s.claim(id, s.launching, func(d *document) (bool, error) {
		if prior, ok := d.AsideLaunches[id]; ok {
			if prior.Digest != key {
				return false, ErrStale
			}
			out = prior
			return false, nil
		}
		if err := s.verifyStagedContext(id, *l.Context); err != nil {
			return false, err
		}
		if d.AsideLaunches == nil {
			d.AsideLaunches = make(map[string]api.ReviewAsideChild)
		}
		out = api.ReviewAsideChild{AsideID: id, Digest: key, State: "launching", Supervisor: &l.Setup.Supervisor, ContextAction: l.Context.ActionID, Destination: &l.Setup}
		d.AsideLaunches[id] = out
		return true, nil
	})
	return
}
func (s *Store) AsideChild(id string) (out api.ReviewAsideChild, abandoned bool, err error) {
	err = s.read(func(d *document) error {
		var ok bool
		out, ok = d.AsideLaunches[id]
		if !ok {
			return ErrMissing
		}
		abandoned = out.State == "launching" && !s.launching[id]
		return nil
	})
	return
}

func (s *Store) RecoverAsideChild(id string, target *api.Target) (out api.ReviewAsideChild, err error) {
	err = s.update(func(d *document) error {
		out = d.AsideLaunches[id]
		if out.State != "launching" || s.launching[id] {
			return nil
		}
		out.State, out.Reason = "unknown", "launch unknown. inspect the supervisor."
		if target != nil {
			out.State, out.Reason, out.Child = "created", "", target
		}
		d.AsideLaunches[id] = out
		return nil
	})
	return
}
func (s *Store) FinishAsideLaunch(child api.ReviewAsideChild) error {
	if err := s.update(func(d *document) error {
		if !s.launching[child.AsideID] {
			return ErrStale
		}
		delete(s.launching, child.AsideID)
		d.AsideLaunches[child.AsideID] = child
		return nil
	}); err != nil {
		return err
	}
	if child.State == "refused" {
		return s.cleanupStagedContext(child.ContextAction, child.AsideID)
	}
	return nil
}

func validAsideCitations(context api.ReviewContextManifest, manifest *api.ReviewCitationManifest) bool {
	if manifest == nil {
		return context.CitationSHA256 == ""
	}
	if context.CitationSHA256 != digest(manifest) || len(manifest.Citations) == 0 ||
		len(manifest.Markers) != len(manifest.Citations) {
		return false
	}
	segments := make([]api.ReviewSegment, len(manifest.Citations))
	next := 0
	for i, marker := range manifest.Markers {
		width := 2 + len(strconv.Itoa(i+1))
		if marker < next || marker > context.Length-width {
			return false
		}
		next = marker + width
		segments[i].Citation = &manifest.Citations[i]
	}
	return ValidateSegments(segments) == nil
}

func (s *Store) ReserveAside(handle, id, action string, r api.ReviewAsideTurnRequest) (out api.ReviewAsideTurn, err error) {
	if !api.ValidUUID(id) || id == action || r.Context == nil || r.Context.ActionID != action ||
		r.Mode != "direct" {
		return out, ErrInvalid
	}
	manifest := *r.Context
	if !validAsideCitations(manifest, r.CitationManifest) {
		return out, ErrInvalid
	}
	launch := api.ReviewAsideLaunch{Setup: manifest.Destination, Context: &manifest}
	if err := validateLaunch(launch); err != nil {
		return out, err
	}
	err = s.editCollection(handle, &manifest.Destination.Supervisor, func(d *document, c *collection) error {
		key := digest(r)
		a := c.Asides[id]
		if a != nil {
			if t := a.turn(action); t != nil {
				if t.RequestDigest != key {
					return ErrStale
				}
				out = a.view(id, t, c.Revision)
				return nil
			}
		}
		if d.reserved(action) || a == nil && d.reserved(id) {
			return ErrStale
		}
		if a == nil {
			a = &homeAside{}
			if c.Asides == nil {
				c.Asides = make(map[string]*homeAside)
			}
			c.Asides[id] = a
		} else {
			previous := a.Turns[len(a.Turns)-1]
			if a.Target == nil || a.launch().Setup != manifest.Destination ||
				previous.Receipt == nil || previous.Receipt.State != "refused" {
				return ErrStale
			}
		}
		d.changed(c)
		t := asideTurn{ID: action, RequestDigest: key, Context: manifest, Citations: r.CitationManifest, Sequence: c.Revision}
		a.Turns = append(a.Turns, t)
		out = a.view(id, &t, c.Revision)
		return nil
	})
	return
}

func (c *collection) aside(id, action string) (*homeAside, *asideTurn, error) {
	if c == nil || c.Asides[id] == nil {
		return nil, nil, ErrMissing
	}
	a := c.Asides[id]
	t := a.turn(action)
	if t == nil {
		return nil, nil, ErrMissing
	}
	return a, t, nil
}
func (s *Store) AsideTurn(handle, id, action string) (out api.ReviewAsideTurn, err error) {
	err = s.read(func(d *document) error {
		c := d.Reviews[handle]
		a, t, err := c.aside(id, action)
		if err != nil {
			return err
		}
		out = a.view(id, t, c.Revision)
		return nil
	})
	return
}
func (s *Store) BindAside(handle, id, action string, b api.ReviewAsideBinding) (out api.ReviewAsideTurn, err error) {
	err = s.editCollection(handle, nil, func(d *document, c *collection) error {
		a, t, err := c.aside(id, action)
		if err != nil {
			return err
		}
		l := b.Launch
		if b.AdmissionPending && (l.State != "refused" || b.Target != nil) {
			return ErrInvalid
		}
		if l.AsideID != id || l.Digest != digest(a.launch()) || len(l.Reason) > 256 ||
			l.Destination == nil || *l.Destination != a.launch().Setup || l.ContextAction != a.launch().Context.ActionID {
			return ErrStale
		}
		if a.Receipt != nil {
			prior := *a.Receipt
			// Readiness is observed after durable creation; the terminal cannot change.
			if prior.State == "created" && prior.Ready == nil {
				if l.State == "refused" {
					prior.State, prior.Reason = l.State, l.Reason
				}
				prior.Ready, prior.EffectiveModel = l.Ready, l.EffectiveModel
			}
			if !reflect.DeepEqual(prior, l) {
				return ErrStale
			}
		}
		switch l.State {
		case "created":
			if l.Child == nil || !tmux.ValidID(l.Child.PaneID, '%') {
				return ErrInvalid
			}
			child := api.SessionRef{Machine: a.launch().Setup.Machine, TmuxID: l.Child.TmuxID, IdentityToken: l.Child.IdentityToken}
			if !sessions.ValidSessionRef(child) {
				return ErrInvalid
			}
			if b.Target != nil {
				if l.Ready == nil || *l.Ready != *b.Target || b.Target.Session != child || b.Target.PaneID != l.Child.PaneID ||
					!sameContextDestination(*b.Target, a.launch().Setup) || l.EffectiveModel == "" ||
					a.Target != nil && *a.Target != *b.Target {
					return ErrStale
				}
				if err := validateInput(t.input(*b.Target, id, l.EffectiveModel)); err != nil {
					return err
				}

			}
		case "refused", "unknown":
			if b.Target != nil || l.Ready != nil || (l.State == "unknown" && l.Child != nil) {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		if b.Acknowledged != nil {
			if !t.Sealed || t.Transfer == nil || *b.Acknowledged != *t.Transfer {
				return ErrStale
			}
			if !t.Acknowledged {
				t.Acknowledged = true
				d.changed(c)
			}
		}
		if a.Receipt == nil || a.Receipt.State != l.State || a.Target == nil && b.Target != nil || a.AdmissionPending && !b.AdmissionPending {
			a.AdmissionPending = b.AdmissionPending
			a.Receipt = &l
			if b.Target != nil {
				a.Target = b.Target
			}
			d.changed(c)
		}
		out = a.view(id, t, c.Revision)
		return nil
	})
	return
}
func (s *Store) AsideReceipt(handle, id, action string, r api.ReviewReceipt) (out api.ReviewAsideTurn, err error) {
	err = s.editCollection(handle, nil, func(d *document, c *collection) error {
		a, t, err := c.aside(id, action)
		if err != nil {
			return err
		}
		out = a.view(id, t, c.Revision)
		if out.Input == nil || r.ActionID != action || r.Target != out.Input.Target || r.Digest != out.InputDigest || !advance(t.Receipt, r) {
			return ErrStale
		}
		if !validReceipt("direct", r) {
			return ErrInvalid
		}
		if t.Receipt == nil || *t.Receipt != r {
			t.Receipt = &r
			d.changed(c)
			out.Receipt = &r
			out.Revision = c.Revision
		}
		return nil
	})
	return
}

func (s *Store) answerPath(handle, action string) string {
	return filepath.Join(filepath.Dir(s.path), "review-results", handle, action)
}
func pageData(p api.ReviewAsidePage) ([]byte, error) {
	if !p.State.Terminal() || p.ActualRoot == "" || len(p.Reason) > 256 ||
		!api.ValidSHA256(p.SHA256) ||
		p.Length < 0 || p.Offset < 0 || p.Offset%api.JobPageSize != 0 || p.Offset > p.Length || p.Offset > 0 && p.Offset == p.Length {
		return nil, ErrInvalid
	}
	if p.Length > api.JobAnswerLimit {
		return nil, ErrOversize
	}
	data, err := base64.StdEncoding.Strict().DecodeString(p.Page)
	if err != nil || len(data) != min(api.JobPageSize, p.Length-p.Offset) {
		return nil, ErrInvalid
	}
	return data, nil
}

// PutAsidePage makes each contiguous prefix durable. Only a reopened, exact
// length and digest publish an answer and authorize acknowledging the remote file.
func (s *Store) PutAsidePage(handle, id, action string, p api.ReviewAsidePage) (out api.ReviewAsideProgress, err error) {
	data, err := pageData(p)
	if err != nil {
		return out, err
	}
	badHash := false
	err = s.editCollection(handle, nil, func(d *document, c *collection) error {
		_, t, err := c.aside(id, action)
		if err != nil {
			return err
		}
		meta := p.Result()
		if t.Receipt == nil || t.Receipt.ActualRoot != p.ActualRoot || p.JobID != action || t.Transfer != nil && *t.Transfer != meta || p.Offset > t.NextOffset {
			return ErrStale
		}
		path := s.answerPath(handle, action)
		if p.Offset < t.NextOffset || t.Sealed {
			f, err := privatefile.Open(path)
			if err != nil {
				return err
			}
			prior := make([]byte, len(data))
			_, err = f.ReadAt(prior, int64(p.Offset))
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
			if !bytes.Equal(data, prior) {
				return ErrStale
			}
			out = t.progress(c.Revision)
			return nil
		}
		if p.Offset == 0 {
			if err := privatefile.WriteFile(path, data); err != nil {
				return err
			}
		} else {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteAt(data, int64(p.Offset))
			if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
				return err
			}
		}
		t.Transfer = &meta
		t.NextOffset = p.Offset + len(data)
		if t.NextOffset == p.Length {
			f, err := privatefile.Open(path)
			if err != nil {
				return err
			}
			h := sha256.New()
			n, err := io.Copy(h, io.LimitReader(f, int64(meta.Length)+1))
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
			if n != int64(meta.Length) || hex.EncodeToString(h.Sum(nil)) != meta.SHA256 {
				t.Transfer = nil
				t.NextOffset = 0
				badHash = true
			} else {
				t.Sealed = true
			}
		}
		d.changed(c)
		out = t.progress(c.Revision)
		return nil
	})
	if err == nil && badHash {
		return out, ErrStale
	}
	return
}
func (s *Store) AsidePage(handle, id, action string, offset int) (p api.ReviewAsidePage, err error) {
	err = s.read(func(d *document) error {
		_, t, err := d.Reviews[handle].aside(id, action)
		if err != nil {
			return err
		}
		if !t.Sealed {
			return ErrMissing
		}
		m := t.Transfer
		if offset < 0 || offset > m.Length || offset%api.JobPageSize != 0 {
			return ErrInvalid
		}
		f, err := privatefile.Open(s.answerPath(handle, action))
		if err != nil {
			return err
		}
		data := make([]byte, min(api.JobPageSize, m.Length-offset))
		_, err = f.ReadAt(data, int64(offset))
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		p = api.ReviewAsidePage{
			JobID: action, ActualRoot: m.ActualRoot, State: m.State, Reason: m.Reason,
			Length: m.Length, SHA256: m.SHA256, Offset: offset, Page: base64.StdEncoding.EncodeToString(data),
		}
		return nil
	})
	return
}

// A result belongs to the accepting action even when two actions share a root.
func (s *Store) workerResultPath(action string) string {
	return filepath.Join(managedworker.ResultDirectory(filepath.Dir(s.path)), "review-"+action+".result")
}

func (s *Store) InputResult(receipt api.ReviewReceipt, offset int) (api.JobResult, error) {
	// Sample the file first. A concurrent acknowledgement takes precedence over
	// both a stale page and apparent worker loss after the unlink.
	page, err := jobs.ReadReviewResult(s.workerResultPath(receipt.ActionID), receipt, offset)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resultRetirements == nil {
		d, err := s.load()
		if err != nil {
			return api.JobResult{}, err
		}
		s.resultRetirements = d.Retired
	}
	if s.resultRetirements["aside-result/"+receipt.ActionID] != "" {
		return api.JobResult{}, jobs.ErrAcknowledged
	}
	return page, err
}

// Confirm a matching acknowledgement's durability before unlink: an earlier
// rename may be visible even if syncing the review document directory failed.
func (s *Store) AckAsideResult(receipt api.ReviewReceipt, m api.ReviewAsideResult) error {
	action := receipt.ActionID
	path := s.workerResultPath(action)
	page, resultErr := jobs.ReadReviewResult(path, receipt, 0)
	err := s.read(func(d *document) error {
		claim, ok := d.Inputs[action]
		if !ok || !claim.WantResult || claim.Receipt.ActualRoot == "" {
			return ErrStale
		}
		key := "aside-result/" + action
		fingerprint := digest(m)
		if prior := d.Retired[key]; prior != "" {
			if prior != fingerprint {
				return ErrStale
			}
			return privatefile.Sync(s.path)
		}
		if resultErr != nil {
			return resultErr
		}
		if m.ActualRoot != claim.Receipt.ActualRoot || m.State != page.State || m.Reason != page.Reason || m.SHA256 != page.SHA256 || m.Length != page.Length {
			return ErrStale
		}
		s.resultRetirements = nil // the rename may become visible even if the directory sync fails
		d.Retired[key] = fingerprint
		return s.write(d)
	})
	if err != nil {
		return err
	}
	return privatefile.Remove(path)
}

// SettleAsideStartup races the ready observation against a definite failure.
// The first durable observation owns the outcome and every reader gets it.
func (s *Store) SettleAsideStartup(id string, ready *api.ReviewTarget, model, reason string) (out api.ReviewAsideChild, err error) {
	err = s.update(func(d *document) error {
		out = d.AsideLaunches[id]
		if out.State != "created" || out.Ready != nil {
			return nil
		}
		if ready == nil {
			out.State, out.Reason = "refused", reason
		} else {
			out.Ready, out.EffectiveModel = ready, model
		}
		d.AsideLaunches[id] = out
		return nil
	})
	if err == nil && out.State == "refused" {
		err = s.cleanupStagedContext(out.ContextAction, out.AsideID)
	}
	return
}
