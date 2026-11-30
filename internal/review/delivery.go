package review

import (
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func validTarget(t api.ReviewTarget) bool {
	return sessions.ValidSessionRef(t.Session) && tmux.ValidID(t.PaneID, '%') &&
		api.ValidPeerForeground(t.Foreground) && t.Profile != "" && t.Account != "" &&
		len(t.Profile) <= 32 && len(t.Account) <= 256 && len(t.Thread) <= 256
}

func validateInput(input api.ReviewInput) error {
	if !validTarget(input.Target) || input.Payload == "" || strings.ContainsRune(input.Payload, 0) || len(input.ObservedRoot) > 256 {
		return ErrInvalid
	}
	switch input.Mode {
	case "insert":
		if input.WantResult || input.ObservedRoot != "" || input.EditorRevision <= 0 {
			return ErrInvalid
		}
	case "direct", "queue":
		if input.Target.Thread == "" || input.EditorRevision != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if len(input.Payload) > api.ReviewTextLimit {
		return ErrOversize
	}
	b, _ := api.EncodeJSON(input)
	if len(b) > api.RequestBodyLimit {
		return ErrOversize
	}
	return nil
}

func (c *collection) markState(ref api.ReviewMarkRef) string {
	for _, r := range slices.Backward(c.Deliveries) {
		a := r.Delivery
		if !slices.Contains(a.Marks, ref) {
			continue
		}
		if a.Receipt == nil {
			return "reserved"
		}
		if a.Receipt.State == "inserted" || a.Receipt.State == "refused" {
			continue
		}
		return a.Receipt.State
	}
	return "pending"
}

func (c *collection) reservation(id string) *reservation {
	for i := range c.Deliveries {
		if c.Deliveries[i].Delivery.ID == id {
			return &c.Deliveries[i]
		}
	}
	return nil
}

// One action UUID can name one home reservation, including after review deletion.
func (d *document) reserved(id string) bool {
	if _, ok := d.Retired[id]; ok {
		return true
	}
	for _, c := range d.Reviews {
		if c.reservation(id) != nil || c.Asides[id] != nil {
			return true
		}
		for _, a := range c.Asides {
			if a.turn(id) != nil {
				return true
			}
		}
	}
	return false
}

// Reserve freezes exactly the shown revisions and their destination in one durable edit.
func (s *Store) Reserve(handle, id, device string, req api.ReviewDeliveryRequest) (out api.ReviewDelivery, err error) {
	if _, ok := api.JobIDBytes(id); !ok || (len(req.Marks) > 0) == (req.Literal != nil) {
		return out, ErrInvalid
	}
	err = s.update(func(d *document) error {
		c, err := s.openCollection(d, handle, req.Session)
		if err != nil {
			return err
		}
		requestDigest := digest(req)
		if r := c.reservation(id); r != nil {
			if r.RequestDigest != requestDigest {
				return ErrStale
			}
			out = r.Delivery
			return nil
		}
		if d.reserved(id) {
			return ErrStale
		}
		var draftKey string
		var payload string
		var revision int
		if draft := req.Literal; draft != nil {
			revision, payload = draft.Revision, draft.Payload
			if revision <= 0 {
				return ErrInvalid
			}
			// A device owns its revision counter. Another paired device may have the same number.
			draftKey = digest(struct {
				Handle, Device string
				Revision       int
			}{handle, device, revision})
			if _, retired := d.Retired[draftKey]; retired {
				return ErrStale
			}
			for _, prior := range c.Deliveries {
				if prior.DraftKey != draftKey {
					continue
				}
				r := prior.Delivery.Receipt
				if r == nil || r.State != "refused" && r.State != "inserted" {
					return ErrStale
				}
			}
		} else {
			seen := map[string]bool{}
			marks := make([]api.ReviewMark, 0, len(req.Marks))
			for _, ref := range req.Marks {
				if seen[ref.ID] || ref.Revision <= 0 {
					return ErrInvalid
				}
				seen[ref.ID] = true
				index := c.markIndex(ref.ID)
				if index < 0 {
					return ErrMissing
				}
				m := c.Marks[index].Mark
				if m.Revision != ref.Revision {
					return RevisionConflict{m.Revision}
				}
				if c.markState(ref) != "pending" {
					return ErrStale
				}
				marks = append(marks, m)
			}
			payload, err = RenderMarks(marks)
		}
		if err != nil {
			return err
		}
		input := api.ReviewInput{Target: req.Target, Mode: req.Mode, ObservedRoot: req.ObservedRoot, EditorRevision: req.EditorRevision, Payload: payload}
		if err := validateInput(input); err != nil {
			return err
		}
		out = api.ReviewDelivery{ID: id, Input: input, Digest: digest(input), Marks: req.Marks, DraftRevision: revision}
		c.Deliveries = append(c.Deliveries, reservation{RequestDigest: requestDigest, DraftKey: draftKey, Delivery: out})
		d.changed(c)
		return nil
	})
	return
}

func (s *Store) Delivery(handle, id string) (out api.ReviewDelivery, err error) {
	err = s.read(func(d *document) error {
		c, err := d.collection(handle)
		if err != nil {
			return err
		}
		r := c.reservation(id)
		if r == nil {
			return ErrMissing
		}
		out = r.Delivery
		return nil
	})
	return
}

func validReceipt(mode string, r api.ReviewReceipt) bool {
	if len(r.Reason) > 256 || len(r.ActualRoot) > 256 {
		return false
	}
	switch r.State {
	case "accepted":
		return mode != "insert" && r.ActualRoot != ""
	case "steered":
		return mode == "direct" && r.ActualRoot != ""
	case "queued":
		return mode == "queue" && r.ActualRoot == ""
	case "inserted":
		return mode == "insert" && r.ActualRoot == ""
	case "claimed", "refused", "unknown":
		return r.ActualRoot == ""
	default:
		return false
	}
}

func advance(previous *api.ReviewReceipt, next api.ReviewReceipt) bool {
	if previous == nil || *previous == next {
		return true
	}
	switch previous.State {
	case "claimed":
		return next.State != "claimed"
	case "queued":
		return next.State == "accepted" || next.State == "refused" || next.State == "unknown"
	}
	return false
}

func (s *Store) Receipt(handle, id string, next api.ReviewReceipt) error {
	return s.update(func(d *document) error {
		c, err := d.collection(handle)
		if err != nil {
			return err
		}
		r := c.reservation(id)
		if r == nil {
			return ErrMissing
		}
		a := &r.Delivery
		if next.ActionID != id || next.Target != a.Input.Target || next.Digest != a.Digest {
			return ErrStale
		}
		if !validReceipt(a.Input.Mode, next) {
			return ErrInvalid
		}
		if !advance(a.Receipt, next) {
			return ErrStale
		}
		if a.Receipt != nil && *a.Receipt == next {
			return nil
		}
		a.Receipt = &next
		d.changed(c)
		return nil
	})
}

// ClaimInput persists the digest before the sole admitted caller can contact the actor.
func (s *Store) ClaimInput(id string, input api.ReviewInput) (api.ReviewReceipt, bool, error) {
	return s.claimInput(id, input, false)
}

// DiscardInput fences an unclaimed send at the only machine that can dispatch it.
func (s *Store) DiscardInput(id string, input api.ReviewInput) (api.ReviewReceipt, error) {
	receipt, _, err := s.claimInput(id, input, true)
	return receipt, err
}

func (s *Store) claimInput(id string, input api.ReviewInput, discard bool) (out api.ReviewReceipt, owned bool, err error) {
	if _, ok := api.JobIDBytes(id); !ok || input.Target.Session.Machine != s.machine {
		return out, false, ErrInvalid
	}
	if err := validateInput(input); err != nil {
		return out, false, err
	}
	expected := digest(input)
	err = s.update(func(d *document) error {
		if r, exists := d.Inputs[id]; exists {
			if r.Receipt.Digest != expected {
				return ErrStale
			}
			out = r.Receipt
			return nil
		}
		out = api.ReviewReceipt{ActionID: id, Target: input.Target, Digest: expected, State: "claimed"}
		if discard {
			out.State, out.Reason = "refused", "discarded before dispatch"
		} else {
			owned = true
			s.dispatching[id] = true
		}
		d.Inputs[id] = InputClaim{Mode: input.Mode, Receipt: out, WantResult: input.WantResult}
		return nil
	})
	if err != nil && owned {
		s.mu.Lock()
		delete(s.dispatching, id)
		s.mu.Unlock()
	}
	return out, owned && err == nil, err
}

// BindWorker records where to observe the worker before it can receive input.
// A changed tmux selection cannot retarget an observation of that action.
func (s *Store) BindWorker(id, socket string) error {
	return s.update(func(d *document) error {
		claim, ok := d.Inputs[id]
		if !ok || !s.dispatching[id] {
			return ErrStale
		}
		claim.Socket = socket
		d.Inputs[id] = claim
		return nil
	})
}

// Input returns the original claim and whether its dispatcher still owns the call.
func (s *Store) Input(id string, requireResult bool) (out InputClaim, active bool, err error) {
	err = s.read(func(d *document) error {
		claim, ok := d.Inputs[id]
		if !ok || requireResult && !claim.WantResult {
			return ErrMissing
		}
		if requireResult {
			s.resultRetirements = d.Retired
		}
		out, active = claim, s.dispatching[id]
		return nil
	})
	return
}

func (s *Store) FinishInput(next api.ReviewReceipt) (out api.ReviewReceipt, err error) {
	defer func() {
		s.mu.Lock()
		delete(s.dispatching, next.ActionID)
		s.mu.Unlock()
	}()
	err = s.update(func(d *document) error {
		claim, ok := d.Inputs[next.ActionID]
		prev := claim.Receipt
		if !ok {
			return ErrMissing
		}
		if !validReceipt(claim.Mode, next) {
			// The provider adapter could not prove the outcome it reported.
			next.State, next.ActualRoot, next.Reason = "unknown", "", "delivery unknown. inspect the destination."
		}
		if prev.Target != next.Target || prev.Digest != next.Digest {
			return ErrStale
		}
		out = prev
		if advance(&prev, next) {
			claim.Receipt = next
			d.Inputs[next.ActionID] = claim
			out = next
		}
		return nil
	})
	return
}
