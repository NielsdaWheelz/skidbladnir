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
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
	Context       api.ReviewContextManifest
	Receipt       *api.ReviewReceipt
	Transfer      *api.ReviewAsideResult
	NextOffset    int
	Sealed        bool
	Acknowledged  bool
}

func (t *asideTurn) input(target api.ReviewTarget, id, model, epoch string) api.ReviewInput {
	return api.ReviewInput{
		Target: target, Mode: "direct", WantResult: true, Scope: "child",
		SessionProtocol: api.ManagedSessionProtocol, Epoch: epoch,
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
		if a.Target != nil && api.ValidUUID(a.Receipt.ReadyEpoch) {
			input := t.input(*a.Target, id, a.Receipt.EffectiveModel, a.Receipt.ReadyEpoch)
			out.Input = &input
			out.InputDigest = digest(input)
		}
	}
	return out
}

func validateLaunch(l api.ReviewAsideLaunch) error {
	if l.SideChatFrom == nil && (l.Setup.ForkTurn != "" || l.Setup.EmptyFork) {
		return ErrInvalid
	}
	if l.SideChatFrom != nil && (l.Setup.EmptyFork == (l.Setup.ForkTurn != "") || l.Setup.ForkTurn != "" && !api.ValidReviewWorkID(l.Setup.ForkTurn)) {
		return ErrInvalid
	}
	if from := l.SideChatFrom; from != nil {
		if l.Context != nil || !api.ValidUUID(from.Epoch) || !api.ValidConversationID(from.EnvironmentID) ||
			!validTarget(from.Target) || !api.ValidUUID(from.Target.Thread) || from.ThroughTurn != "" && !api.ValidReviewWorkID(from.ThroughTurn) || from.Target.Session != l.Setup.Supervisor ||
			from.Target.Account != l.Setup.Account || from.Target.Profile != l.Setup.Profile ||
			from.Target.Foreground.Provider != l.Setup.Provider || l.Setup.CWD == "" {
			return ErrInvalid
		}
	} else if l.Context == nil || !ValidContextManifest(*l.Context) || l.Context.Destination != l.Setup {
		return ErrInvalid
	}
	data, _ := api.EncodeJSON(l)
	if len(data) > api.RequestBodyLimit {
		return ErrOversize
	}
	return nil
}

// ReserveAsideLaunch seals the review input under its original launch key.
// Only the lifecycle store may arm the provider effect.
func (s *Store) ReserveAsideLaunch(operation api.OperationKey, l api.ReviewAsideLaunch) (out api.ReviewAsideChild, err error) {
	id := operation.ID
	if !operation.Valid() || l.Setup.Placement.Launch != operation || l.Setup.Machine != s.machine || l.Context != nil && l.Context.ActionID == id {
		return out, ErrInvalid
	}
	if err = validateLaunch(l); err != nil {
		return
	}
	key := digest(l)
	err = s.update(func(d *document) error {
		if d.frozen(id) || l.Context != nil && d.frozen(l.Context.ActionID) {
			return ErrStale
		}
		if d.Questions[id].ActionID != "" || l.Context != nil && d.Questions[l.Context.ActionID].ActionID != "" {
			return ErrStale
		}
		if prior, ok := d.AsideLaunches[id]; ok {
			if prior.Digest != key || prior.Operation != operation {
				return ErrStale
			}
			out = prior
			return nil
		}
		var contextAction string
		if l.Context != nil {
			if err := s.verifyStagedContext(id, *l.Context); err != nil {
				if errors.Is(err, ErrMissing) && len(l.Context.Files) != 0 {
					return ErrContextStageMissing
				}
				return err
			}
			contextAction = l.Context.ActionID
		}
		if d.AsideLaunches == nil {
			d.AsideLaunches = make(map[string]api.ReviewAsideChild)
		}
		out = api.ReviewAsideChild{AsideID: id, Operation: operation, Digest: key, State: "launching", Supervisor: &l.Setup.Supervisor, ContextAction: contextAction, SideChatFrom: l.SideChatFrom, Destination: &l.Setup}
		d.AsideLaunches[id] = out
		return nil
	})
	return
}
func (s *Store) AsideChild(id string) (out api.ReviewAsideChild, err error) {
	err = s.read(func(d *document) error {
		var ok bool
		out, ok = d.AsideLaunches[id]
		if !ok {
			return ErrMissing
		}
		return nil
	})
	return
}

// SettleAsideBirth records the owner's result or observes its original launch
// after a gateway restart. The child cannot receive the question before readiness.
func (s *Store) SettleAsideBirth(operation api.OperationKey, birth api.AgentLaunchReceipt, live *api.LiveTarget) (out api.ReviewAsideChild, err error) {
	id := operation.ID
	err = s.update(func(d *document) error {
		var found bool
		if out, found = d.AsideLaunches[id]; !found {
			return ErrMissing
		}
		if operation != out.Operation || (birth.State == "created" && (birth.Target == nil || live == nil)) {
			return ErrStale
		}
		if out.State != "launching" && out.State != "unknown" {
			return nil
		}
		switch birth.State {
		case "created":
			out.Child = birth.Target
		case "unknown", "refused", "ended":
			out.Child = nil
		default:
			return ErrInvalid
		}
		out.State, out.Reason, out.Terminal, out.Live = birth.State, birth.Reason, birth.Terminal, live
		d.AsideLaunches[id] = out
		return nil
	})
	if err == nil && out.State == "refused" && out.ContextAction != "" {
		err = s.cleanupStagedContext(out.ContextAction, out.AsideID)
	}
	return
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

var ErrAsideBirthRetired = errors.New("predecessor aside birth is read-only")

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
		if d.frozen(action) {
			return ErrStale
		}
		key := digest(r)
		a := c.Asides[id]
		if a == nil && manifest.Destination.Placement.Launch.ID != id {
			return ErrAsideBirthRetired
		}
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
		prepared, err := readContext(s.contextPath("prepared", "", action))
		if errors.Is(err, os.ErrNotExist) || prepared.Canceled {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		if !prepared.Sealed || !reflect.DeepEqual(prepared.Manifest, manifest) {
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
		t := asideTurn{ID: action, RequestDigest: key, Context: manifest, Citations: r.CitationManifest}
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
			if prior.State == "unknown" {
				// Only the disposition of this same immutable birth may resolve.
				prior.State, prior.Reason, prior.Child, prior.Terminal = l.State, l.Reason, l.Child, l.Terminal
				prior.Live = l.Live
			}
			// Readiness is observed after durable creation; the terminal cannot change.
			if prior.State == "created" && prior.Ready == nil {
				if l.State == "refused" {
					prior.State, prior.Reason = l.State, l.Reason
				}
				prior.Ready, prior.ReadyEpoch, prior.EffectiveModel = l.Ready, l.ReadyEpoch, l.EffectiveModel
			}
			if !reflect.DeepEqual(prior, l) {
				return ErrStale
			}
		}
		switch l.State {
		case "created":
			if l.Child == nil || l.Terminal != nil {
				return ErrInvalid
			}
			child := l.Child.SessionRef(a.launch().Setup.Machine)
			if !sessions.ValidSessionRef(child) ||
				child.ConversationID != "" && *l.Child != (api.Target{ConversationID: id}) ||
				child.ConversationID == "" && !tmux.ValidID(l.Child.PaneID, '%') {
				return ErrInvalid
			}
			if b.Target != nil {
				if l.Ready == nil || *l.Ready != *b.Target || b.Target.Session != child || b.Target.PaneID != l.Child.PaneID ||
					!sameContextDestination(*b.Target, a.launch().Setup) || l.EffectiveModel == "" ||
					a.Target != nil && *a.Target != *b.Target {
					return ErrStale
				}
				if err := validateInput(t.input(*b.Target, id, l.EffectiveModel, l.ReadyEpoch)); err != nil {
					return err
				}

			}
		case "refused", "unknown", "ended":
			if b.Target != nil || l.Ready != nil || (l.State == "unknown" && (l.Child != nil || l.Terminal != nil)) {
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
		if out.Input == nil || r.ActionID != action || r.Target != out.Input.Target || r.Digest != out.InputDigest ||
			r.Epoch != out.Input.Epoch || !advance(t.Receipt, r) {
			return ErrStale
		}
		if !validReceipt("direct", r, "") {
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
		p.Length < 0 || p.Offset < 0 || p.Offset%api.ReviewPageSize != 0 || p.Offset > p.Length || p.Offset > 0 && p.Offset == p.Length {
		return nil, ErrInvalid
	}
	if p.Length > api.ReviewResultLimit {
		return nil, ErrOversize
	}
	data, err := base64.StdEncoding.Strict().DecodeString(p.Page)
	if err != nil || len(data) != min(api.ReviewPageSize, p.Length-p.Offset) {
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
		if t.Receipt == nil || t.Receipt.ActualRoot != p.ActualRoot || p.ActionID != action ||
			!api.ValidUUID(t.Receipt.Epoch) || !api.ValidSHA256(t.Receipt.Digest) || t.Receipt.AcceptedItem == "" ||
			p.Binding == nil || *p.Binding != t.Receipt.ResultBinding() ||
			t.Transfer != nil && *t.Transfer != meta || p.Offset > t.NextOffset {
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
		f, err := privatefile.Open(s.answerPath(handle, action))
		if err != nil {
			return err
		}
		p, err = resultPage(f, 0, action, *m, offset)
		if t.Receipt != nil && api.ValidUUID(t.Receipt.Epoch) {
			binding := t.Receipt.ResultBinding()
			p.Binding = &binding
		}
		return errors.Join(err, f.Close())
	})
	return
}

// SettleAsideStartup races the ready observation against a definite failure.
// The first durable observation owns the outcome and every reader gets it.
func (s *Store) SettleAsideStartup(id string, ready *api.ReviewTarget, epoch, model, reason string) (out api.ReviewAsideChild, err error) {
	err = s.update(func(d *document) error {
		out = d.AsideLaunches[id]
		if out.State != "created" || out.Ready != nil {
			return nil
		}
		if ready == nil {
			out.State, out.Reason = "refused", reason
		} else {
			out.Ready, out.ReadyEpoch, out.EffectiveModel = ready, epoch, model
		}
		d.AsideLaunches[id] = out
		return nil
	})
	if err == nil && out.State == "refused" && out.ContextAction != "" {
		err = s.cleanupStagedContext(out.ContextAction, out.AsideID)
	}
	return
}
