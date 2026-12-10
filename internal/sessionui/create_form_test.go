package sessionui

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

func TestCreateFormWalk(t *testing.T) {
	const a = "mh-0123456789abcdef0123456789abcdef"
	const b = "mh-fedcba9876543210fedcba9876543210"
	observed, err := group.ParseDraft("projects")
	if err != nil {
		t.Fatal(err)
	}
	session := fleetclient.Session{Name: "parent", CWD: "/a/foo", Group: observed, Ref: fleetclient.Ref{Reference: fleetclient.Reference{Machine: a, TmuxID: "1", IdentityToken: "one"}}}
	codex := api.Profile{Key: "codex", Provider: "Codex", Interfaces: []api.LaunchMode{api.LaunchManaged, api.LaunchNative}}
	claude := api.Profile{Key: "claude", Provider: "Claude", Interfaces: []api.LaunchMode{api.LaunchNative}}
	for _, seed := range []uint64{5, 31, 71, 101} {
		r := rand.New(rand.NewPCG(seed, seed+1))
		w := createWorld{peers: []fleetclient.Peer{
			{Machine: a, Label: "macbook", OK: true, Profiles: []api.Profile{codex, claude}, Sessions: []fleetclient.Session{session}},
			{Machine: b, Label: "desktop", OK: true, Profiles: []api.Profile{claude}},
		}, directories: map[string]string{a: "/a/foobar"}}
		f := openCreateForm(w, createForm{machine: fleetclient.Machine{Handle: a, Label: "macbook"}})
		values := func(f createForm) [formFieldCount]any {
			return [formFieldCount]any{f.machine, f.agent().profile, f.agent().mode, f.place, f.group, f.parent, f.name, f.activePaths().pending}
		}
		for step := range 1000 {
			fail := func(message string) { t.Fatalf("seed %d, step %d, focus %d: %s", seed, step, f.focus, message) }
			switch r.IntN(6) {
			case 0:
				choices := []string{"", "mac", "dsk", "cl", "managed", "foo", "/a/new", "no match", "terminal", "new", "bad\x00"}
				var search bool
				f, search = f.typed(w, choices[r.IntN(len(choices))])
				if search {
					f.search = searchLoading{step}
				}
			case 1:
				if f.focus < formName && f.fieldPresent(w, f.focus) {
					f = f.move(w, r.IntN(2)*2-1)
				}
			case 2:
				to := formField(r.IntN(int(formFieldCount)))
				old := values(f)
				next := f.leave(w, to)
				for field, value := range values(next) {
					if reflect.DeepEqual(value, old[field]) {
						continue
					}
					allowed := formField(field) == f.focus
					switch f.focus {
					case formMachine:
						allowed = allowed || field == int(formDirectory) || field == int(formProfile) || field == int(formInterface) || field == int(formGroup) || field == int(formPaths)
					case formProfile:
						allowed = allowed || field == int(formInterface) || field == int(formDirectory) || field == int(formPaths)
					case formInterface:
						allowed = allowed || field == int(formDirectory) || field == int(formPaths)
					case formDirectory:
						allowed = allowed || field == int(formGroup)
					}
					if !allowed {
						fail("settlement changed an unrelated value")
					}
				}
				if f.machine.Handle != next.machine.Handle || f.agent().profile != next.agent().profile {
					if len(next.extraDirs.selected()) != 0 || len(next.worktreeRepos.selected()) != 0 ||
						next.extraDirs.pending != "" || next.worktreeRepos.pending != "" {
						fail("changed scope kept directory consent")
					}
				}
				if f.focus < formName && f.fieldPresent(w, f.focus) {
					choice, ok := f.chosen(w, f.candidates(w))
					if (!ok || choice.key == f.current(w, f.focus).key) && !reflect.DeepEqual(old, values(next)) {
						fail("unchanged choice changed a value")
					}
				}
				if f.focus == formGroup && (f.text != "" || f.pick.choice != nil) && !next.groupAccepted {
					fail("leaving group did not accept it")
				}
				f = next
				if f.text != "" {
					fail("left chosen text behind")
				}
			case 3:
				reply := searchReady{directories: []string{"/remote"}}
				revision := step - 1
				if got, ok := f.admitted(f.machine.Handle, f.text+"-old", revision, reply); ok || !reflect.DeepEqual(got, f) {
					fail("stale search text changed state")
				}
				if got, ok := f.admitted("other", f.text, revision, reply); ok || !reflect.DeepEqual(got, f) {
					fail("stale search machine changed state")
				}
				if loading, ok := f.search.(searchLoading); ok {
					revision = loading.revision - 1
					if got, ok := f.admitted(f.machine.Handle, f.text, revision, reply); ok || !reflect.DeepEqual(got, f) {
						fail("stale search revision changed state")
					}
					revision = loading.revision
					before, hadPick := f.chosen(w, f.candidates(w))
					f, _ = f.admitted(f.machine.Handle, f.text, revision, reply)
					if after, ok := f.chosen(w, f.candidates(w)); hadPick && (!ok || before.key != after.key) {
						fail("admitted search changed the visible pick")
					}
				}
			case 4:
				i := r.IntN(len(w.peers))
				w.peers[i].OK = !w.peers[i].OK
				f = f.refreshPick(w)
			case 5:
				settled := f.leave(w, f.focus)
				req, _, refusal := settled.request(w)
				if refusal != "" {
					break
				}
				expectedCWD := settled.checkout().path
				if settled.isScratch() {
					expectedCWD = ""
				}
				if req.MachineID.String() != settled.machine.Handle || req.Profile != settled.agent().profile ||
					req.Interface != settled.agent().mode || req.CWD != expectedCWD ||
					req.Group != settled.group || req.Name != settled.name ||
					(req.Parent == nil && settled.parent != (api.SessionRef{})) || (req.Parent != nil && *req.Parent != settled.parent) {
					fail("request differs from the settled form")
				}
			}
			if f.focus < formName && f.fieldPresent(w, f.focus) && f.text == "" {
				key := f.current(w, f.focus).key
				if !slices.ContainsFunc(f.candidates(w), func(c formCandidate) bool { return c.key == key }) {
					fail("selected value absent from candidates")
				}
			}
		}
	}
}
