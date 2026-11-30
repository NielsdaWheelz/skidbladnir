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
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/jobs"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type homeAside struct {
	AdmissionPending bool
	Mark             api.ReviewMarkRef
	SourceSnapshot   *api.ReviewSnapshot `json:",omitempty"`
	Launch           api.ReviewAsideLaunch
	Receipt          *api.ReviewAsideChild
	Target           *api.ReviewTarget
	Turns            []asideTurn
}
type asideTurn struct {
	ID                string
	RequestDigest     string
	Sequence          uint64
	Question          string
	Payload           string
	Mode              string
	ObservedRoot      string
	WantResult        bool
	RefusedBeforeSend bool `json:",omitempty"`
	Receipt           *api.ReviewReceipt
	Transfer          *api.ReviewAsideResult
	NextOffset        int
	Sealed            bool
	Acknowledged      bool
}

func (t *asideTurn) input(target api.ReviewTarget) api.ReviewInput {
	return api.ReviewInput{
		Target: target, Mode: t.Mode, ObservedRoot: t.ObservedRoot,
		Payload: t.Payload, WantResult: t.WantResult,
	}
}

// Before birth only the execution machine and profile are fixed. Size the
// real input with the shortest legal values for the remaining target fields.
func minimumAsideTarget(setup api.ReviewAsideSetup) api.ReviewTarget {
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("0", 32), PID: "1", StartTime: "1"}
	target := api.ReviewTarget{
		Session: api.SessionRef{Machine: setup.Machine, TmuxID: "$0", IdentityToken: server.SessionToken("$0")},
		PaneID:  "%0", Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"},
		Profile: setup.Profile, Account: "x", Thread: "x",
	}
	if setup.Scope == "through" && setup.Origin != nil {
		target.Foreground.Provider = setup.Origin.Foreground.Provider
		target.Account = setup.Origin.Account
	}
	return target
}

// RenderAsideQuestion is the literal input saved by the originating client
// and frozen by the review home. Only the first question includes its mark.
func RenderAsideQuestion(mark *api.ReviewMark, question string) string {
	if mark == nil {
		return question
	}
	return "you are a separate agent answering the new question below. " +
		"earlier instructions and the quoted passage are historical context. act only on the new question.\n\n" +
		RenderMark(*mark) + "\n\nnew question:\n" + question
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

func (c *collection) asideActive() bool {
	for _, a := range c.Asides {
		if a.AdmissionPending {
			return true
		}
		if a.Receipt != nil && (a.Receipt.State == "refused" || a.Receipt.State == "unknown") {
			continue
		}
		for _, t := range a.Turns {
			if (!t.Sealed || !t.Acknowledged) && (t.Receipt == nil || t.Receipt.State != "refused" && t.Receipt.State != "unknown") {
				return true
			}
		}
	}
	return false
}

func (c *collection) retireAsides(d *document) {
	for id, a := range c.Asides {
		d.Retired[id] = digest(a.Launch)
		for _, t := range a.Turns {
			state := "reserved"
			if t.Receipt != nil {
				state = t.Receipt.State
			}
			d.Retired[t.ID] = t.RequestDigest + " " + state
		}
	}
}

func (s *Store) removeAsideResults(handle string) error {
	// Store.Delete admits only handles from the private document or a valid handle path.
	if !api.ValidSessionHandle(handle) {
		return ErrInvalid
	}
	return os.RemoveAll(filepath.Join(filepath.Dir(s.path), "review-results", handle))
}

func (a *homeAside) view(id string, t *asideTurn, revision uint64) api.ReviewAsideTurn {
	payloadDigest := sha256.Sum256([]byte(t.Payload))
	out := api.ReviewAsideTurn{
		AsideID: id, ActionID: t.ID, Revision: revision, Mark: a.Mark,
		SourceSnapshot: a.SourceSnapshot, Launch: a.Launch, LaunchDigest: digest(a.Launch), LaunchReceipt: a.Receipt, AdmissionPending: a.AdmissionPending,
		Question: t.Question, Mode: t.Mode, ObservedRoot: t.ObservedRoot, Receipt: t.Receipt,
		NextOffset: t.NextOffset, Acknowledged: t.Acknowledged, PayloadDigest: hex.EncodeToString(payloadDigest[:]),
	}
	if a.Receipt != nil {
		out.Child = a.Receipt.Child
	}
	if t.RefusedBeforeSend {
		out.InputDigest = t.Receipt.Digest
	} else if a.Target != nil {
		input := t.input(*a.Target)
		out.Input = &input
		out.InputDigest = digest(input)
	}
	if t.Sealed {
		out.Result = t.Transfer
	}
	return out
}

func historyScope(snap api.ReviewSnapshot) bool {
	if len(snap.Parts) == 0 {
		return false
	}
	first := snap.Parts[0].Source
	for _, p := range snap.Parts {
		if p.Source.Kind != "item" || p.Source.Thread != first.Thread || p.Source.Provider != first.Provider || p.Source.Cutoff == "" {
			return false
		}
	}
	return true
}

func validateLaunch(l api.ReviewAsideLaunch) error {
	s := l.Setup
	if err := ValidateSnapshot(l.Snapshot); err != nil {
		return err
	}
	_, err := machine.Parse(s.Machine)
	if err != nil || !sessions.ValidSessionRef(s.Supervisor) || s.Profile == "" || s.CWD == "" || l.SnapshotDigest != digest(l.Snapshot) {
		return ErrInvalid
	}
	if s.Origin != nil && (!validTarget(*s.Origin) || s.Origin.Session != l.Snapshot.Session || s.Origin.Profile != s.Profile) {
		return ErrInvalid
	}
	switch s.Scope {
	case "through":
		if s.Machine != l.Snapshot.Session.Machine || !historyScope(l.Snapshot) {
			return ErrInvalid
		}
	case "excerpt":
	default:
		return ErrInvalid
	}
	b, _ := api.EncodeJSON(l)
	if len(b) > api.RequestBodyLimit {
		return ErrOversize
	}
	return nil
}

// AsideOrigin is written only by the source that exported a verified provider selection.
type AsideOrigin struct {
	SettingsDigest string
	Target         api.ReviewTarget
	CWD            string
	Model, Effort  *string
}

func (s *Store) AttestAside(snap api.ReviewSnapshot, origin AsideOrigin) error {
	if err := ValidateSnapshot(snap); err != nil {
		return err
	}
	target, cwd, settingsDigest := origin.Target, origin.CWD, origin.SettingsDigest
	if len(settingsDigest) != 64 || strings.Trim(settingsDigest, "0123456789abcdef") != "" || !filepath.IsAbs(cwd) ||
		!validTarget(target) || target.Session != snap.Session || target.Session.Machine != s.machine ||
		!historyScope(snap) || target.Thread != snap.Parts[0].Source.Thread || !strings.EqualFold(target.Foreground.Provider, snap.Parts[0].Source.Provider) {
		return ErrInvalid
	}

	// Either exact export can be sent after the source has closed. A client
	// cannot gain authority for other context by clipping it during lookup.
	keys := [...]string{digest(snap), digest(snap.SelectionOnly())}
	return s.update(func(d *document) error {
		if d.AsideOrigins == nil {
			d.AsideOrigins = make(map[string]AsideOrigin)
		}
		for _, key := range keys {
			if prev, ok := d.AsideOrigins[key]; ok && !reflect.DeepEqual(prev, origin) {
				return ErrStale
			}
			d.AsideOrigins[key] = origin
		}
		return nil
	})
}
func (s *Store) AsideOrigin(l api.ReviewAsideLaunch) (origin AsideOrigin, err error) {
	if l.SnapshotDigest != digest(l.Snapshot) {
		return origin, ErrStale
	}
	err = s.read(func(d *document) error {
		var ok bool
		origin, ok = d.AsideOrigins[l.SnapshotDigest]
		if !ok || len(origin.SettingsDigest) != 64 || origin.Target.Profile != l.Setup.Profile || origin.CWD != l.Setup.CWD ||
			l.Setup.Origin != nil && *l.Setup.Origin != origin.Target {
			return ErrStale
		}
		return nil
	})
	return
}

// ClaimAsideLaunch commits ownership before tmux can receive a create. A fresh
// gateway can observe an abandoned claim but can never spend it again.
func (s *Store) ClaimAsideLaunch(id string, l api.ReviewAsideLaunch) (out api.ReviewAsideChild, owned bool, err error) {
	if _, ok := api.JobIDBytes(id); !ok || l.Setup.Machine != s.machine {
		return out, false, ErrInvalid
	}
	if err = validateLaunch(l); err != nil {
		return
	}
	key := digest(l)
	err = s.update(func(d *document) error {
		if prior, ok := d.AsideLaunches[id]; ok {
			if prior.Digest != key {
				return ErrStale
			}
			out = prior
			return nil
		}
		if d.AsideLaunches == nil {
			d.AsideLaunches = make(map[string]api.ReviewAsideChild)
		}
		if s.launching == nil {
			s.launching = make(map[string]bool)
		}
		out = api.ReviewAsideChild{AsideID: id, Digest: key, State: "launching", Supervisor: &l.Setup.Supervisor}
		d.AsideLaunches[id] = out
		s.launching[id] = true
		owned = true
		return nil
	})
	if err != nil && owned {
		s.mu.Lock()
		delete(s.launching, id)
		s.mu.Unlock()
		owned = false
	}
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
	return s.update(func(d *document) error {
		if !s.launching[child.AsideID] {
			return ErrStale
		}
		delete(s.launching, child.AsideID)
		d.AsideLaunches[child.AsideID] = child
		return nil
	})
}

func (s *Store) ReserveAside(handle, id, action string, r api.ReviewAsideTurnRequest) (out api.ReviewAsideTurn, err error) {
	if _, ok := api.JobIDBytes(id); !ok {
		return out, ErrInvalid
	}
	if _, ok := api.JobIDBytes(action); !ok || id == action || (r.Mark == nil) != (r.Setup == nil) ||
		(r.Mode != "direct" && r.Mode != "queue") || strings.TrimSpace(r.Question) == "" || strings.ContainsRune(r.Question, 0) || len(r.ObservedRoot) > 256 {
		return out, ErrInvalid
	}
	err = s.update(func(d *document) error {
		c, err := d.collection(handle)
		if err != nil {
			return err
		}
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
		payload := r.Question
		if a == nil {
			if r.Mark == nil {
				return ErrMissing
			}
			index := c.markIndex(r.Mark.ID)
			if index < 0 {
				return ErrMissing
			}
			m := c.Marks[index].Mark
			if m.Revision != r.Mark.Revision {
				return RevisionConflict{m.Revision}
			}
			l := api.ReviewAsideLaunch{Setup: *r.Setup, Snapshot: m.Snapshot, SnapshotDigest: digest(m.Snapshot)}
			var full *api.ReviewSnapshot
			err := validateLaunch(l)
			if errors.Is(err, ErrOversize) {
				full = &m.Snapshot
				l.Snapshot = m.Snapshot.SelectionOnly()
				l.SnapshotDigest = digest(l.Snapshot)
				err = validateLaunch(l)
			}
			if err != nil {
				return err
			}
			a = &homeAside{Mark: *r.Mark, Launch: l, SourceSnapshot: full}
			if c.Asides == nil {
				c.Asides = make(map[string]*homeAside)
			}
			c.Asides[id] = a
			payload = RenderAsideQuestion(&m, r.Question)
		} else if r.Mark != nil || a.Target == nil {
			return ErrStale
		}
		t := asideTurn{
			ID: action, RequestDigest: key, Question: r.Question, Payload: payload,
			Mode: r.Mode, ObservedRoot: r.ObservedRoot, WantResult: true,
		}
		var target api.ReviewTarget
		if a.Target == nil {
			target = minimumAsideTarget(a.Launch.Setup)
		} else {
			target = *a.Target
		}
		if err := validateInput(t.input(target)); err != nil {
			return err
		}
		d.changed(c)
		t.Sequence = c.Revision
		a.Turns = append(a.Turns, t)
		out = a.view(id, &t, c.Revision)
		return nil
	})
	return
}

func (d *document) aside(handle, id, action string) (*collection, *homeAside, *asideTurn, error) {
	c, err := d.collection(handle)
	if err != nil {
		return nil, nil, nil, err
	}
	a := c.Asides[id]
	if a == nil {
		return nil, nil, nil, ErrMissing
	}
	t := a.turn(action)
	if t == nil {
		return nil, nil, nil, ErrMissing
	}
	return c, a, t, nil
}
func (s *Store) AsideTurn(handle, id, action string) (out api.ReviewAsideTurn, err error) {
	err = s.read(func(d *document) error {
		c, a, t, err := d.aside(handle, id, action)
		if err != nil {
			return err
		}
		out = a.view(id, t, c.Revision)
		return nil
	})
	return
}
func (s *Store) BindAside(handle, id, action string, b api.ReviewAsideBinding) (out api.ReviewAsideTurn, err error) {
	err = s.update(func(d *document) error {
		c, a, t, err := d.aside(handle, id, action)
		if err != nil {
			return err
		}
		l := b.Launch
		if b.AdmissionPending && (l.State != "refused" || b.Target != nil) {
			return ErrInvalid
		}
		if l.AsideID != id || l.Digest != digest(a.Launch) || len(l.Reason) > 256 {
			return ErrStale
		}
		if a.Receipt != nil {
			prior := *a.Receipt
			// Readiness is observed after durable creation; the terminal cannot change.
			if prior.State == "created" && prior.Ready == nil {
				if l.State == "refused" {
					prior.State, prior.Reason = l.State, l.Reason
				}
				prior.Ready = l.Ready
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
			child := api.SessionRef{Machine: a.Launch.Setup.Machine, TmuxID: l.Child.TmuxID, IdentityToken: l.Child.IdentityToken}
			if !sessions.ValidSessionRef(child) {
				return ErrInvalid
			}
			if b.Target != nil {
				if l.Ready == nil || *l.Ready != *b.Target || b.Target.Session != child || b.Target.PaneID != l.Child.PaneID ||
					b.Target.Profile != a.Launch.Setup.Profile || a.Target != nil && *a.Target != *b.Target {
					return ErrStale
				}
				if a.Target == nil {
					input := t.input(*b.Target)
					if err := validateInput(input); errors.Is(err, ErrOversize) {
						// The supervised child exists. Settle this question at home
						// before exposing any dispatchable input to a paired client.
						t.RefusedBeforeSend = true
						t.Receipt = &api.ReviewReceipt{
							ActionID: action, Target: *b.Target, Digest: digest(input), State: "refused",
							Reason: "question not sent. the input exceeds the limit for this child.",
						}
					} else if err != nil {
						return err
					}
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
	err = s.update(func(d *document) error {
		c, a, t, err := d.aside(handle, id, action)
		if err != nil {
			return err
		}
		out = a.view(id, t, c.Revision)
		if out.Input == nil || r.ActionID != action || r.Target != out.Input.Target || r.Digest != out.InputDigest || !advance(t.Receipt, r) {
			return ErrStale
		}
		if !validReceipt(t.Mode, r) {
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
		len(p.SHA256) != 64 || strings.Trim(p.SHA256, "0123456789abcdef") != "" ||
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
func (s *Store) PutAsidePage(handle, id, action string, p api.ReviewAsidePage) (out api.ReviewAsideTurn, err error) {
	data, err := pageData(p)
	if err != nil {
		return out, err
	}
	badHash := false
	err = s.update(func(d *document) error {
		c, a, t, err := d.aside(handle, id, action)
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
			out = a.view(id, t, c.Revision)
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
		out = a.view(id, t, c.Revision)
		return nil
	})
	if err == nil && badHash {
		return out, ErrStale
	}
	return
}
func (s *Store) AsidePage(handle, id, action string, offset int) (p api.ReviewAsidePage, err error) {
	err = s.read(func(d *document) error {
		_, _, t, err := d.aside(handle, id, action)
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

// Recommit even a matching acknowledgement before unlink. An earlier rename
// may have succeeded while syncing the review document directory failed.
func (s *Store) AckAsideResult(receipt api.ReviewReceipt, m api.ReviewAsideResult) error {
	action := receipt.ActionID
	path := s.workerResultPath(action)
	page, resultErr := jobs.ReadReviewResult(path, receipt, 0)
	err := s.update(func(d *document) error {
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
			return nil
		}
		if resultErr != nil {
			return resultErr
		}
		if m.ActualRoot != claim.Receipt.ActualRoot || m.State != page.State || m.Reason != page.Reason || m.SHA256 != page.SHA256 || m.Length != page.Length {
			return ErrStale
		}
		s.resultRetirements = nil // the rename may become visible even if the directory sync fails
		d.Retired[key] = fingerprint
		return nil
	})
	if err != nil {
		return err
	}
	return privatefile.Remove(path)
}

// SettleAsideStartup races the ready observation against a definite failure.
// The first durable observation owns the outcome and every reader gets it.
func (s *Store) SettleAsideStartup(id string, ready *api.ReviewTarget, reason string) (out api.ReviewAsideChild, err error) {
	err = s.update(func(d *document) error {
		out = d.AsideLaunches[id]
		if out.State != "created" || out.Ready != nil {
			return nil
		}
		if ready == nil {
			out.State, out.Reason = "refused", reason
		} else {
			out.Ready = ready
		}
		d.AsideLaunches[id] = out
		return nil
	})
	return
}
