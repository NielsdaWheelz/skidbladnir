package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func readPlan(row *sql.Row) (p api.ClosePlan, err error) {
	var data []byte
	if err = row.Scan(&data); err == nil {
		err = json.Unmarshal(data, &p)
	}
	return
}

func (s *CloseService) Plan(ctx context.Context, k api.OperationKey) (api.ClosePlan, error) {
	return readPlan(s.Store.db.QueryRowContext(ctx, "SELECT plan FROM close_plan WHERE incarnation=? AND id=?", k.Incarnation, k.ID))
}

func (s *CloseService) confirm(ctx context.Context, tx *sql.Tx, k api.OperationKey, c api.CloseCommand) (api.LifecycleCloseResult, error) {
	p, err := readPlan(tx.QueryRowContext(ctx, "SELECT plan FROM close_plan WHERE incarnation=? AND id=?", k.Incarnation, c.Plan))
	if err != nil {
		return api.LifecycleCloseResult{}, err
	}
	if len(p.Members) == 0 || p.Digest != c.Digest || p.RunAs != c.RunAs {
		return api.LifecycleCloseResult{}, ErrFamilyChanged
	}
	a := api.CloseAttempt{Root: p.Members[0].Target.Address, Plan: api.OperationKey{ID: p.ID, Incarnation: k.Incarnation}, ID: k.ID, Digest: p.Digest}
	_, err = tx.ExecContext(ctx, "INSERT INTO close_attempt(plan_incarnation,plan,id,decision) VALUES(?,?,?,'preparing')", k.Incarnation, p.ID, k.ID)
	return api.LifecycleCloseResult{Phase: "closing", Attempt: &a}, err
}

func (s *CloseService) Decision(ctx context.Context, a api.CloseAttempt) (api.CloseDecision, error) {
	d := api.CloseDecision{Attempt: a}
	if !s.local(a.Root) || !a.Plan.Valid() || !api.ValidUUID(a.ID) {
		return d, ErrFamilyChanged
	}
	var b []byte
	err := s.Store.db.QueryRowContext(ctx, "SELECT c.plan,a.decision FROM close_plan c JOIN close_attempt a ON a.plan_incarnation=c.incarnation AND a.plan=c.id WHERE c.incarnation=? AND c.id=? AND a.id=?", a.Plan.Incarnation, a.Plan.ID, a.ID).Scan(&b, &d.Decision)
	if err != nil {
		return d, err
	}
	if err = json.Unmarshal(b, &d.Plan); err != nil {
		return d, err
	}
	if len(d.Plan.Members) == 0 || d.Plan.Members[0].Target.Address != a.Root || d.Plan.Digest != a.Digest {
		return d, ErrCloseConflict
	}
	d.Historical, err = s.historical(ctx, a.Plan.Incarnation)
	return d, err
}

func who(a api.CloseAttempt, m api.CloseMember) api.CloseParticipant {
	return api.CloseParticipant{Attempt: a, Instance: m.Target.Address.Instance, Incarnation: m.Incarnation}
}

func (s *CloseService) memberStatus(ctx context.Context, a api.CloseAttempt, m api.CloseMember) (api.MemberReceipt, error) {
	q := who(a, m)
	var r api.MemberReceipt
	var err error
	if s.local(m.Target.Address) {
		r, err = s.ParticipantStatus(ctx, q)
	} else if s.Peers != nil {
		r, err = s.Peers.ParticipantStatus(ctx, m.Target.Address, q)
	} else {
		err = ErrCloseUnavailable
	}
	if err == nil && (r.Participant != q || r.Historical) {
		return r, ErrCloseConflict
	}
	return r, err
}

// Commit verifies every durable receipt directly. A participant cannot release
// its prepare between this read and commit without the root's durable abort.
func (s *CloseService) Decide(ctx context.Context, a api.CloseAttempt, choice string) (api.CloseDecision, error) {
	d, err := s.Decision(ctx, a)
	if err != nil {
		return d, err
	}
	if d.Historical {
		return d, ErrIncarnation
	}
	if choice != "commit" && choice != "abort" {
		return d, ErrFamilyChanged
	}
	if d.Decision == choice {
		return d, nil
	}
	if d.Decision != "preparing" {
		return d, ErrCloseConflict
	}
	if choice == "commit" {
		for _, m := range d.Plan.Members {
			r, err := s.memberStatus(ctx, a, m)
			if err != nil {
				return d, err
			}
			if r.Phase != "prepared" {
				return d, ErrFamilyPending
			}
		}
	}
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, a.Plan.Incarnation); err != nil {
			return err
		}
		for _, m := range d.Plan.Members {
			if err := checkRestoredPeer(ctx, tx, m.Target.Address.Enrollment, m.Incarnation); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE close_attempt SET decision=? WHERE plan_incarnation=? AND plan=? AND id=? AND decision='preparing'", choice, a.Plan.Incarnation, a.Plan.ID, a.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCloseConflict
		}
		if choice == "abort" {
			return updateClose(ctx, tx, api.OperationKey{Incarnation: a.Plan.Incarnation, ID: a.ID}, api.LifecycleCloseResult{Phase: "refused", Reason: "plan_aborted", Attempt: &a})
		}
		return nil
	})
	if err != nil {
		return d, err
	}
	d.Decision = choice
	return d, nil
}

func (s *CloseService) verifiedPlan(ctx context.Context, q api.CloseParticipant) (d api.CloseDecision, m api.CloseMember, err error) {
	if !q.Attempt.Root.Valid() || !q.Attempt.Plan.Valid() || !api.ValidUUID(q.Attempt.ID) || !api.ValidUUID(string(q.Instance)) || q.Incarnation != s.Store.Incarnation() {
		err = ErrFamilyChanged
		return
	}
	if s.local(q.Attempt.Root) {
		d, err = s.Decision(ctx, q.Attempt)
	} else if s.Peers != nil {
		d, err = s.Peers.Decision(ctx, q.Attempt)
	} else {
		err = ErrCloseUnavailable
	}
	if err != nil {
		return
	}
	if d.Historical {
		return d, m, ErrIncarnation
	}
	sum := d.Plan
	sum.Digest = ""
	raw, err := api.EncodeJSON(sum)
	if err != nil {
		return d, m, err
	}
	if closeDigest(raw) != q.Attempt.Digest {
		return d, m, ErrCloseConflict
	}
	if d.Attempt != q.Attempt || d.Plan.ID != q.Attempt.Plan.ID || d.Plan.Digest != q.Attempt.Digest || len(d.Plan.Members) == 0 || d.Plan.Members[0].Target.Address != q.Attempt.Root {
		err = ErrFamilyChanged
		return
	}
	for _, candidate := range d.Plan.Members {
		if who(q.Attempt, candidate) == q && s.local(candidate.Target.Address) {
			m = candidate
			return
		}
	}
	err = ErrFamilyChanged
	return
}

const participantQuery = "SELECT receipt FROM participant WHERE root=? AND plan_incarnation=? AND plan=? AND attempt=? AND instance=?"

func memberKey(q api.CloseParticipant) []any {
	return []any{q.Attempt.Root.Host, q.Attempt.Plan.Incarnation, q.Attempt.Plan.ID, q.Attempt.ID, q.Instance}
}
func readMember(row *sql.Row, q api.CloseParticipant) (r api.MemberReceipt, err error) {
	var b []byte
	if err = row.Scan(&b); err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err == nil && r.Participant != q {
		err = ErrCloseConflict
	}
	return
}
func (s *CloseService) ParticipantStatus(ctx context.Context, q api.CloseParticipant) (api.MemberReceipt, error) {
	r, err := readMember(s.Store.db.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
	if err == nil {
		r.Historical, err = s.historical(ctx, q.Incarnation)
	}
	if err == nil && !r.Historical && r.ParentCleanup == "pending" {
		r.ParentCleanup, err = s.parentCleanup(ctx, q.Instance)
	}
	if err != nil || r.Historical || r.Phase != "dispatching" && r.Phase != "unresolved" || q.Incarnation != s.Store.Incarnation() {
		return r, err
	}
	if _, ok := s.Runtime.(closeObserver); !ok {
		return r, nil
	}
	_, m, err := s.verifiedPlan(ctx, q)
	if err != nil {
		return r, nil
	}
	effect, ok := s.observeEffect(ctx, api.OperationKey{ID: q.Attempt.ID, Incarnation: q.Incarnation}, m.Target, m.Mode)
	if !ok {
		return r, nil
	}
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, q.Attempt.Root.Enrollment, q.Attempt.Plan.Incarnation); err != nil {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, q.Incarnation); err != nil {
			return err
		}
		current, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
		if err != nil {
			return err
		}
		if current.Phase == "closed" || current.Phase == "refused" {
			r = current
			return nil
		}
		result, err := finishEffect(ctx, tx, m.Target, effect)
		if err != nil {
			return err
		}
		r.Phase, r.Effect, r.ParentCleanup = result.Phase, result.Effect, result.ParentCleanup
		if effect.Terminal == "observed_ended" && effect.ExitProof != "" {
			r.Phase = "observed_ended"
		}
		return saveMember(ctx, tx, r)
	})
	if errors.Is(err, ErrGated) {
		return r, nil
	}
	if err == nil {
		s.Store.publishCurrent(ctx)
	}
	return r, err
}

func saveMember(ctx context.Context, tx *sql.Tx, r api.MemberReceipt) error {
	b, err := api.EncodeJSON(r)
	if err != nil {
		return err
	}
	args := append(memberKey(r.Participant), r.Participant.Attempt.Digest, r.Phase, b)
	_, err = tx.ExecContext(ctx, `INSERT INTO participant(root,plan_incarnation,plan,attempt,instance,digest,phase,receipt) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(root,plan_incarnation,plan,attempt,instance) DO UPDATE SET phase=excluded.phase,receipt=excluded.receipt`, args...)
	if err != nil || r.Phase != "dispatching" && r.Phase != "refused" {
		return err
	}
	who := r.Participant
	slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE instance=?", who.Instance))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Phase == "dispatching" {
		return closeRecoveryMember(ctx, tx, slot.RecoverySlotRef, who)
	}
	if slot.Close == who.Attempt.Plan && slot.MemberRoot == who.Attempt.Root.Host && slot.MemberAttempt == who.Attempt.ID {
		return restoreRefusedRecoveryMember(ctx, tx, slot.RecoverySlotRef, who)
	}
	return nil
}

func containsChild(m api.CloseMember, t api.LiveTarget) bool {
	for _, c := range m.Children {
		if c == t {
			return true
		}
	}
	return false
}

// Parents prepare before their children. After commit, dispatch goes the other
// way and requires a positive receipt from every direct child.
func (s *CloseService) allowMember(ctx context.Context, action string, d api.CloseDecision, m api.CloseMember) error {
	switch action {
	case "abort":
		if d.Decision != "abort" {
			return ErrCloseConflict
		}
	case "prepare":
		if d.Decision != "preparing" {
			return ErrCloseConflict
		}
	case "execute":
		if d.Decision != "commit" {
			return ErrFamilyPending
		}
	default:
		return ErrFamilyChanged
	}
	if action == "abort" {
		return nil
	}
	for _, other := range d.Plan.Members {
		var needed string
		if action == "prepare" && containsChild(other, m.Target) {
			needed = "prepared"
		}
		if action == "execute" && containsChild(m, other.Target) {
			needed = "closed"
		}
		if needed == "" {
			continue
		}
		r, err := s.memberStatus(ctx, d.Attempt, other)
		if err != nil {
			return err
		}
		if needed == "closed" && (r.Phase == "refused" || r.Phase == "observed_ended" || r.Phase == "partial") {
			return errChildRefused
		}
		if r.Phase != needed {
			return ErrFamilyPending
		}
	}
	return nil
}

func (s *CloseService) Participant(ctx context.Context, q api.CloseParticipant, action string) (r api.MemberReceipt, err error) {
	d, m, err := s.verifiedPlan(ctx, q)
	if err != nil {
		return r, err
	}
	// A duplicate reads only its own committed disposition after the root check.
	prior, err := s.ParticipantStatus(ctx, q)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	if err == nil && (action == "prepare" && prior.Phase == "prepared" || action == "abort" && prior.Phase == "aborted" || action == "execute" && prior.Phase != "prepared") {
		return prior, nil
	}
	if _, imported := m.Target.Binding.(api.ImportedBinding); imported && action == "prepare" {
		check, ok := s.Runtime.(interface {
			CanCloseImported(context.Context, api.LiveTarget, string) bool
		})
		if !ok || !check.CanCloseImported(ctx, m.Target, m.Mode) {
			return r, ErrFamilyChanged
		}
	}
	admission := s.allowMember(ctx, action, d, m)
	if admission != nil && !errors.Is(admission, errChildRefused) {
		return r, admission
	}
	dispatch := false
	defer func() {
		if dispatch {
			s.executing.CompareAndDelete(q.Instance, q.Attempt.ID)
		}
	}()
	var provider string
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, q.Attempt.Root.Enrollment, q.Attempt.Plan.Incarnation); err != nil {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, q.Incarnation); err != nil {
			return err
		}
		prior, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
		missing := errors.Is(err, sql.ErrNoRows)
		if err != nil && !missing {
			return err
		}
		r = api.MemberReceipt{Participant: q}
		switch action {
		case "abort":
			if !missing && prior.Phase != "prepared" && prior.Phase != "aborted" {
				return ErrCloseConflict
			}
			r.Phase = "aborted"
		case "prepare":
			if !missing {
				if prior.Phase != "prepared" {
					return ErrCloseConflict
				}
				r = prior
				return nil
			}
			if _, managed := m.Target.Binding.(api.ManagedBinding); !managed {
				if _, err := closeProvider(ctx, tx, m.Target); err != nil {
					return err
				}
			}
			node, err := s.family(ctx, tx, m.Target)
			if err != nil {
				return err
			}
			if !validCloseMode(m.Target, m.Mode) {
				return ErrFamilyChanged
			}
			node.Mode = m.Mode
			node.Name = m.Name
			// Each child independently prepares its own exact execution. This
			// owner rechecks the logical links, not another owner's binding.
			node.Children = m.Children
			got, err := api.EncodeJSON(node)
			if err != nil {
				return err
			}
			expected, err := api.EncodeJSON(m)
			if err != nil {
				return err
			}
			if !bytes.Equal(got, expected) {
				return ErrFamilyChanged
			}
			if err := checkUnfenced(ctx, tx, q.Instance); err != nil {
				return err
			}
			r.Phase = "prepared"
		case "execute":
			if missing {
				return ErrFamilyPending
			}
			if prior.Phase != "prepared" {
				r = prior
				return nil
			}
			if errors.Is(admission, errChildRefused) {
				r.Phase = "refused"
				r.Effect = &api.CloseEffect{Phase: "refused", Reason: "child_refused", Terminal: "not_sent"}
				break
			}
			if s.Runtime == nil {
				return ErrCloseUnavailable
			}
			provider, err = closeProvider(ctx, tx, m.Target)
			if err != nil {
				return err
			}
			r.Phase = "dispatching"
			dispatch = true
			s.executing.Store(q.Instance, q.Attempt.ID)
			if _, err := tx.ExecContext(ctx, "UPDATE instance SET phase='closing' WHERE id=?", q.Instance); err != nil {
				return err
			}
		}
		if err := saveMember(ctx, tx, r); err != nil {
			return err
		}
		// Taking the prepare fence, or releasing it before dispatch, can hide
		// or reveal an incoming link while the endpoint remains active.
		if r.Phase == "prepared" || prior.Phase == "prepared" && (r.Phase == "aborted" || r.Phase == "refused") {
			_, err := tx.ExecContext(ctx, "UPDATE meta SET view_revision=view_revision+1")
			return err
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	s.Store.publishCurrent(context.WithoutCancel(ctx))
	if !dispatch {
		return r, nil
	}

	k := api.OperationKey{Incarnation: q.Incarnation, ID: q.Attempt.ID}
	effect := s.Runtime.CloseTarget(ctx, k, m.Target, m.Mode, provider, d.Plan.RunAs)
	ctx = context.WithoutCancel(ctx)
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, q.Attempt.Root.Enrollment, q.Attempt.Plan.Incarnation); err != nil {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, q.Incarnation); err != nil {
			return err
		}
		latest, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
		if err != nil {
			return err
		}
		if latest.Phase == "closed" || latest.Phase == "refused" {
			r = latest
			return nil
		}
		result, err := finishEffect(ctx, tx, m.Target, effect)
		if err != nil {
			return err
		}
		r.Phase, r.ParentCleanup = result.Phase, result.ParentCleanup
		if effect.Terminal == "observed_ended" && effect.ExitProof != "" {
			r.Phase = "observed_ended"
		} else if effect.Terminal == "not_sent" && effect.Interrupt == "written" {
			r.Phase = "partial"
		}
		r.Effect = result.Effect
		return saveMember(ctx, tx, r)
	})
	if err == nil {
		s.Store.publishCurrent(ctx)
	}
	return
}

// Historical observations may be displayed but cannot prove a live freeze or
// authorize dispatch after an offline restore or while the host is gated.
func (s *CloseService) historical(ctx context.Context, want api.StoreIncarnation) (bool, error) {
	var historical bool
	err := s.Store.db.QueryRowContext(ctx, "SELECT incarnation!=? OR gated OR EXISTS(SELECT 1 FROM workspace_restore) FROM meta WHERE singleton=1", want).Scan(&historical)
	return historical, err
}

var errChildRefused = errors.New("a confirmed child refused before effect")
