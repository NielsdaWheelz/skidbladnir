package sessionui

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

func TestLaunchDecision(t *testing.T) {
	target := &api.LiveTarget{}
	missing := fleetclient.Failed("OperationUnobserved", "not_sent").Error
	owner := fleetclient.Failed("OperationNotOwned", "not_sent").Error
	replaced := fleetclient.Failed("machine_enrollment_changed", "not_sent").Error
	conflict := fleetclient.Failed("LifecycleConflict", "unknown").Error
	invalid := fleetclient.Failed("InvalidRequest", "not_sent").Error
	offline := errors.New("offline")
	for _, tc := range []struct {
		name    string
		step    launchStep
		rotated bool
		phase   api.LaunchPhase
		reason  string
		target  *api.LiveTarget
		err     error
		action  launchAction
		message string
	}{
		{"first", firstLaunch, false, "", "", nil, nil, launchSend, ""},
		{"caps offline", checkLaunchHost, false, "", "", nil, offline, launchUnknown, ""},
		{"caps changed", checkLaunchHost, false, "", "", nil, replaced, launchAbandon, "outcome unknown"},
		{"parent ended", reserveLaunchParent, false, "", "", nil, fleetclient.Failed("BranchChanged", "not_sent").Error, launchRefuse, "parent reservation ended"},
		{"parent missing", reserveLaunchParent, false, "", "", nil, missing, launchRead, ""},
		{"parent offline", reserveLaunchParent, false, "", "", nil, offline, launchUnknown, ""},
		{"parent settlement lost", finishLaunchParent, false, "", "", nil, offline, launchUnknown, ""},
		{"missing", readLaunch, false, "", "", nil, missing, launchSend, ""},
		{"missing after rotation", readLaunch, true, "", "", nil, missing, launchRefuse, "host was restored"},
		{"opened before rotation", readLaunch, true, api.LaunchOpened, "", target, nil, launchAdopt, ""},
		{"opened", putLaunch, false, api.LaunchOpened, "", target, nil, launchAdopt, ""},
		{"missing target", readLaunch, false, api.LaunchOpened, "", nil, nil, launchUnknown, ""},
		{"ended", readLaunch, false, api.LaunchEnded, "", nil, nil, launchRefuse, "ended"},
		{"refused", putLaunch, false, api.LaunchRefused, "busy", nil, nil, launchRefuse, "busy"},
		{"canceled", readLaunch, false, api.LaunchCanceled, "", nil, nil, launchRefuse, "canceled"},
		{"incumbent", readLaunch, false, api.LaunchRefused, api.LaunchWriterInUse, target, nil, launchAdopt, ""},
		{"unidentified incumbent", readLaunch, false, api.LaunchRefused, api.LaunchWriterInUse, nil, nil, launchRefuse, api.LaunchWriterInUse},
		{"reserved", readLaunch, false, api.LaunchReserved, "", nil, nil, launchSend, ""},
		{"reserved put", putLaunch, false, api.LaunchReserved, "", nil, nil, launchUnknown, ""},
		{"dispatching", readLaunch, false, api.LaunchDispatching, "", nil, nil, launchUnknown, ""},
		{"unresolved", readLaunch, true, api.LaunchUnresolved, "", nil, nil, launchUnknown, ""},
		{"partial", putLaunch, false, api.LaunchPartial, "", nil, nil, launchUnknown, ""},
		{"lost get", readLaunch, false, "", "", nil, offline, launchUnknown, ""},
		{"lost put", putLaunch, false, "", "", nil, offline, launchUnknown, ""},
		{"old owner get", readLaunch, false, "", "", nil, owner, launchAbandon, "outcome unknown"},
		{"old owner put", putLaunch, false, "", "", nil, owner, launchAbandon, "outcome unknown"},
		{"replaced host", readLaunch, false, "", "", nil, replaced, launchAbandon, "outcome unknown"},
		{"conflict", putLaunch, false, "", "", nil, conflict, launchRead, ""},
		{"invalid", putLaunch, false, "", "", nil, invalid, launchRead, ""},
		{"rejected and absent", readRejectedLaunch, false, "", "", nil, missing, launchRefuse, "launch rejected"},
		{"rejected and restored", readRejectedLaunch, true, "", "", nil, missing, launchRefuse, "host was restored"},
		{"rejected but opened", readRejectedLaunch, false, api.LaunchOpened, "", target, nil, launchAdopt, ""},
		{"rejected but reserved", readRejectedLaunch, false, api.LaunchReserved, "", nil, nil, launchUnknown, ""},
		{"rejected then conflict", readRejectedLaunch, false, "", "", nil, conflict, launchUnknown, ""},
		{"put missing is not a get", putLaunch, false, "", "", nil, missing, launchUnknown, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := api.LifecycleLaunchReceipt{Phase: tc.phase, Reason: tc.reason, Target: tc.target}
			got := decideLaunch(tc.step, tc.rotated, row, tc.err)
			if got.action != tc.action || tc.message != "" && got.reason != tc.message || got.action == launchAdopt && got.target != tc.target {
				t.Fatalf("got %+v, want action %d %q", got, tc.action, tc.message)
			}
		})
	}
}

func TestSealedLaunchBytesSurviveReceiptEncoding(t *testing.T) {
	host, err := machine.Parse("mh-0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	caps := api.HostCapabilities{Host: host.String(), Protocol: api.LifecycleProtocol,
		Enrollment: "d-0123456789abcdef0123456789abcdef", StoreIncarnation: api.StoreIncarnation(api.NewUUID())}
	m := &model{ctx: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{}),
		peers: []fleetclient.Peer{{Machine: caps.Host, OK: true, LifecycleAuthority: &caps}}}
	m.updateLaunch(m.loadLaunches()())
	m.form.machine.Handle, m.form.reviewed = caps.Host, &caps
	server := "v1-0123456789abcdef0123456789abcdef.1.1"
	parent := api.LiveTarget{Address: api.LiveAddress{Host: caps.Host, Enrollment: caps.Enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.OwnedBinding{Server: server, Session: server + ".1", Pane: "%1", Generation: api.NewUUID()}}
	m.form.parentTarget = &api.ParentEndpoint{Target: parent, Incarnation: caps.StoreIncarnation}
	cmd := m.submitLaunch(fleetclient.Request{Kind: fleetclient.LaunchTerminal, MachineID: host, CWD: "/a<&b>", LiveParent: &parent})
	if cmd == nil {
		t.Fatal(m.form.refusal)
	}
	if result := cmd().(launchSettled); result.saveErr != nil || result.action != launchUnknown {
		t.Fatalf("launch with missing roster entry: %+v", result)
	}
	r := m.form.submission.receipt
	saved, err := readLaunchReceipt(r.path(m.client), r.Key.ID)
	if err != nil || !bytes.Equal(saved.Request, r.Request) {
		t.Fatalf("reopened %q, sealed %q: %v", saved.Request, r.Request, err)
	}
	if p := saved.Placement; p == nil || p.Parent != parent || p.ID != api.WorkflowID("attached launch admission", r.Key.String()) {
		t.Fatalf("reopened placement %+v", p)
	}
}

func TestLayoutUnapprovedRefusal(t *testing.T) {
	m := &model{ctx: t.Context(), cursor: -1, client: fleetclient.New(t.TempDir(), fleet.Local{})}
	m.fold = fold{kind: foldDraft}
	m.form.machine.Handle = "desktop"
	f := &launchFlight{receipt: launchReceipt{Key: api.OperationKey{ID: api.NewUUID()}}}
	path := f.receipt.path(m.client)
	if err := privatefile.WriteFile(path, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	m.form.submission, m.launches = f, []*launchFlight{f}
	m.settleLaunch(launchSettled{flight: f, launchDecision: decideLaunch(putLaunch, false, api.LifecycleLaunchReceipt{Phase: api.LaunchRefused, Reason: layoutUnapprovedCode}, nil)})
	if m.form.focus != formDirectory || m.form.refusal != layoutUnapproved || m.form.submission != nil || len(m.launches) != 0 {
		t.Fatalf("focus %d, refusal %q, submission %v", m.form.focus, m.form.refusal, m.form.submission)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("settled receipt remains: %v", err)
	}
	if got := worktreeRemovalReason(layoutUnapprovedCode); got != layoutUnapproved {
		t.Fatalf("worktree removal reason %q", got)
	}
}
