package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type CloseSelection struct {
	Target      api.LiveTarget
	Key         api.OperationKey
	Plan        *api.ClosePlan // The exact family that was reviewed, if any.
	RecoverPlan bool           // An observer with only a key may read the root's plan.
}

// CloseReceipt keeps proved terminal exit separate from conversation exit.
type CloseReceipt struct {
	result       api.LifecycleCloseResult
	ended        []api.LiveTarget
	terminalOnly []api.LiveTarget
}

func (r CloseReceipt) Result() api.LifecycleCloseResult { return r.result }
func (r CloseReceipt) Ended() []api.LiveTarget          { return slices.Clone(r.ended) }
func (r CloseReceipt) TerminalOnly() []api.LiveTarget   { return slices.Clone(r.terminalOnly) }
func (r CloseReceipt) Complete() bool {
	return r.result.Phase == api.CloseClosed && len(r.ended) != 0 && r.result.ParentCleanup == ""
}

func (s CloseSelection) matches(a api.CloseAttempt) bool {
	return a.Root == s.Target.Address && a.ID == s.Key.ID && a.Plan.Incarnation == s.Key.Incarnation &&
		a.Plan.Valid() && api.ValidSHA256(a.Digest)
}

func validClosePlan(p *api.ClosePlan, root api.LiveTarget, key api.OperationKey) bool {
	if p == nil || !key.Valid() || p.ID != key.ID || !api.ValidSHA256(p.Digest) || len(p.Members) < 2 ||
		p.Members[0].Target != root || p.Members[0].Incarnation != key.Incarnation {
		return false
	}
	seen := make(map[api.InstanceID]bool, len(p.Members))
	for _, m := range p.Members {
		i := m.Target.Address.Instance
		if !m.Target.Valid() || !api.ValidUUID(string(m.Incarnation)) || seen[i] {
			return false
		}
		seen[i] = true
	}
	return true
}

func validCloseEffect(e *api.CloseEffect, phase api.CloseEffectPhase, target api.LiveTarget) bool {
	if phase == api.EffectClosed {
		_, managed := target.Binding.(api.ManagedBinding)
		return e != nil && e.Phase == phase && e.ExitProof != "" &&
			(e.Writer == "provider_released" || !managed && e.Terminal == "closed")
	}
	if phase == api.EffectRefused {
		return e == nil || e.Phase == phase && e.ExitProof == "" &&
			(e.Interrupt == "" || e.Interrupt == "not_sent") && (e.Terminal == "" || e.Terminal == "not_sent") &&
			(e.Writer == "" || e.Writer == "retirement_refused")
	}
	return e == nil || phase == api.EffectUnresolved && e.Phase == phase
}

func terminalOnlyClose(e *api.CloseEffect, target api.LiveTarget) bool {
	_, native := target.BindingTarget()
	return native && e != nil && e.Phase == api.EffectUnresolved && e.Terminal == "outer_closed" && e.ExitProof != ""
}

func (s CloseSelection) CheckReceipt(r api.LifecycleCloseResult) (CloseReceipt, error) {
	bad := Failed("invalid_close_receipt", "unknown").Error
	if !s.Key.Valid() || !s.Target.Valid() || r.Root != s.Target.Address {
		return CloseReceipt{}, Failed("close_receipt_target_changed", "unknown").Error
	}
	checked := CloseReceipt{result: r}
	if r.Historical {
		return checked, nil
	}
	switch r.Phase {
	case api.CloseNeedsConfirmation, api.CloseClosing, api.CloseRefused, api.CloseUnresolved, api.CloseClosed:
	default:
		return CloseReceipt{}, bad
	}
	if r.ParentCleanup != "" && r.ParentCleanup != "pending" {
		return CloseReceipt{}, bad
	}
	if r.Phase == api.CloseNeedsConfirmation {
		if s.Plan != nil || !validClosePlan(r.Plan, s.Target, s.Key) || r.Attempt != nil || r.Effect != nil || len(r.Members) != 0 {
			return CloseReceipt{}, bad
		}
		return checked, nil
	}
	if r.Plan != nil {
		return CloseReceipt{}, bad
	}
	if r.Attempt == nil {
		if s.Plan != nil || len(r.Members) != 0 || !validCloseEffect(r.Effect, api.CloseEffectPhase(r.Phase), s.Target) {
			return CloseReceipt{}, bad
		}
		if r.Phase == api.CloseClosed {
			checked.ended = []api.LiveTarget{s.Target}
		} else if r.Phase == api.CloseUnresolved && terminalOnlyClose(r.Effect, s.Target) {
			checked.terminalOnly = []api.LiveTarget{s.Target}
		}
		return checked, nil
	}

	a := *r.Attempt
	if !s.matches(a) || !validClosePlan(s.Plan, s.Target, a.Plan) || s.Plan.Digest != a.Digest || r.Effect != nil {
		return CloseReceipt{}, bad
	}
	members := make(map[api.CloseParticipant]api.LiveTarget, len(s.Plan.Members))
	for _, m := range s.Plan.Members {
		members[api.CloseParticipant{Attempt: a, Instance: m.Target.Address.Instance, Incarnation: m.Incarnation}] = m.Target
	}
	for _, m := range r.Members {
		target, ok := members[m.Participant]
		if !ok {
			return CloseReceipt{}, bad
		}
		delete(members, m.Participant)
		if m.Historical {
			continue
		}
		switch m.Phase {
		case api.MemberClosed, api.MemberRefused, api.MemberUnresolved, api.MemberPrepared, api.MemberAborted, api.MemberDispatching, api.MemberUnavailable:
		default:
			return CloseReceipt{}, bad
		}
		if !validCloseEffect(m.Effect, api.CloseEffectPhase(m.Phase), target) {
			return CloseReceipt{}, bad
		}
		if m.Phase == api.MemberClosed {
			checked.ended = append(checked.ended, target)
		} else if m.Phase == api.MemberUnresolved && terminalOnlyClose(m.Effect, target) {
			checked.terminalOnly = append(checked.terminalOnly, target)
		}
	}
	if r.Phase == api.CloseClosed && len(checked.ended) != len(s.Plan.Members) ||
		r.Phase == api.CloseRefused && len(r.Members) != 0 {
		return CloseReceipt{}, bad
	}
	return checked, nil
}

func (c *Client) LifecycleClose(ctx context.Context, s CloseSelection, mode string, runAs api.CloseAuthority) (CloseReceipt, error) {
	cmd := api.CloseCommand{Kind: "leaf", Target: &s.Target, Mode: mode, RunAs: runAs}
	if p := s.Plan; p != nil {
		if p.RunAs != runAs || !validClosePlan(p, s.Target, api.OperationKey{Incarnation: s.Key.Incarnation, ID: p.ID}) {
			return CloseReceipt{}, Failed("close_plan_changed", "not_sent").Error
		}
		cmd = api.CloseCommand{Kind: "confirm", Plan: p.ID, Digest: p.Digest, RunAs: runAs}
	}
	r, err := c.closeReceipt(ctx, s, &cmd, http.MethodPut)
	if err == nil {
		return r, nil
	}
	if failure, ok := errors.AsType[*Failure](err); ok && failure.Dispatch == "not_sent" {
		return r, err
	}
	checked, observeErr := c.closeReceipt(ctx, s, &cmd, http.MethodGet)
	if observeErr != nil {
		return checked, errors.Join(err, observeErr)
	}
	return checked, nil
}

func (c *Client) ObserveLifecycleClose(ctx context.Context, s CloseSelection) (CloseReceipt, error) {
	return c.closeReceipt(ctx, s, nil, http.MethodGet)
}

func (c *Client) closeReceipt(ctx context.Context, s CloseSelection, cmd *api.CloseCommand, method string) (CloseReceipt, error) {
	a := s.Target.Address
	path := "/v2/closes/" + s.Key.String()
	var r api.LifecycleCloseResult
	var err error
	if method == http.MethodPut {
		r, err = lifecycleJSON[api.LifecycleCloseResult](ctx, c, a.Host, a.Enrollment, method, path, *cmd)
	} else {
		r, err = lifecycleCall[api.LifecycleCloseResult](ctx, c, a.Host, a.Enrollment, http.MethodGet, path, nil)
	}
	if err != nil {
		return CloseReceipt{}, err
	}
	if cmd != nil && !r.Historical && r.Plan != nil && r.Plan.RunAs != cmd.RunAs {
		return CloseReceipt{}, Failed("close_plan_changed", "unknown").Error
	}
	// A fresh CLI observer need not have cached the reviewed family. Recover
	// it from the root decision without ever resending the original command.
	if cmd == nil && s.RecoverPlan && !r.Historical && r.Root == a && s.Plan == nil && r.Attempt != nil && s.matches(*r.Attempt) {
		decision, err := c.Decision(ctx, *r.Attempt)
		if err != nil {
			return CloseReceipt{}, err
		}
		if decision.Historical || decision.Attempt != *r.Attempt {
			return CloseReceipt{}, Failed("close_plan_changed", "unknown").Error
		}
		s.Plan = &decision.Plan
	}
	return s.CheckReceipt(r)
}
