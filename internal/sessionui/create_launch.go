package sessionui

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type createPreparation struct{ cancel context.CancelFunc }

type createPrepared struct {
	owner   *createPreparation
	request fleetclient.Request
	field   formField
	problem string
}

func readNewThreadDefaults(ctx context.Context, client *fleetclient.Client, host, cwd, profile string) (api.NewThreadDefaults, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	q := url.Values{"cwd": {cwd}, "profile": {profile}}
	var page api.NewThreadDefaults
	err := client.Review(ctx, host, http.MethodGet, "/v1/new-thread-defaults?"+q.Encode(), nil, &page)
	return page, err
}

func prepareNewThread(ctx context.Context, client *fleetclient.Client, request fleetclient.Request) (fleetclient.Request, formField, string) {
	page, err := readNewThreadDefaults(ctx, client, request.MachineID.String(), request.CWD, request.Profile)
	if err != nil {
		problem := reviewError(err)
		if problem == "choose an available project directory" {
			return request, formDirectory, problem
		}
		return request, formProfile, problem
	}
	if !api.ValidSHA256(page.DefaultsRevision) || page.Effective.Selection == nil || page.Unavailable != "" {
		return request, formProfile, cmp.Or(page.Unavailable, "new-thread selection unavailable")
	}
	if s := page.Effective.Selection; s.Profile != request.Profile || s.Account != request.ExpectedAccount {
		return request, formProfile, "the selected profile account changed · choose it again"
	}
	request.DefaultsRevision = page.DefaultsRevision
	return request, formProfile, ""
}

func (m *model) prepareCreate(request fleetclient.Request) tea.Cmd {
	if request.Interface != api.LaunchManaged || m.form.retained != nil {
		return m.dispatchCreate(request)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	owner := &createPreparation{cancel: cancel}
	m.form.preparing, m.form.defaults, m.busy = owner, nil, true
	client := m.client
	return func() tea.Msg {
		defer cancel()
		request, field, problem := prepareNewThread(ctx, client, request)
		return createPrepared{owner, request, field, problem}
	}
}

func (m *model) settleCreatePreparation(msg createPrepared) tea.Cmd {
	if m.fold.kind != foldDraft || m.form.preparing != msg.owner {
		return nil
	}
	m.form.preparing, m.busy = nil, false
	if msg.problem != "" {
		return m.refuseForm(msg.field, msg.problem)
	}
	if refusal := m.hostRefusal(); refusal != "" {
		return m.refuseForm(formMachine, refusal)
	}
	if p := m.draftProfile(); p.Key != msg.request.Profile || p.AccountScope != msg.request.ExpectedAccount || !p.Supports(msg.request.Interface) {
		return m.refuseForm(formProfile, "the selected profile account changed · choose it again")
	}
	return m.dispatchCreate(msg.request)
}

func (m *model) dispatchCreate(request fleetclient.Request) tea.Cmd {
	m.form.defaults = nil
	if request.Kind == fleetclient.LaunchAgent {
		request.ID = newUUID()
		if request.Interface == api.LaunchManaged && m.draftProfile().Provider == "Claude" {
			if !api.ValidSHA256(request.ExpectedAccount) {
				m.fail("the selected Claude account could not be verified")
				return nil
			}
			return m.inspectCreateWorkspace(request, request.ExpectedAccount)
		}
		m.form.agentLaunch = &request
	}
	return m.execute(request, m.form.machine.Label)
}

func launchRefusalField(code, reason string) formField {
	switch code {
	case "WorkingDirectoryInvalid", "WorkingDirectoryUnavailable":
		return formDirectory
	case "SessionNameInvalid", "SessionNameConflict":
		return formName
	case "ProfileUnknown":
		return formProfile
	case "GroupInvalid":
		return formGroup
	case "Unauthenticated", "MachineIdentityMismatch":
		return formMachine
	case "launch_refused":
		// The current launch receipt carries typed codes for provider-specific
		// outcomes and the session validator's exact error text for birth fields.
		switch reason {
		case api.AdditionalDirectoryTrustRequired:
			return formPaths
		case "That directory is unavailable.", "Use an absolute directory path or ~/… without terminal controls.":
			return formDirectory
		case "A tmux session already uses that name.", "Use 1–64 letters, numbers, underscores, or hyphens, beginning with a letter or number.":
			return formName
		case "Choose an available profile.", "the selected profile account changed", "new_thread_defaults_changed":
			return formProfile
		}
	}
	return formFieldCount
}

// Submit once. The receipt and the inventory that reveals its target can
// arrive independently, and both can outlive the submitting request.
func createAgent(ctx context.Context, client *fleetclient.Client, request fleetclient.Request, label string) fleetclient.Result {
	out := fleetclient.StartResult{Label: label, Machine: request.MachineID.String(), LaunchID: request.ID,
		Creation: "not_sent", Prompt: "not_requested"}
	finish := func() fleetclient.Result { return fleetclient.Result{OK: true, Value: out} }
	result := client.Execute(ctx, request)
	unresolved := func(result fleetclient.Result) bool {
		if !result.OK {
			return result.Error.Dispatch == "unknown" || request.Observe && !accessRejected(result.Error)
		}
		birth := result.Value.(fleetclient.ManagedLaunch)
		out.NativeArchiveRestored = out.NativeArchiveRestored || birth.NativeArchiveRestored
		switch birth.State {
		case "created", "reattached", "refused":
			return false
		default:
			return true
		}
	}
	if unresolved(result) {
		check, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		defer cancel()
		request.Observe = true
		for check.Err() == nil {
			result = client.Execute(check, request)
			if !unresolved(result) || !waitLaunchCheck(check) {
				break
			}
		}
	}
	lost := func() fleetclient.Result {
		out.Creation = "unknown"
		out.Failure = fleetclient.Failed("launch_unresolved", "unknown").Error
		if out.NativeArchiveRestored {
			out.Failure.Message = "native archive restored"
		}
		return finish()
	}
	if !result.OK {
		if request.Observe {
			return lost()
		}
		out.Failure = result.Error
		return finish()
	}
	birth := result.Value.(fleetclient.ManagedLaunch)
	out.LaunchReason = birth.Reason
	switch birth.State {
	case "refused":
		if birth.AdmissionFailure != nil {
			return lost()
		}
		out.InspectionRef = birth.InspectionRef
		out.Failure = birth.Refusal()
		return finish()
	case "created", "reattached":
		out.Creation, out.Target, out.Handle = "created", birth.Ref, birth.Handle
		if birth.AdmissionFailure != nil {
			out.Failure = fleetclient.Failed("launch_parent_unconfirmed", "not_sent").Error
			return finish()
		}
		if birth.Ref.IsZero() {
			out.Failure = fleetclient.Failed("native_target_unverified", "not_sent").Error
			return finish()
		}
		out.Terminal = observeCreatedSession(ctx, client, birth.Ref.Reference, birth.Interface)
		if out.Terminal == nil {
			out.Failure = fleetclient.Failed("launch_open_pending", "not_sent").Error
		}
		return finish()
	default:
		return lost()
	}
}

func waitLaunchCheck(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Second):
		return true
	}
}

func observeCreatedSession(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, mode api.LaunchMode) *fleetclient.ObservedSession {
	ctx, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	for ctx.Err() == nil {
		result := client.InventoryMachine(ctx, ref.Machine)
		if result.OK {
			peer := result.Value.(fleetclient.Peer)
			for _, row := range peer.Sessions {
				if row.Ref.Reference != ref {
					continue
				}
				// A native terminal can open as soon as its exact pane
				// generation exists, even while its agent is starting.
				if mode == api.LaunchNative && ref.Generation != "" && row.Open.Kind == "terminal" ||
					mode == api.LaunchManaged && managedSession(row) {
					return &fleetclient.ObservedSession{Label: peer.Label, Machine: peer.Machine,
						ObservedAt: peer.ObservedAt.Format(time.RFC3339Nano), Session: row}
				}
			}
		} else if accessRejected(result.Error) {
			return nil
		}
		if !waitLaunchCheck(ctx) {
			break
		}
	}
	return nil
}
