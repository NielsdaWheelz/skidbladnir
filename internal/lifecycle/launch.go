package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

var (
	ErrLaunchCommand  = errors.New("invalid launch command")
	ErrLaunchConflict = errors.New("the operation already has different arguments")
	ErrLaunchOwner    = errors.New("the operation belongs to another caller")
	ErrWriterClaim    = errors.New("a writer already holds this conversation; check the previous launch")
)

type LaunchRuntime interface {
	PrepareLifecycleTerminal(context.Context, api.StoreIncarnation, string) (sessions.LifecycleLaunchPermit, error)
	CreateLifecycleTerminal(context.Context, sessions.LifecycleLaunchPermit, sessions.TerminalInput) (sessions.ObservedSession, error)
	ObserveLifecycleTerminalDisplay(context.Context, sessions.LifecycleLaunchPermit) (api.OwnedBinding, sessions.Session, error)
	PrepareLifecycleAgent(context.Context, api.StoreIncarnation, string, api.AgentLaunchRequest, bool, bool) (sessions.LifecycleLaunchPermit, error)
	PrepareRecoveryAgent(context.Context, api.OperationKey, string, api.LaunchMode, api.AgentConversation, string, sessions.RecoveryTitle, sessions.RecoveryLaunchSettings) (sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, error)
	CreateLifecycleAgent(context.Context, sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, group.Label) (sessions.LifecycleAgentResult, error)
	CreateLifecycleAside(context.Context, sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, api.ReviewAsideLaunch) (sessions.LifecycleAgentResult, error)
	ObserveLifecycleAgent(context.Context, sessions.LifecycleLaunchPermit) (sessions.LifecycleAgentResult, error)
	ObserveWorkloadStart(context.Context, sessions.LifecycleLaunchPermit) (workload.Start, error)
	PresentCodexOpen(context.Context, api.AgentConversation, api.LifecycleLaunchReceipt) api.LifecycleLaunchReceipt
	MatchLifecycleWriter(context.Context, sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, api.SessionBinding) (api.AgentLaunchReceipt, error)
	ObserveManagedCodexExit(context.Context, sessions.LifecycleLaunchPermit, string, api.ManagedBinding) string
	RevokeLifecycleLaunch(context.Context, sessions.LifecycleLaunchPermit) (bool, error)
}

type LaunchService struct {
	Store       *Store
	Runtime     LaunchRuntime
	ParentProof func(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
}

type launchSelection struct {
	shell     *api.ShellCreate
	source    *api.LiveTarget
	aside     *api.ReviewAsideLaunch
	options   api.AgentLaunchRequest
	saved     *api.SavedAddress
	admission *api.ChildAdmission
	original  api.OperationKey
	choice    *api.ResolveRecoveryCreate
	label     group.Label
}

func selectCreate(command api.CreateCommand) (launchSelection, error) {
	var s launchSelection
	switch c := command.(type) {
	case api.ShellCreate:
		s.shell, s.admission = &c, c.Placement
	case api.ShellFromCreate:
		if !c.Source.Valid() {
			return s, ErrLaunchCommand
		}
		s.shell, s.source = &api.ShellCreate{}, &c.Source
	case api.AgentCreate:
		s.options, s.admission = c.Options, c.Placement
	case api.AsideCreate:
		setup := c.Launch.Setup
		name := "ask-" + setup.Placement.Launch.ID
		if c.Launch.SideChatFrom != nil {
			name = "fork-" + setup.Placement.Launch.ID
		}
		s.options = api.AgentLaunchRequest{
			LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol,
			Profile: setup.Profile, CWD: setup.CWD, ExpectedAccount: setup.Account, OptionalTmuxName: &name,
		}
		if setup.Model != "" {
			s.options.Model = &setup.Model
		}
		if setup.Effort != "" {
			s.options.Effort = &setup.Effort
		}
		s.admission, s.aside = &c.Launch.Setup.Placement, &c.Launch
		if c.Launch.SideChatFrom != nil {
			s.source = &setup.Placement.Parent
		}
	case api.ResumeCreate:
		if c.Options.Assignment != nil || c.Options.DelegationModes != nil || c.Options.DelegatedWorktree != nil {
			return s, ErrLaunchCommand
		}
		s.options, s.saved, s.admission = c.Options, &c.Saved, c.Placement
	case api.ExactResumeCreate:
		if !c.Prior.Valid() || c.RunAs != nil && !c.RunAs.UsesSelectedLogin() {
			return s, ErrLaunchCommand
		}
		s.original, s.saved = c.Prior, &c.Expected
		s.options = api.AgentLaunchRequest{RunAs: c.RunAs}
	case api.ResolveRecoveryCreate:
		if !c.Valid() {
			return s, ErrLaunchCommand
		}
		return launchSelection{saved: &c.Saved, choice: &c}, nil
	default:
		return s, ErrLaunchCommand
	}
	if s.options.Parent != nil || s.options.Admission != "" || s.options.Conversation != nil || s.options.ResumeFrom != "" ||
		s.admission != nil && s.options.RunAs.UsesSelectedLogin() {
		return s, ErrLaunchCommand
	}
	if s.saved != nil {
		if !s.saved.Valid() || s.options.ForkFrom != nil {
			return s, ErrLaunchCommand
		}
		s.options.Conversation = &s.saved.Conversation
	}
	var label string
	if s.shell != nil {
		label = s.shell.Group
	} else if s.options.Group != nil {
		label = *s.options.Group
	}
	var err error
	s.label, err = group.Parse(label)
	if err != nil {
		return s, ErrLaunchCommand
	}
	if s.shell == nil && s.original == (api.OperationKey{}) && !s.options.ValidInterface() {
		return s, ErrLaunchCommand
	}
	return s, nil
}

type launchRecord struct {
	owner       string
	instance    api.InstanceID
	generation  sql.NullString
	phase       api.LaunchPhase
	request     []byte
	fingerprint []byte
	receipt     []byte
	permit      []byte
	executor    sql.NullString
}

const selectLaunch = `SELECT o.kind,o.owner,o.instance,i.runtime_birth,o.phase,o.request,o.fingerprint,o.receipt,o.permit,o.executor
	FROM operation o LEFT JOIN instance i ON i.id=o.instance WHERE o.incarnation=? AND o.id=?`

func readLaunch(row *sql.Row) (launchRecord, error) {
	var record launchRecord
	var kind string
	var instance sql.NullString
	err := row.Scan(&kind, &record.owner, &instance, &record.generation, &record.phase, &record.request, &record.fingerprint, &record.receipt, &record.permit, &record.executor)
	if err == nil && kind != "launch" {
		err = ErrLaunchConflict
	}
	record.instance = api.InstanceID(instance.String)
	return record, err
}

func launchReceipt(key api.OperationKey, record launchRecord) (api.LifecycleLaunchReceipt, error) {
	receipt := api.LifecycleLaunchReceipt{Operation: key, Phase: record.phase}
	if record.receipt != nil {
		if err := json.Unmarshal(record.receipt, &receipt); err != nil {
			return receipt, err
		}
	}
	if record.receipt == nil {
		command, err := api.DecodeCreateCommand(record.request)
		if err != nil {
			return receipt, err
		}
		selected, err := selectCreate(command)
		if err != nil {
			return receipt, err
		}
		receipt.Placement = selected.admission
	}
	return receipt, nil
}

func (s LaunchService) reserve(ctx context.Context, owner string, key api.OperationKey, request []byte, selectLaunchOptions launchSelection) (r launchRecord, err error) {
	digest := sha256.Sum256(request)
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		var err error
		r, err = readLaunch(tx.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
		switch {
		case err == nil:
			if r.owner != owner {
				return ErrLaunchOwner
			}
			if !bytes.Equal(r.fingerprint, digest[:]) {
				return ErrLaunchConflict
			}
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		r = launchRecord{owner: owner, instance: api.InstanceID(api.NewUUID()), phase: api.LaunchReserved, request: request}
		r.generation = sql.NullString{String: string(r.instance), Valid: true}
		if selectLaunchOptions.aside != nil || selectLaunchOptions.options.DelegationModes != nil || owner == backgroundLaunchOwner {
			r.generation.String = key.ID
		}
		if assignment := selectLaunchOptions.options.Assignment; assignment != nil {
			r.generation.String = api.AssignmentLaunchID(assignment.InputID)
			var historical bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM operation WHERE kind='launch' AND incarnation!=? AND id=?)",
				key.Incarnation, r.generation.String).Scan(&historical); err != nil {
				return err
			}
			if historical {
				return ErrLaunchConflict
			}
		}
		if a := selectLaunchOptions.admission; a != nil {
			d, readErr := readDisposition(tx.QueryRowContext(ctx, "SELECT request,phase,child FROM birth_admission WHERE id=?", a.ID), *a)
			if readErr == nil && d.Phase == "canceled" {
				r.phase = api.LaunchCanceled
				r.receipt, err = api.EncodeJSON(api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchCanceled, Admission: a.ID, Placement: a})
				if err != nil {
					return err
				}
			} else if err := bindBirth(ctx, tx, *a, "reserved", nil); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO instance(id,phase,runtime_birth) VALUES(?,?,?)", r.instance, r.phase, r.generation.String); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance,receipt)
			VALUES(?,?,?,'launch',?,?,?,?,?)`, key.Incarnation, key.ID, owner, request, digest[:], r.phase, r.instance, r.receipt)
		return err
	})
	return
}

func (s LaunchService) Put(ctx context.Context, owner, assignmentCaller string, key api.OperationKey, command api.CreateCommand, admit func(context.Context) error) (api.LifecycleLaunchReceipt, error) {
	if _, aside := command.(api.AsideCreate); aside {
		return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
	}
	receipt, err := s.put(ctx, owner, assignmentCaller, key, command, admit, nil, nil, nil)
	if err != nil {
		return receipt, err
	}
	return s.presentLaunch(ctx, command, receipt), nil
}

// A completed operation owns one historical effect. Only saved native Codex
// visits need a new provider observation before exposing an open action.
func (s LaunchService) presentLaunch(ctx context.Context, command api.CreateCommand, receipt api.LifecycleLaunchReceipt) api.LifecycleLaunchReceipt {
	if receipt.Effects == nil || receipt.Effects.Interface != api.LaunchNative {
		return receipt
	}
	var selected api.AgentConversation
	switch cmd := command.(type) {
	case api.ResumeCreate:
		selected = cmd.Saved.Conversation
	case api.ExactResumeCreate:
		selected = cmd.Expected.Conversation
	case api.ResolveRecoveryCreate:
		selected = cmd.Saved.Conversation
	default:
		return receipt
	}
	if !strings.EqualFold(selected.Provider, "Codex") {
		return receipt
	}
	return s.Runtime.PresentCodexOpen(ctx, selected, receipt)
}

// Only reviewed commands reserve a shell's first input. The same offer is
// checked before reservation and at the serialized tmux birth.
func (s LaunchService) PutReviewedShell(ctx context.Context, owner string, key api.OperationKey, cwd string, check func(context.Context) error) (api.LifecycleLaunchReceipt, error) {
	if check == nil {
		return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
	}
	return s.put(ctx, owner, "", key, api.ShellCreate{CWD: cwd}, check, nil, check, nil)
}

type AsideFork struct {
	NativeID string
	State    string
	Reason   string
}

const asideLaunchOwner = "review aside"

func (s LaunchService) PutAside(ctx context.Context, key api.OperationKey, command api.AsideCreate, fork func(context.Context) AsideFork) (api.LifecycleLaunchReceipt, error) {
	if command.Launch.SideChatFrom != nil && !command.Launch.Setup.EmptyFork && fork == nil {
		return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
	}
	return s.put(ctx, asideLaunchOwner, "", key, command, nil, fork, nil, nil)
}

func (s LaunchService) GetAside(ctx context.Context, key api.OperationKey) (api.LifecycleLaunchReceipt, error) {
	return s.Get(ctx, asideLaunchOwner, key)
}

func (s LaunchService) put(ctx context.Context, owner, assignmentCaller string, key api.OperationKey, command api.CreateCommand, admit func(context.Context) error, fork func(context.Context) AsideFork, beforeBirth func(context.Context) error, managed *ManagedRecoveryLoss) (api.LifecycleLaunchReceipt, error) {
	if !key.Valid() || owner == "" {
		return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
	}
	command = api.NormalizeCreateCommand(command)
	request, err := api.EncodeCreateCommand(command)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	record, err := readLaunch(s.Store.db.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
	found := err == nil
	switch {
	case found:
		digest := sha256.Sum256(request)
		if record.owner != owner {
			return api.LifecycleLaunchReceipt{}, ErrLaunchOwner
		}
		if !bytes.Equal(record.fingerprint, digest[:]) {
			return api.LifecycleLaunchReceipt{}, ErrLaunchConflict
		}
		if record.phase != api.LaunchReserved || key.Incarnation != s.Store.incarnation {
			return s.observe(ctx, key, record)
		}
	case !errors.Is(err, sql.ErrNoRows):
		return api.LifecycleLaunchReceipt{}, err
	case key.Incarnation != s.Store.incarnation:
		return api.LifecycleLaunchReceipt{}, ErrIncarnation
	}
	selected, err := selectCreate(command)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	if selected.saved != nil && (selected.saved.Host != s.Store.host || selected.saved.Enrollment != s.Store.enrollment) {
		return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
	}
	if admit != nil {
		if err := admit(ctx); err != nil {
			if found && (errors.Is(err, ErrLaunchCommand) || errors.Is(err, ErrShellOfferChanged)) {
				return s.refuseReservation(ctx, key, record, selected.admission, err.Error())
			}
			return api.LifecycleLaunchReceipt{}, err
		}
	}
	if a := selected.admission; a != nil {
		if a.Launch != key || a.DestinationHost != s.Store.host || a.DestinationEnrollment != s.Store.enrollment || s.ParentProof == nil {
			return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
		}
		d, readErr := readDisposition(s.Store.db.QueryRowContext(ctx, "SELECT request,phase,child FROM birth_admission WHERE id=?", a.ID), *a)
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			return api.LifecycleLaunchReceipt{}, readErr
		}
		if d.Phase != "canceled" {
			proof, err := s.ParentProof(ctx, *a)
			if err != nil {
				return api.LifecycleLaunchReceipt{}, err
			}
			if proof.Historical || proof.Admission != *a || proof.Phase != "reserved" {
				if found {
					return s.refuseReservation(ctx, key, record, a, ErrFamilyChanged.Error())
				}
				return api.LifecycleLaunchReceipt{}, ErrFamilyChanged
			}
		}
	}
	if !found {
		record, err = s.reserve(ctx, owner, key, request, selected)
		if err != nil {
			return api.LifecycleLaunchReceipt{}, err
		}
	} else if selected.admission != nil {
		// Cancellation can retire both reservations between our two reads.
		record, err = readLaunch(s.Store.db.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
		if err != nil {
			return api.LifecycleLaunchReceipt{}, err
		}
	}
	if record.phase != api.LaunchReserved {
		return s.observe(ctx, key, record)
	}
	var permit sessions.LifecycleLaunchPermit
	var predecessor api.InstanceID
	var nativeOriginal bool
	var choice *recoveryAdmission
	if selected.choice != nil {
		var slot recoverySession
		auto := owner == backgroundLaunchOwner
		slot, permit, selected.options, err = s.prepareRecoveryChoice(ctx, key, record.generation.String, *selected.choice, auto, managed)
		choice = &recoveryAdmission{slot: slot, auto: auto, managed: managed}

	} else if selected.shell != nil {
		permit, err = s.Runtime.PrepareLifecycleTerminal(ctx, key.Incarnation, record.generation.String)
		// A reviewed command opens a shell at the user's request, including the memory editor.
		permit.Background = owner == backgroundLaunchOwner && beforeBirth == nil
		if err == nil && selected.source != nil {
			if binding, managed := selected.source.Binding.(api.ManagedBinding); managed {
				var writer api.ReviewConversation
				writer, err = s.Store.Writer(ctx, selected.source.Address.Instance)
				if err == nil && (writer.Account != binding.Account.Scope() || writer.Thread != binding.Conversation) {
					err = ErrBinding
				}
				permit.SourceProvider = writer.Provider
			}
		}
	} else {
		if selected.original != (api.OperationKey{}) {
			previous, readErr := readLaunch(s.Store.db.QueryRowContext(ctx, selectLaunch, selected.original.Incarnation, selected.original.ID))
			if readErr != nil || previous.instance == record.instance ||
				previous.phase != api.LaunchOpened && previous.phase != api.LaunchEnded && previous.phase != api.LaunchUnresolved {
				return s.refuseReservation(ctx, key, record, selected.admission, "the exact predecessor launch is unavailable")
			}
			if selected.options.RunAs.UsesSelectedLogin() && api.ValidEnrollment(owner) && api.ValidEnrollment(previous.owner) {
				nativeOriginal, err = s.Store.isExactNativeSaved(ctx, selected.original, *selected.saved)
				if err != nil {
					return api.LifecycleLaunchReceipt{}, err
				}
			}
			if !nativeOriginal {
				if previous.owner != owner && owner != backgroundLaunchOwner {
					return s.refuseReservation(ctx, key, record, selected.admission, "the exact predecessor launch is unavailable")
				}
				predecessor = previous.instance
			}
			selected.options.ResumeFrom = previous.generation.String
			if selected.options.ResumeFrom == "" {
				durable, err := launchReceipt(selected.original, previous)
				if err != nil || durable.Effects == nil || durable.Effects.State != "created" || !api.ValidUUID(durable.Effects.LaunchID) {
					return s.refuseReservation(ctx, key, record, selected.admission, "the exact predecessor birth could not be verified")
				}
				selected.options.ResumeFrom = durable.Effects.LaunchID
			}
			selected.options.LaunchProtocol = api.AgentLaunchProtocol
			selected.options.SessionProtocol = api.ManagedSessionProtocol
		}
		permit, err = s.Runtime.PrepareLifecycleAgent(ctx, key.Incarnation, record.generation.String, selected.options, owner == backgroundLaunchOwner, selected.aside != nil)
	}
	if err != nil {
		if ctx.Err() != nil {
			return launchReceipt(key, record)
		}
		return s.refuseReservation(ctx, key, record, selected.admission, err.Error())
	}
	if !record.generation.Valid || permit.Generation != record.generation.String {
		return s.refuseReservation(ctx, key, record, selected.admission, "the launch permit changed")
	}
	if aside := selected.aside; aside != nil && (permit.Conversation == nil ||
		!permit.Conversation.MatchesAccount(aside.Setup.Provider, aside.Setup.Account)) {
		return s.refuseReservation(ctx, key, record, selected.admission, "the selected aside account changed")
	}
	if selected.saved != nil && (permit.Conversation == nil || !permit.Conversation.MatchesAccount(selected.saved.Conversation.Provider, selected.saved.Conversation.Account)) {
		return s.refuseReservation(ctx, key, record, selected.admission, "the selected provider account changed")
	}
	permit.Admission = selected.admission
	permit.Source = selected.source
	permit.TrustOperation = key.ID
	if selected.options.Assignment != nil {
		permit.AssignmentCaller = assignmentCaller
	}
	var replacement *writerReplacement
	if predecessor != "" {
		replacement, err = s.observeWriterReplacement(ctx, predecessor, selected.options.ResumeFrom, permit)
		if err != nil {
			return api.LifecycleLaunchReceipt{}, err
		}
	}
	won, err := s.arm(ctx, key, record.instance, permit, selected.admission, replacement, choice)
	if errors.Is(err, errRecoveryAlreadyOpen) {
		return s.refuseReservation(ctx, key, record, nil, err.Error())
	}
	if choice != nil && (errors.Is(err, ErrFamilyChanged) || errors.Is(err, errRecoverySessionChanged) || errors.Is(err, ErrBinding)) {
		return s.refuseReservation(ctx, key, record, nil, "the recovery session or its writer changed")
	}
	if selected.source != nil && (errors.Is(err, ErrBinding) || errors.Is(err, ErrFamilyPending)) {
		return s.refuseReservation(ctx, key, record, selected.admission, "the source session changed or is closing")
	}
	if errors.Is(err, ErrWriterClaim) {
		if choice == nil && selected.saved != nil && selected.admission == nil && (selected.original == (api.OperationKey{}) || predecessor != "" || nativeOriginal) {
			receipt, err := s.reuseWriter(ctx, key, record, permit, selected.options, predecessor)
			if !errors.Is(err, ErrWriterClaim) && !errors.Is(err, ErrFamilyPending) {
				return receipt, err
			}
		}
		return s.refuseReservation(ctx, key, record, selected.admission, ErrWriterClaim.Error())
	}
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	if !won {
		return s.Get(ctx, owner, key)
	}
	if choice != nil || replacement != nil {
		s.Store.publishCurrent(ctx)
	}
	effect, cancel := context.WithTimeout(context.WithoutCancel(ctx), launchStartupTimeout)
	defer cancel()
	return s.dispatch(effect, key, record.instance, selected, permit, fork, beforeBirth)
}

const selectReusableWriter = `SELECT i.id,i.binding FROM writer_claim w JOIN instance i ON i.id=w.instance
	WHERE w.provider=? AND w.account=? AND w.conversation=? AND w.native_thread IS NULLIF(?,'') AND i.phase='active'
	AND (i.kind!='managed' OR (i.account=w.account AND i.conversation=w.conversation))`

func (s LaunchService) reuseWriter(ctx context.Context, key api.OperationKey, record launchRecord, permit sessions.LifecycleLaunchPermit, options api.AgentLaunchRequest, predecessor api.InstanceID) (receipt api.LifecycleLaunchReceipt, result error) {
	c := permit.Conversation
	args := []any{strings.ToLower(c.Provider), c.Account, c.Thread, permit.NativeThread}
	var id api.InstanceID
	var encoded []byte
	err := s.Store.db.QueryRowContext(ctx, selectReusableWriter, args...).Scan(&id, &encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt, ErrWriterClaim
	}
	if err != nil {
		return receipt, err
	}
	if predecessor != "" && predecessor != id {
		return receipt, ErrWriterClaim
	}
	binding, err := api.DecodeSessionBinding(encoded)
	if err != nil {
		return receipt, err
	}
	effect, err := s.Runtime.MatchLifecycleWriter(ctx, permit, options, binding)
	if ctx.Err() != nil {
		return launchReceipt(key, record)
	}
	if err != nil || (effect.State != "reattached" && effect.State != api.LaunchWriterInUse) || effect.LaunchID != permit.Generation {
		return receipt, ErrWriterClaim
	}
	target := api.LiveTarget{Address: api.LiveAddress{Host: s.Store.host, Enrollment: s.Store.enrollment, Instance: id}, Binding: binding}
	receipt = api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchOpened, Target: &target, Effects: &effect}
	if effect.State == api.LaunchWriterInUse {
		receipt.Phase, receipt.Reason = api.LaunchRefused, api.LaunchWriterInUse
	}
	if receipt.Phase == api.LaunchOpened {
		setLaunchConversation(&receipt, *c, options.ManagedBrief != "")
	}

	body, err := api.EncodeJSON(receipt)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	result = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		prior, err := readLaunch(tx.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
		if err != nil {
			return err
		}
		if prior.phase != api.LaunchReserved {
			receipt, err = launchReceipt(key, prior)
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		var current api.InstanceID
		var raw []byte
		err = tx.QueryRowContext(ctx, selectReusableWriter, args...).Scan(&current, &raw)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (current != id || !bytes.Equal(encoded, raw)) {
			return ErrWriterClaim
		}
		if err != nil {
			return err
		}
		if err := checkUnfenced(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE instance SET phase='canceled' WHERE id=? AND phase='reserved'", prior.instance); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE operation SET instance=?,phase=?,revision=revision+1,receipt=? WHERE incarnation=? AND id=? AND phase='reserved'", id, receipt.Phase, body, key.Incarnation, key.ID)
		return err
	})
	if result != nil {
		return api.LifecycleLaunchReceipt{}, result
	}
	return receipt, nil
}

func (s LaunchService) arm(ctx context.Context, key api.OperationKey, id api.InstanceID, permit sessions.LifecycleLaunchPermit, admission *api.ChildAdmission, replacement *writerReplacement, choice *recoveryAdmission) (won bool, result error) {
	encoded, err := api.EncodeJSON(permit)
	if err != nil {
		return false, err
	}
	result = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		if choice != nil {
			var reserved bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operation WHERE incarnation=? AND id=? AND phase='reserved')`, key.Incarnation, key.ID).Scan(&reserved); err != nil || !reserved {
				return err
			}
			if err := s.Store.admitRecoveryLaunch(ctx, tx, key, *choice, id, permit); err != nil {
				return err
			}
		}
		if source := permit.Source; source != nil {
			want, err := api.EncodeSessionBinding(source.Binding)
			if err != nil {
				return err
			}
			if source.Address.Host != s.Store.host || source.Address.Enrollment != s.Store.enrollment {
				return ErrBinding
			}
			var current []byte
			err = tx.QueryRowContext(ctx, "SELECT binding FROM instance WHERE id=? AND phase='active'", source.Address.Instance).Scan(&current)
			if errors.Is(err, sql.ErrNoRows) || err == nil && !bytes.Equal(want, current) {
				return ErrBinding
			}
			if err != nil {
				return err
			}
			if err := checkUnfenced(ctx, tx, source.Address.Instance); err != nil {
				return err
			}
		}
		updated, err := tx.ExecContext(ctx, `UPDATE operation SET permit=?,executor=?,phase='dispatching',revision=revision+1
			WHERE incarnation=? AND id=? AND kind='launch' AND phase='reserved'`, encoded, s.Store.executor, key.Incarnation, key.ID)
		if err != nil {
			return err
		}
		count, err := updated.RowsAffected()
		if err != nil || count != 1 {
			return err
		}
		if c := permit.Conversation; c != nil {
			var predecessor api.InstanceID
			if replacement != nil {
				if err := replacement.release(ctx, tx, *c, permit.NativeThread); err != nil {
					return err
				}
				predecessor = replacement.instance
			}
			if predecessor != "" {
				// Move the predecessor's slot only if its saved intent still
				// names the exact conversation and account being reopened.
				slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+
					" WHERE instance=? AND lower(provider)=? AND account=? AND app_thread=? AND native_thread=? AND close_id IS NULL",
					predecessor, strings.ToLower(c.Provider), c.Account, c.Thread, permit.NativeThread))
				if err == nil {
					if err := bindRecoveryInstance(ctx, tx, slot, id); err != nil {
						return err
					}
				} else if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			claim, err := tx.ExecContext(ctx, `INSERT INTO writer_claim(provider,account,conversation,native_thread,instance)
				VALUES(?,?,?,NULLIF(?,''),?)`,
				strings.ToLower(c.Provider), c.Account, c.Thread, permit.NativeThread, id)
			if err != nil {
				if isUniqueConflict(err) {
					return ErrWriterClaim
				}
				return err
			}
			count, err = claim.RowsAffected()
			if err != nil || count != 1 {
				return errors.Join(err, ErrWriterClaim)
			}
		}
		if admission != nil {
			if err := bindBirth(ctx, tx, *admission, "dispatching", nil); err != nil {
				return err
			}
		}
		instance, err := tx.ExecContext(ctx, "UPDATE instance SET phase='dispatching' WHERE id=? AND runtime_birth=? AND phase='reserved'", id, permit.Generation)
		if err != nil {
			return err
		}
		count, err = instance.RowsAffected()
		if err != nil || count != 1 {
			return errors.Join(err, ErrBinding)
		}
		won = true
		return nil
	})
	return
}

const launchStartupTimeout = 12 * time.Second

// A raw terminal can exist before systemd admits its shell. A verified
// provider binding proves that its process already started.
func (s LaunchService) workloadWait(ctx context.Context, permit sessions.LifecycleLaunchPermit, effect *sessions.LifecycleAgentResult) string {
	if !permit.AutomaticWorkload() || effect.Receipt.State == "reattached" || effect.Receipt.State == "refused" && effect.Receipt.LaunchID != "" ||
		effect.Binding != nil && (permit.Server.Epoch == "" || permit.Conversation != nil) {
		return ""
	}
	start, err := s.Runtime.ObserveWorkloadStart(ctx, permit)
	switch {
	case err != nil:
		// Losing the user manager is not proof that its pending start disappeared.
		return "waiting to confirm workload status"
	case start.Registering:
		return "waiting for the workload to start"
	case start.Queued:
		return "waiting for a workload slot"
	case effect.Binding == nil && !start.Entered.IsZero():
		// The systemd timestamp is rounded down to a whole second.
		if until := start.Entered.Add(time.Second + launchStartupTimeout); until.After(effect.AwaitProviderUntil) {
			effect.AwaitProviderUntil = until
		}
	}
	return ""
}

func (s LaunchService) dispatch(ctx context.Context, key api.OperationKey, instance api.InstanceID, selected launchSelection, permit sessions.LifecycleLaunchPermit, fork func(context.Context) AsideFork, beforeBirth func(context.Context) error) (api.LifecycleLaunchReceipt, error) {
	var effect sessions.LifecycleAgentResult
	var display launchDisplay
	var effectErr error
	if shell := selected.shell; shell != nil {
		created, err := s.Runtime.CreateLifecycleTerminal(ctx, permit, sessions.TerminalInput{
			CWD: shell.CWD, OptionalTmuxName: shell.Name, Group: selected.label, BeforeBirth: beforeBirth,
		})
		effectErr = err
		if err != nil {
			// Only a positive revocation can turn this into a pre-effect refusal.
			effect.Receipt.State = "refused"
			effect.Receipt.Reason = err.Error()
		}
		open, target := created.Session.Open(), created.Target()
		if err == nil && target != nil && open.Kind == "terminal" && open.Generation == permit.Generation && open.PaneID == target.PaneID {
			effect.Binding = api.NewOwnedBinding(*target, open.Generation)
			display = launchDisplay{name: created.Session.TmuxName, workspace: created.Session.CWD, group: created.Session.Group.String()}
		}
	} else {
		if aside := selected.aside; aside != nil {
			if fork == nil {
				effect, effectErr = s.Runtime.CreateLifecycleAside(ctx, permit, selected.options, *aside)
			} else if result := fork(ctx); result.State == "applied" {
				pinned := permit
				pinned.NativeThread = result.NativeID
				persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				resultErr := s.recordAsideFork(persist, key, instance, pinned)
				cancel()
				if resultErr != nil {
					effectErr = resultErr
					reason := "the provider fork exists · check launch"
					if errors.Is(resultErr, ErrWriterClaim) {
						reason = "another writer owns the provider fork · check launch"
					}
					effect.Receipt = api.AgentLaunchReceipt{LaunchID: permit.Generation, State: "unknown", Reason: reason}
				} else {
					permit = pinned
					effect, effectErr = s.Runtime.CreateLifecycleAside(ctx, permit, selected.options, *aside)
				}
			} else {
				effect.Receipt = api.AgentLaunchReceipt{LaunchID: permit.Generation, State: result.State, Reason: result.Reason}
			}
		} else {
			effect, effectErr = s.Runtime.CreateLifecycleAgent(ctx, permit, selected.options, selected.label)
		}
		display.group = selected.label.String()
		display.workspace = selected.options.CWD
		display.name = selected.options.Profile
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	// Exact reopen can end its old claim before the next writer's preflight.
	// Release the new claim only after its executor can no longer start.
	preflightRefused := selected.original.Valid() && permit.Server.Epoch == "" && permit.Conversation != nil &&
		strings.EqualFold(permit.Conversation.Provider, "Codex") && effect.Receipt.LaunchID == "" && effect.Binding == nil &&
		errors.Is(effectErr, sessions.ErrAgentLaunchPreflightUnavailable)
	wait := s.workloadWait(finish, permit, &effect)
	var revoked bool
	if wait == "" && (effect.Receipt.State == "refused" || preflightRefused) {
		revoked, _ = s.Runtime.RevokeLifecycleLaunch(finish, permit)
	}
	if revoked && preflightRefused {
		effect.Receipt = api.AgentLaunchReceipt{LaunchID: permit.Generation, Interface: api.LaunchManaged, State: "refused", Reason: "writer_unavailable"}
	}
	return s.finishLaunch(finish, key, instance, permit, effect, effectErr, display, revoked, wait)
}

func (s LaunchService) recordAsideFork(ctx context.Context, key api.OperationKey, instance api.InstanceID, permit sessions.LifecycleLaunchPermit) error {
	admission, c, native := permit.Admission, permit.Conversation, permit.NativeThread
	if admission == nil || c == nil || !api.ValidUUID(native) {
		return ErrLaunchCommand
	}
	bound, err := api.EncodeJSON(permit)
	if err != nil {
		return err
	}
	receipt, err := api.EncodeJSON(api.LifecycleLaunchReceipt{
		Operation: key, Phase: api.LaunchDispatching, Placement: admission, Admission: admission.ID,
		Custody: "held", NativeFork: native, Reason: "provider fork confirmed · check child launch",
	})
	if err != nil {
		return err
	}
	var claimErr error
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		claim, err := tx.ExecContext(ctx, `UPDATE writer_claim SET native_thread=?
			WHERE instance=? AND provider=? AND account=? AND conversation=? AND native_thread IS NULL`,
			native, instance, strings.ToLower(c.Provider), c.Account, c.Thread)
		if isUniqueConflict(err) {
			claimErr = ErrWriterClaim
		} else if err != nil {
			return err
		} else if n, err := claim.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			claimErr = ErrBinding
		}
		// Keep the confirmed fork even when the child cannot take custody.
		var savedPermit any
		if claimErr == nil {
			savedPermit = bound
		}
		r, err := tx.ExecContext(ctx, `UPDATE operation SET receipt=?,permit=COALESCE(?,permit),revision=revision+1
			WHERE incarnation=? AND id=? AND instance=? AND owner=? AND kind='launch' AND phase='dispatching' AND executor=? AND receipt IS NULL`,
			receipt, savedPermit, key.Incarnation, key.ID, instance, asideLaunchOwner, s.Store.executor)
		if err != nil {
			return err
		}
		if n, err := r.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, ErrLaunchConflict)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return claimErr
}

func (s LaunchService) Get(ctx context.Context, owner string, key api.OperationKey) (api.LifecycleLaunchReceipt, error) {
	if !key.Valid() || owner == "" {
		return api.LifecycleLaunchReceipt{}, ErrLaunchCommand
	}
	record, err := readLaunch(s.Store.db.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	if owner != record.owner {
		return api.LifecycleLaunchReceipt{}, ErrLaunchOwner
	}
	receipt, err := s.observe(ctx, key, record)
	if err != nil || key.Incarnation != s.Store.incarnation || receipt.Effects == nil || receipt.Effects.Interface != api.LaunchNative {
		return receipt, err
	}
	command, err := api.DecodeCreateCommand(record.request)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	return s.presentLaunch(ctx, command, receipt), nil
}

func (s LaunchService) observe(ctx context.Context, key api.OperationKey, record launchRecord) (api.LifecycleLaunchReceipt, error) {
	if key.Incarnation != s.Store.incarnation || record.phase != api.LaunchDispatching && record.phase != api.LaunchUnresolved && record.phase != api.LaunchPartial {
		return launchReceipt(key, record)
	}
	var permit sessions.LifecycleLaunchPermit
	if err := json.Unmarshal(record.permit, &permit); err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	command, err := api.DecodeCreateCommand(record.request)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	selected, err := selectCreate(command)
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	var effect sessions.LifecycleAgentResult
	display := launchDisplay{name: selected.options.Profile, group: selected.label.String(), workspace: selected.options.CWD}
	if selected.choice != nil && permit.RecoverySettings != nil {
		display.name, display.workspace = permit.RecoverySettings.Profile, permit.RecoverySettings.CWD
	}
	shell := selected.shell != nil
	if shell {
		var binding api.OwnedBinding
		var session sessions.Session
		binding, session, err = s.Runtime.ObserveLifecycleTerminalDisplay(ctx, permit)
		if err == nil {
			effect.Binding = binding
			display = launchDisplay{name: session.TmuxName, workspace: session.CWD, group: session.Group.String()}
		}
	} else {
		effect, err = s.Runtime.ObserveLifecycleAgent(ctx, permit)
	}
	wait := s.workloadWait(ctx, permit, &effect)
	if wait != "" {
		// The original job can still run after the gateway restarts.
		return s.finishLaunch(ctx, key, record.instance, permit, effect, err, display, false, wait)
	}
	var revoked bool
	if effect.Receipt.State == "refused" {
		revoked, _ = s.Runtime.RevokeLifecycleLaunch(ctx, permit)
	} else if effect.Binding == nil && effect.Receipt.Terminal == nil && !effect.Receipt.NativeArchiveRestored {
		switch {
		case record.phase == api.LaunchPartial || !record.executor.Valid:
			return launchReceipt(key, record)
		case effect.AwaitProviderUntil.After(time.Now()):
			if record.phase != api.LaunchDispatching {
				return launchReceipt(key, record)
			}
		case record.executor.String == s.Store.executor:
			if record.phase != api.LaunchDispatching || (record.receipt == nil && effect.AwaitProviderUntil.IsZero()) {
				return launchReceipt(key, record)
			}
		default:
			revoked, _ = s.Runtime.RevokeLifecycleLaunch(ctx, permit)
			if shell && revoked {
				effect.Receipt.State = "refused"
				effect.Receipt.Reason = "the previous executor stopped before launch"
			} else if record.phase == api.LaunchUnresolved && !revoked {
				return launchReceipt(key, record)
			}
		}
	}
	return s.finishLaunch(ctx, key, record.instance, permit, effect, err, display, revoked, "")
}

type launchDisplay struct {
	name, group, workspace string
}

func setLaunchConversation(receipt *api.LifecycleLaunchReceipt, conversation api.AgentConversation, prompted bool) {
	saved := api.SavedAddress{Host: receipt.Target.Address.Host, Enrollment: receipt.Target.Address.Enrollment, Conversation: conversation}
	receipt.Saved = &saved
	if prompted {
		subject := api.InputSubject(saved, api.ManagedLaunchInputKey(receipt.Operation))
		receipt.FirstInput = &api.OrchestrationReceipt{Subject: subject, Admission: api.ReservedAdmission()}
	}
}

func (s LaunchService) finishLaunch(ctx context.Context, key api.OperationKey, instance api.InstanceID, permit sessions.LifecycleLaunchPermit, effect sessions.LifecycleAgentResult, effectErr error, display launchDisplay, revoked bool, wait string) (receipt api.LifecycleLaunchReceipt, result error) {
	receipt = api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchUnresolved, Reason: "outcome unknown · check launch", Custody: "held", Placement: permit.Admission}
	if effect.Receipt.LaunchID != "" {
		receipt.Effects = &effect.Receipt
	}
	phase := "unresolved"
	if wait != "" {
		receipt.Effects = nil
		receipt.Phase, receipt.Reason = api.LaunchDispatching, wait
		phase = "dispatching"
	} else if effect.Receipt.State == "reattached" {
		receipt.Reason = "an existing writer lacks a matching host claim · check launch"
	} else if effect.Binding != nil && effectErr == nil {
		target := api.LiveTarget{Address: api.LiveAddress{
			Enrollment: s.Store.enrollment, Host: s.Store.host, Instance: instance,
		}, Binding: effect.Binding}
		if !target.Valid() {
			return receipt, ErrBinding
		}
		receipt.Target, receipt.Phase, receipt.Reason, receipt.Custody = &target, api.LaunchOpened, "", ""
		phase = "active"
	} else if effect.Receipt.Terminal != nil || effect.Receipt.NativeArchiveRestored {
		receipt.Phase = api.LaunchPartial
	} else if revoked && effect.Receipt.State == "refused" {
		receipt.Phase, receipt.Reason, receipt.Custody = api.LaunchRefused, effect.Receipt.Reason, ""
		phase = "refused"
	} else if revoked {
		receipt.Reason = "writer creation fenced · other launch effects unknown"
	} else if effect.AwaitProviderUntil.After(time.Now()) {
		receipt.Phase, receipt.Reason = api.LaunchDispatching, "waiting for the provider to confirm the conversation"
		phase = "dispatching"
	}
	result = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		prior, err := readLaunch(tx.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
		if err != nil {
			return err
		}
		if prior.phase != api.LaunchDispatching && prior.phase != api.LaunchPartial && prior.phase != api.LaunchUnresolved {
			receipt, err = launchReceipt(key, prior)
			return err
		}
		if prior.owner == asideLaunchOwner && prior.receipt != nil {
			earlier, err := launchReceipt(key, prior)
			if err != nil {
				return err
			}
			receipt.NativeFork = earlier.NativeFork
		}
		if key.Incarnation != s.Store.incarnation || prior.generation.String != permit.Generation || prior.instance != instance {
			return ErrIncarnation
		}
		if prior.phase != api.LaunchDispatching && receipt.Phase == api.LaunchDispatching {
			receipt, err = launchReceipt(key, prior)
			return err
		}
		if prior.phase == api.LaunchPartial {
			earlier, err := launchReceipt(key, prior)
			if err != nil || receipt.Phase != api.LaunchOpened {
				receipt = earlier
				return err
			}
			if earlier.Effects != nil && receipt.Effects != nil {
				receipt.Effects.NativeArchiveRestored = receipt.Effects.NativeArchiveRestored || earlier.Effects.NativeArchiveRestored
				if receipt.Effects.Terminal == nil {
					receipt.Effects.Terminal = earlier.Effects.Terminal
				}
			}
		}
		var binding []byte
		if receipt.Target != nil {
			binding, err = api.EncodeSessionBinding(receipt.Target.Binding)
			if err != nil {
				return err
			}
		}
		if phase == "active" && receipt.Phase == api.LaunchOpened && effect.Receipt.Interface == api.LaunchNative &&
			effect.Conversation == nil && permit.Conversation != nil && strings.EqualFold(permit.Conversation.Provider, "Codex") {
			// The pre-dispatch reservation serialized this open. A stock terminal
			// receipt cannot turn it into a verified live provider writer.
			if _, err := tx.ExecContext(ctx, `DELETE FROM writer_claim WHERE instance=? AND provider='codex' AND account=? AND conversation=? AND native_thread=?`,
				instance, permit.Conversation.Account, permit.Conversation.Thread, permit.NativeThread); err != nil {
				return err
			}
		}
		if phase == "active" && effect.Conversation != nil {
			c := effect.Conversation
			_, err := tx.ExecContext(ctx, `INSERT INTO writer_claim(provider,account,conversation,native_thread,instance)
				VALUES(?,?,?,NULLIF(?,''),?) ON CONFLICT(instance) DO UPDATE SET
				provider=excluded.provider, account=excluded.account, conversation=excluded.conversation, native_thread=excluded.native_thread`,
				strings.ToLower(c.Provider), c.Account, c.Thread, effect.NativeThread, instance)
			if err != nil && !isUniqueConflict(err) {
				return err
			}
			if err != nil {
				receipt.Target, binding = nil, nil
				receipt.Phase, receipt.Reason, receipt.Custody = api.LaunchUnresolved, "another writer owns this provider thread · check launch", "held"
				phase = "unresolved"
			}
		}
		if phase == "active" && effect.Conversation != nil {
			command, err := api.DecodeCreateCommand(prior.request)
			if err != nil {
				return err
			}
			selection, err := selectCreate(command)
			if err != nil {
				return err
			}
			setLaunchConversation(&receipt, *effect.Conversation, selection.options.ManagedBrief != "")

		}
		encoded, err := api.EncodeJSON(receipt)
		if err != nil {
			return err
		}
		if bytes.Equal(encoded, prior.receipt) {
			return nil
		}
		if phase == "refused" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM writer_claim WHERE instance=?", instance); err != nil {
				return err
			}
		}
		var exit any
		if permit.Destination != nil {
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(nullif(i.name,''),r.profile),i.group_name,r.cwd
				FROM instance i JOIN recovery_session r ON r.instance=i.id WHERE i.id=?`, instance).
				Scan(&display.name, &display.group, &display.workspace); err != nil {
				return err
			}
		}
		if phase == "refused" && (permit.RecoverySettings != nil || permit.Destination != nil) {
			// The effect owner proved revocation. The refusal receipt
			// remains immutable, while this instance holds no custody.
			phase, exit = "ended", "recovery_dispatch_revoked/"+key.String()
		}
		if _, err = tx.ExecContext(ctx, `UPDATE instance SET phase=?,binding=?,name=?,group_name=?,workspace=?,observed_at=?,exit_proof=coalesce(?,exit_proof) WHERE id=?`,
			phase, binding, display.name, display.group, display.workspace, time.Now().UnixMilli(), exit, instance); err != nil {
			return err
		}
		if receipt.Target != nil {
			if err := s.Store.recordRecoveryOpen(ctx, tx, instance, display.workspace, effect); err != nil {
				return err
			}
		}
		if a := permit.Admission; a != nil {
			disposition := string(receipt.Phase)
			if receipt.Phase == api.LaunchPartial {
				disposition = "unresolved"
			}
			if err := bindBirth(ctx, tx, *a, disposition, receipt.Target); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE operation SET phase=?,revision=revision+1,receipt=? WHERE incarnation=? AND id=?`,
			receipt.Phase, encoded, key.Incarnation, key.ID)
		return err
	})
	if result == nil {
		s.Store.publishCurrent(ctx)
	}
	return
}

func (s LaunchService) refuseReservation(ctx context.Context, key api.OperationKey, record launchRecord, admission *api.ChildAdmission, reason string) (receipt api.LifecycleLaunchReceipt, result error) {
	receipt = api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchRefused, Reason: reason, Placement: admission}
	result = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		current, err := readLaunch(tx.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
		if err != nil {
			return err
		}
		if current.phase != api.LaunchReserved {
			receipt, err = launchReceipt(key, current)
			return err
		}
		if current.instance != record.instance {
			return ErrBinding
		}
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		if admission != nil {
			if err := bindBirth(ctx, tx, *admission, "refused", nil); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM writer_claim WHERE instance=?", record.instance); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE instance SET phase='refused' WHERE id=? AND phase='reserved'", record.instance); err != nil {
			return err
		}
		body, err := api.EncodeJSON(receipt)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE operation SET phase='refused',revision=revision+1,receipt=?
			WHERE incarnation=? AND id=? AND kind='launch' AND phase='reserved'`, body, key.Incarnation, key.ID)
		return err
	})
	if result == nil {
		s.Store.publishCurrent(ctx)
	}
	return
}
