package sessionui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
)

func TestVisitLaunchBlurKeepsBusyDraft(t *testing.T) {
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer writer.Close()
	v := &visitLaunch{paint: 1}
	m := &model{launchVisit: v, fold: fold{kind: foldDraft}, inputTTY: &readerTerminal{
		ctx: t.Context(), input: input, reviewInput: &terminalclient.ReviewInput{},
	}}
	defer m.releaseInput()
	m.inspectCreateWorkspace(fleetclient.Request{})
	attempt := m.form.trust

	_, handled := m.updateVisitLaunch(launchKeys{visit: v, paint: v.paint, input: terminalclient.ParkedInput{Blurred: true}})
	if !handled || m.launchVisit != nil || m.inputTTY.err != nil {
		t.Fatalf("blur did not retire the visit and resume input: %v", m.inputTTY.err)
	}
	if m.fold.kind != foldDraft || !m.busy || m.form.trust != attempt {
		t.Fatal("blur discarded the draft or its pending workspace inspection")
	}
}

func TestLaunchDecision(t *testing.T) {
	target := &api.LiveTarget{}
	missing := fleetclient.Failed("OperationUnobserved", "not_sent").Error
	owner := fleetclient.Failed("OperationNotOwned", "not_sent").Error
	replaced := fleetclient.Failed("machine_enrollment_changed", "not_sent").Error
	conflict := fleetclient.Failed("LifecycleConflict", "unknown").Error
	invalid := fleetclient.Failed("InvalidRequest", "not_sent").Error
	dropped := fleetclient.Failed("machine_unknown", "not_sent").Error
	pending := &fleetclient.Failure{Code: "LifecyclePending", Dispatch: "unknown", HTTPStatus: http.StatusServiceUnavailable}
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
		{"caps offline", checkLaunchHost, false, "", "", nil, offline, launchUnknown, ""},
		{"caps changed", checkLaunchHost, false, "", "", nil, replaced, launchAbandon, "outcome unknown"},
		{"destination removed", checkLaunchHost, false, "", "", nil, dropped, launchAbandon, "outcome unknown"},
		{"parent ended", reserveLaunchParent, false, "", "", nil, fleetclient.Failed("BranchChanged", "not_sent").Error, launchRefuse, "parent reservation ended"},
		{"parent missing", reserveLaunchParent, false, "", "", nil, missing, launchRead, ""},
		{"parent offline", reserveLaunchParent, false, "", "", nil, offline, launchUnknown, ""},
		{"parent re-enrolled before send", reserveLaunchParent, false, "", "", nil, replaced, launchRecheckWithoutParent, ""},
		{"parent removed before send", reserveLaunchParent, false, "", "", nil, dropped, launchRecheckWithoutParent, ""},
		{"parent settlement lost", finishLaunchParent, false, api.LaunchOpened, "", target, offline, launchUnknown, ""},
		{"parent settlement conflict", finishLaunchParent, false, api.LaunchEnded, "", nil, conflict, launchRefuse, "ended"},
		{"parent settlement pending after open", finishLaunchParent, false, api.LaunchOpened, "", target, pending, launchAdopt, ""},
		{"parent settlement pending after refusal", finishLaunchParent, false, api.LaunchRefused, "", nil, pending, launchUnknown, "parent registration unconfirmed"},
		{"parent settlement pending after cancellation", finishLaunchParent, false, api.LaunchCanceled, "", nil, pending, launchUnknown, "parent registration unconfirmed"},
		{"parent settlement pending after incumbent", finishLaunchParent, false, api.LaunchRefused, api.LaunchWriterInUse, target, pending, launchUnknown, "parent registration unconfirmed"},
		{"parent settlement pending for historical end", finishLaunchParent, false, api.LaunchEnded, "", nil, pending, launchUnknown, "parent registration unconfirmed"},
		{"parent settlement pending without gateway reply", finishLaunchParent, false, api.LaunchOpened, "", target, fleetclient.Failed("LifecyclePending", "unknown").Error, launchUnknown, "parent registration unconfirmed"},
		{"parent re-enrolled after open", finishLaunchParent, false, api.LaunchOpened, "", target, replaced, launchAdopt, ""},
		{"parent removed after open", finishLaunchParent, false, api.LaunchOpened, "", target, dropped, launchAdopt, ""},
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
		{"lost parent and destination offline", readLaunchWithoutParent, false, "", "", nil, offline, launchUnknown, ""},
		{"lost parent and destination timeout", readLaunchWithoutParent, false, "", "", nil, context.DeadlineExceeded, launchUnknown, ""},
		{"lost parent and unknown owner", readLaunchWithoutParent, false, "", "", nil, owner, launchAbandon, ""},
		{"lost parent and destination re-enrolled", readLaunchWithoutParent, false, "", "", nil, replaced, launchAbandon, ""},
		{"lost parent and destination removed", readLaunchWithoutParent, false, "", "", nil, dropped, launchAbandon, ""},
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

func TestResolveLaunchCallOrder(t *testing.T) {
	const host = "mh-0123456789abcdef0123456789abcdef"
	const enrollment = "d-0123456789abcdef0123456789abcdef"
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	caps := api.HostAdvertisement{HostIdentity: api.HostIdentity{
		Host: host, Enrollment: enrollment, StoreIncarnation: key.Incarnation, Protocol: api.LifecycleProtocol,
	}, CurrentProtocol: api.CurrentProtocol}
	rotated := caps
	rotated.StoreIncarnation = api.StoreIncarnation(api.NewUUID())
	serverID := "v1-0123456789abcdef0123456789abcdef.1.1"
	parent := api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.OwnedBinding{Server: serverID, Session: serverID + ".1", Pane: "%1", Generation: api.NewUUID()}}
	child := parent
	child.Address.Instance = api.InstanceID(api.NewUUID())
	child.Binding = api.OwnedBinding{Server: serverID, Session: serverID + ".1", Pane: "%2", Generation: api.NewUUID()}
	placement := &api.ChildAdmission{ID: api.NewUUID(), Parent: parent, ParentIncarnation: key.Incarnation,
		Launch: key, DestinationHost: host, DestinationEnrollment: enrollment}
	lostParent := *placement
	lostParent.Parent.Address.Host = "mh-fedcba9876543210fedcba9876543210"
	launchPath := "/v2/launches/" + key.String()
	parentPath := "/v2/instances/" + string(parent.Address.Instance) + "/admissions/" + placement.ID
	type exchange struct {
		call   string
		status int
		reply  any
	}
	getCaps := exchange{"GET /v2/capabilities", 200, caps}
	getMissing := exchange{"GET " + launchPath, 404, api.Error{Code: "OperationUnobserved"}}
	parentPending := exchange{"PUT " + parentPath + " settle", 503, api.Error{Code: "LifecyclePending"}}
	cases := []struct {
		name      string
		first     bool
		placement *api.ChildAdmission
		exchanges []exchange
		want      launchAction
	}{
		{"recover and settle", false, placement, []exchange{
			getCaps, getMissing,
			{"PUT " + parentPath + " reserve", 200, api.ChildDisposition{Admission: *placement, Phase: "reserved"}},
			{"PUT " + launchPath, 200, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchRefused, Placement: placement}},
			{"PUT " + parentPath + " settle", 200, api.ChildDisposition{Admission: *placement, Phase: "canceled"}},
		}, launchRefuse},
		{"opened row after child exit", false, placement, []exchange{
			getCaps, {"GET " + launchPath, 200, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchOpened, Target: &child, Placement: placement}}, parentPending,
		}, launchAdopt},
		{"refused row with pending parent", false, placement, []exchange{
			getCaps, {"GET " + launchPath, 200, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchRefused, Placement: placement}}, parentPending,
		}, launchUnknown},
		{"canceled row with pending parent", false, placement, []exchange{
			getCaps, {"GET " + launchPath, 200, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchCanceled, Placement: placement}}, parentPending,
		}, launchUnknown},
		{"missing parent refuses a first submission for an absent row", true, &lostParent, []exchange{
			getCaps, getCaps, getMissing,
		}, launchRefuse},
		{"missing parent leaves outcome unknown for an absent row in recovery", false, &lostParent, []exchange{
			getCaps, getMissing, getCaps, getMissing,
		}, launchAbandon},
		{"missing parent leaves outcome unknown for a reserved row", false, &lostParent, []exchange{
			getCaps, getMissing, getCaps,
			{"GET " + launchPath, 202, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchReserved, Placement: &lostParent}},
		}, launchAbandon},
		{"missing parent preserves a final row", true, &lostParent, []exchange{
			getCaps, getCaps, {"GET " + launchPath, 200, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchOpened, Target: &child, Placement: &lostParent}},
		}, launchAdopt},
		{"missing parent and gated destination caps keep custody", true, &lostParent, []exchange{
			getCaps, {"GET /v2/capabilities", 503, api.Error{Code: "LifecycleGated"}},
		}, launchUnknown},
		{"missing parent and failed destination get keep custody", true, &lostParent, []exchange{
			getCaps, getCaps, {"GET " + launchPath, 500, api.Error{Code: "InternalError"}},
		}, launchUnknown},
		{"conflict checks once", true, nil, []exchange{
			{"PUT " + launchPath, 409, api.Error{Code: "LifecycleConflict"}}, getCaps,
			{"GET " + launchPath, 202, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchReserved}},
		}, launchUnknown},
		{"rotation fences replay", false, placement, []exchange{
			{"GET /v2/capabilities", 200, rotated}, getMissing,
		}, launchRefuse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := launchReceipt{Key: key, Host: host, Enrollment: enrollment, Placement: tc.placement}
			var err error
			r.Request, err = api.EncodeCreateCommand(api.ShellCreate{CWD: "/a<&b>", Placement: r.Placement})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.decodeCommand(); err != nil {
				t.Fatal(err)
			}
			calls := make(chan string, len(tc.exchanges)+1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				call := req.Method + " " + req.URL.Path
				switch call {
				case "PUT " + parentPath:
					var body struct {
						Admission api.ChildAdmission
						Action    string
					}
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil || tc.placement == nil || body.Admission != *tc.placement {
						t.Errorf("parent command: %+v, %v", body, err)
					}
					call += " " + body.Action
				case "PUT " + launchPath:
					if body, err := io.ReadAll(req.Body); err != nil || !bytes.Equal(body, r.Request) {
						t.Errorf("launch bytes: %q, %v", body, err)
					}
				}
				i := len(calls)
				if i >= len(tc.exchanges) {
					t.Errorf("unexpected call %s", call)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				calls <- call
				next := tc.exchanges[i]
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(next.status)
				if err := json.NewEncoder(w).Encode(next.reply); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			c := fleetclient.New(t.TempDir(), fleet.Local{
				Machines: []fleet.Machine{{Machine: host, Origin: server.URL}},
				Members:  []fleet.Member{{Kind: "computer", DeviceID: enrollment, Machine: host}},
			})
			got := resolveLaunch(t.Context(), c, r, tc.first)
			var actual, want []string
			for len(calls) != 0 {
				actual = append(actual, <-calls)
			}
			for _, ex := range tc.exchanges {
				want = append(want, ex.call)
			}
			if got.action != tc.want || !slices.Equal(actual, want) {
				t.Fatalf("got %+v and %v, want action %d and %v", got, actual, tc.want, want)
			}
			if tc.first && tc.placement == &lostParent && tc.want == launchRefuse {
				for _, parked := range []bool{false, true} {
					f := &launchFlight{receipt: r}
					m := &model{client: c, launches: []*launchFlight{f}, fold: fold{kind: foldDraft}}
					m.form.name.replace("keep me")
					m.form.focus, m.form.submission = formName, f
					if parked {
						m.parkCreateDraft()
					}
					m.settleLaunch(launchSettled{flight: f, launchDecision: got})
					if parked {
						index := slices.IndexFunc(m.rows, func(r browserRow) bool { return r.key.kind == browserCreateDraft })
						if index < 0 {
							t.Fatal("parked refusal lost its editable draft")
						}
						m.selectRow(index)
						m.attach()
					}
					if m.fold.kind != foldDraft || m.form.name.text() != "keep me" || m.form.submission != nil ||
						m.form.focus != formParent || m.form.refusal != "parent left the fleet · choose it again" {
						t.Fatalf("settled draft (parked=%t): %+v", parked, m.form)
					}
				}
			}
		})
	}
}

func TestSealedLaunchBytesSurviveReceiptEncoding(t *testing.T) {
	host, err := machine.Parse("mh-0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	caps := api.HostIdentity{Host: host.String(), Protocol: api.LifecycleProtocol,
		Enrollment: "d-0123456789abcdef0123456789abcdef", StoreIncarnation: api.StoreIncarnation(api.NewUUID())}
	m := &model{ctx: t.Context(), launchLocks: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{}),
		peers: []fleetclient.Peer{{Machine: caps.Host, OK: true, LifecycleAuthority: &api.HostAdvertisement{HostIdentity: caps}}}}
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
	if result := cmd().(launchSettled); result.saveErr != nil || result.action != launchAbandon {
		t.Fatalf("launch with missing roster entry: %+v", result)
	}
	r := m.form.submission.receipt
	file, err := privatefile.Open(r.path(m.client))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	saved, err := readLaunchReceipt(file, r.Key.ID)
	if err != nil || !bytes.Equal(saved.Request, r.Request) {
		t.Fatalf("reopened %q, sealed %q: %v", saved.Request, r.Request, err)
	}
	if p := saved.Placement; p == nil || p.Parent != parent || p.ID != api.WorkflowID("attached launch admission", r.Key.String()) {
		t.Fatalf("reopened placement %+v", p)
	}
}

func TestNewSessionWhileOriginalLaunchIsPending(t *testing.T) {
	host, err := machine.Parse("mh-0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	caps := api.HostIdentity{Host: host.String(), Protocol: api.LifecycleProtocol,
		Enrollment: "d-0123456789abcdef0123456789abcdef", StoreIncarnation: api.StoreIncarnation(api.NewUUID())}
	m := &model{ctx: t.Context(), launchLocks: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{}),
		inputTTY: &readerTerminal{}, navOutput: &paneOutput{}, width: 100, height: 40,
		peers: []fleetclient.Peer{{Machine: caps.Host, OK: true, LifecycleAuthority: &api.HostAdvertisement{HostIdentity: caps}}}}
	m.updateLaunch(m.loadLaunches()())
	submit := func() *launchFlight {
		m.form.name.replace("same name")
		m.form.machine.Handle, m.form.reviewed = caps.Host, &caps
		if m.submitLaunch(fleetclient.Request{Kind: fleetclient.LaunchTerminal, MachineID: host, Name: m.form.name.text(), CWD: "~"}) == nil {
			t.Fatal(m.form.refusal)
		}
		return m.form.submission
	}
	m.openNewDraft()
	first := submit()
	m.settleLaunch(launchSettled{flight: first, launchDecision: launchDecision{action: launchUnknown, reason: "outcome unknown"}})
	m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	row := slices.IndexFunc(m.rows, func(r browserRow) bool { return r.key.kind == browserLaunch && r.key.id == first.receipt.Key.String() })
	if m.fold.kind != foldNone || row < 0 {
		t.Fatal("escape lost the pending launch")
	}
	m.selectRow(row)
	check := m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if check == nil || !first.busy || len(m.launches) != 1 {
		t.Fatal("enter must check the selected launch")
	}
	m.onKey(tea.KeyPressMsg{Code: 'N', Text: "N"})
	if m.fold.kind != foldDraft || m.form.submission != nil || m.form.name.text() != "" || m.form.refusal != "" {
		t.Fatalf("new session inherited the pending form: %+v", m.form)
	}
	defer m.launchVisit.cancelPaint()
	second := submit()
	if first.receipt.Key == second.receipt.Key || len(m.launches) != 2 {
		t.Fatal("an explicit second submission needs its own key")
	}
	result := check().(launchSettled)
	if result.flight != first || result.action != launchAbandon {
		t.Fatalf("expected the old host lookup to settle only the first launch: %+v", result)
	}
	m.updateLaunch(result)
	if m.form.submission != second || m.fold.kind != foldDraft || len(m.launches) != 1 || m.launches[0] != second {
		t.Fatal("the original launch's late reply displaced the new one")
	}
}

func TestParkedWorkspaceApprovalsKeepTheirOwnDecisions(t *testing.T) {
	m := &model{client: fleetclient.New(t.TempDir(), fleet.Local{}), width: 100, height: 40}
	var approvals []*createTrust
	for _, name := range []string{"first", "second"} {
		m.openNewDraft()
		if m.form.trust != nil {
			t.Fatal("new form inherited a parked approval")
		}
		m.form.name.replace(name)
		m.form.trust = &createTrust{view: &workspaceApproval{State: "unknown", ID: api.NewUUID()}}
		approvals = append(approvals, m.form.trust)
		m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
	for _, approval := range approvals {
		row := slices.IndexFunc(m.rows, func(r browserRow) bool { return r.key.kind == browserCreateDraft })
		if row < 0 {
			t.Fatal("missing parked approval")
		}
		m.selectRow(row)
		m.attach()
		if m.form.trust != approval {
			t.Fatal("resumed a different workspace decision")
		}
		m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
}

func TestLaunchSaveFailureRestoresEditableDraft(t *testing.T) {
	m := &model{ctx: t.Context(), launchLocks: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{}), fold: fold{kind: foldDraft}}
	f := &launchFlight{receipt: launchReceipt{Key: api.OperationKey{ID: api.NewUUID()}}}
	m.form.focus, m.form.submission = formName, f
	m.launches = []*launchFlight{f}
	path := f.receipt.path(m.client)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	m.updateLaunch(m.checkLaunch(f, []byte("{}"))())
	if m.form.submission != nil || len(m.launches) != 0 || m.form.focus != formName || !strings.HasPrefix(m.form.refusal, "could not save launch receipt") {
		t.Fatalf("draft after save failure: %+v with %d flights", m.form, len(m.launches))
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed save left an unclaimed path: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(path, "block-removal"), 0700); err != nil {
		t.Fatal(err)
	}
	f = &launchFlight{receipt: f.receipt}
	m.form.submission, m.launches = f, []*launchFlight{f}
	m.updateLaunch(m.checkLaunch(f, []byte("{}"))())
	if !strings.Contains(m.form.refusal, "could not remove unsaved launch receipt") {
		t.Fatalf("cleanup failure missing from refusal: %q", m.form.refusal)
	}
}

func TestLaunchRescanKeepsBackgroundReceiptOffDraft(t *testing.T) {
	m := &model{ctx: t.Context(), launchLocks: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{})}
	m.updateLaunch(m.loadLaunches()())
	r := launchReceipt{
		Key:        api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()},
		Host:       "mh-0123456789abcdef0123456789abcdef",
		Enrollment: "d-0123456789abcdef0123456789abcdef",
		Request:    json.RawMessage(`{"kind":"shell","value":{"cwd":"~"}}`),
	}
	path := r.path(m.client)
	temp := filepath.Join(filepath.Dir(path), ".skid-orphan")
	bad := filepath.Join(filepath.Dir(path), api.NewUUID()+".json")
	if err := os.WriteFile(temp, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := api.EncodeJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteFile(path, data); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	first := m.loadLaunches()().(loadedLaunches)
	if first.err != nil || first.badPath != filepath.Base(path) || len(first.flights) != 0 {
		t.Fatalf("first scan: %+v", first)
	}
	m.updateLaunch(first)
	if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphaned temporary file remains: %v", err)
	}
	notice, ok := m.status.result().(statusFailure)
	if !ok || !strings.Contains(notice.text, path) || !strings.Contains(notice.text, "restore a valid copy") {
		t.Fatalf("missing read notice with remedy: %+v", notice)
	}
	if err := privatefile.WriteFile(path, []byte("{")); err != nil {
		t.Fatal(err)
	}
	second := m.loadLaunches()().(loadedLaunches)
	if second.err != nil || second.badPath != filepath.Base(path) || len(second.flights) != 0 {
		t.Fatalf("second scan should report the newly invalid receipt: %+v", second)
	}
	m.updateLaunch(second)
	notice, ok = m.status.result().(statusFailure)
	if !ok || !strings.HasPrefix(notice.text, "invalid launch receipt ") {
		t.Fatalf("missing invalid receipt notice: %+v", notice)
	}
	if err := os.WriteFile(bad, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	third := m.loadLaunches()().(loadedLaunches)
	if third.err != nil || third.badPath != filepath.Base(bad) || len(third.flights) != 0 {
		t.Fatalf("third scan should report only the new invalid receipt: %+v", third)
	}
	m.updateLaunch(third)
	if err := privatefile.WriteFile(path, data); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	fourth := m.loadLaunches()().(loadedLaunches)
	if fourth.err != nil || fourth.badRead != nil || len(fourth.flights) != 1 {
		t.Fatalf("fourth scan should recover without another notice: %+v", fourth)
	}
	cmd, _ := m.updateLaunch(fourth)
	m.openNewDraft()
	if cmd == nil || m.form.submission != nil || m.fold.kind != foldDraft || len(m.launches) != 1 || len(m.launchReadReports) != 0 {
		t.Fatal("rescan must schedule recovery and leave the new draft editable")
	}
}

func TestLaunchReceiptLockSurvivesFailedRemoval(t *testing.T) {
	c := fleetclient.New(t.TempDir(), fleet.Local{})
	owner := &model{ctx: t.Context(), launchLocks: t.Context(), client: c}
	other := &model{ctx: t.Context(), launchLocks: t.Context(), client: c}
	owner.updateLaunch(owner.loadLaunches()())
	r := launchReceipt{
		Key:        api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()},
		Host:       "mh-0123456789abcdef0123456789abcdef",
		Enrollment: "d-0123456789abcdef0123456789abcdef",
		Request:    json.RawMessage(`{"kind":"shell","value":{"cwd":"~"}}`),
	}
	data, err := api.EncodeJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	path := r.path(c)
	f := &launchFlight{receipt: r}
	if err := f.save(owner.launchLocks, path, data); err != nil {
		t.Fatal(err)
	}
	if got := other.loadLaunches()().(loadedLaunches); got.err != nil || got.badRead != nil || len(got.flights) != 0 {
		t.Fatalf("other process claimed a locked receipt: %+v", got)
	} else {
		other.updateLaunch(got)
	}
	f.stopLock()
	if err := f.lock.Close(); err != nil {
		t.Fatal(err)
	}
	got := other.loadLaunches()().(loadedLaunches)
	if got.err != nil || got.badRead != nil || len(got.flights) != 1 {
		t.Fatalf("other process did not claim the receipt after lock release: %+v", got)
	}
	other.updateLaunch(got)
	f = got.flights[0]
	dir := filepath.Dir(path)
	if os.Geteuid() == 0 {
		t.Skip("removal fixture requires ordinary directory permissions")
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	other.settleLaunch(launchSettled{flight: f, launchDecision: launchDecision{action: launchRefuse, reason: "refused"}})
	if !f.settled || len(other.launches) != 1 || other.checkLaunch(f, nil) != nil {
		t.Fatalf("failed removal lost or re-drove the settled flight: %+v", f)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	notice, ok := other.status.result().(statusFailure)
	if !ok || !strings.HasPrefix(notice.text, "could not clear launch receipt") {
		t.Fatalf("missing cleanup failure notice: %+v", notice)
	}
	reported := other.status.operation
	for _, m := range []*model{other, owner} {
		if got := m.loadLaunches()().(loadedLaunches); got.err != nil || got.badRead != nil || len(got.flights) != 0 {
			t.Fatalf("scan re-adopted a settled receipt: %+v", got)
		} else if cmd, _ := m.updateLaunch(got); cmd != nil {
			t.Fatal("scan scheduled recovery for a settled receipt")
		}
	}
	if other.status.operation != reported {
		t.Fatal("failed cleanup retry repeated its notice")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	other.updateLaunch(other.loadLaunches()())
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || len(other.launches) != 0 {
		t.Fatalf("cleanup retry left the receipt or flight: %v, %v", err, other.launches)
	}
	if _, err := f.lock.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("cleanup retry left the receipt open: %v", err)
	}
}

func TestLayoutUnapprovedRefusal(t *testing.T) {
	m := &model{ctx: t.Context(), launchLocks: t.Context(), cursor: -1, client: fleetclient.New(t.TempDir(), fleet.Local{})}
	m.fold = fold{kind: foldDraft}
	m.form.machine.Handle = "desktop"
	f := &launchFlight{receipt: launchReceipt{Key: api.OperationKey{ID: api.NewUUID()}}}
	path := f.receipt.path(m.client)
	if err := f.save(m.launchLocks, path, []byte("{}")); err != nil {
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
