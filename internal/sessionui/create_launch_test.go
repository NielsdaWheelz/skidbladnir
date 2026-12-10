package sessionui

import (
	"bytes"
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
	dropped := fleetclient.Failed("machine_unknown", "not_sent").Error
	pending := fleetclient.Failed("LifecyclePending", "unknown").Error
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
		{"parent re-enrolled before send", reserveLaunchParent, false, "", "", nil, replaced, launchUnknown, ""},
		{"parent removed before send", reserveLaunchParent, false, "", "", nil, dropped, launchUnknown, ""},
		{"parent settlement lost", finishLaunchParent, false, api.LaunchOpened, "", target, offline, launchUnknown, ""},
		{"parent settlement conflict", finishLaunchParent, false, api.LaunchEnded, "", nil, conflict, launchRefuse, "ended"},
		{"parent settlement pending after end", finishLaunchParent, false, api.LaunchEnded, "", nil, pending, launchRefuse, "ended"},
		{"parent settlement pending after open", finishLaunchParent, false, api.LaunchOpened, "", target, pending, launchUnknown, ""},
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
	caps := api.LaunchHostCapabilities{HostCapabilities: api.HostCapabilities{
		Host: host, Enrollment: enrollment, StoreIncarnation: key.Incarnation, Protocol: api.LifecycleProtocol,
	}, CurrentProtocol: api.CurrentProtocol}
	rotated := caps
	rotated.StoreIncarnation = api.StoreIncarnation(api.NewUUID())
	serverID := "v1-0123456789abcdef0123456789abcdef.1.1"
	parent := api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.OwnedBinding{Server: serverID, Session: serverID + ".1", Pane: "%1", Generation: api.NewUUID()}}
	placement := &api.ChildAdmission{ID: api.NewUUID(), Parent: parent, ParentIncarnation: key.Incarnation,
		Launch: key, DestinationHost: host, DestinationEnrollment: enrollment}
	launchPath := "/v2/launches/" + key.String()
	parentPath := "/v2/instances/" + string(parent.Address.Instance) + "/admissions/" + placement.ID
	type exchange struct {
		call   string
		status int
		reply  any
	}
	getCaps := exchange{"GET /v2/capabilities", 200, caps}
	getMissing := exchange{"GET " + launchPath, 404, api.Error{Code: "OperationUnobserved"}}
	cases := []struct {
		name          string
		first, placed bool
		exchanges     []exchange
		want          launchAction
	}{
		{"recover and settle", false, true, []exchange{
			getCaps, getMissing,
			{"PUT " + parentPath + " reserve", 200, api.ChildDisposition{Admission: *placement, Phase: "reserved"}},
			{"PUT " + launchPath, 200, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchEnded, Placement: placement}},
			{"PUT " + parentPath + " settle", 503, api.Error{Code: "LifecyclePending"}},
		}, launchRefuse},
		{"conflict checks once", true, false, []exchange{
			{"PUT " + launchPath, 409, api.Error{Code: "LifecycleConflict"}}, getCaps,
			{"GET " + launchPath, 202, api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchReserved}},
		}, launchUnknown},
		{"rotation fences replay", false, true, []exchange{
			{"GET /v2/capabilities", 200, rotated}, getMissing,
		}, launchRefuse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := launchReceipt{Key: key, Host: host, Enrollment: enrollment}
			if tc.placed {
				r.Placement = placement
			}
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
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Admission != *placement {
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
	if result := cmd().(launchSettled); result.saveErr != nil || result.action != launchAbandon {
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

func TestLaunchSaveFailureReturnsToDraft(t *testing.T) {
	m := &model{ctx: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{}), fold: fold{kind: foldDraft}}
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
		t.Fatalf("failed save remains: %v", err)
	}
}

func TestLaunchRescanKeepsBackgroundReceiptOffDraft(t *testing.T) {
	m := &model{ctx: t.Context(), client: fleetclient.New(t.TempDir(), fleet.Local{})}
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
	for _, artifact := range []string{temp, bad} {
		if err := os.WriteFile(artifact, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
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
	if first.err == nil || first.invalid != filepath.Base(bad) || len(first.flights) != 0 {
		t.Fatalf("first scan: %+v", first)
	}
	m.updateLaunch(first)
	if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphaned temporary file remains: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	second := m.loadLaunches()().(loadedLaunches)
	if second.err != nil || second.invalid != "" || len(second.flights) != 1 {
		t.Fatalf("second scan: %+v", second)
	}
	cmd, _ := m.updateLaunch(second)
	m.openNewDraft()
	if cmd == nil || m.form.submission != nil || m.fold.kind != foldDraft || len(m.launches) != 1 {
		t.Fatal("rescan must schedule recovery and leave the new draft editable")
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
