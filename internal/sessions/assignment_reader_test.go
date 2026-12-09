package sessions

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func TestNativeAssignmentChecksReaderBeforeStaging(t *testing.T) {
	pin := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, output, nativePin, prepareExit, reason, trace string
		staged, retainInputs                                bool
	}{
		{"unsupported", "", pin, "0", "native_runtime_unavailable", "reader\n", false, false},
		{"extra output", pin + "\n\n", pin, "0", "native_runtime_unavailable", "reader\n", false, false},
		{"uppercase digest", strings.ToUpper(pin) + "\n", pin, "0", "native_runtime_unavailable", "reader\n", false, false},
		{"grant refused", pin + "\n", pin, "1", "grant_refused", "reader\nprepare\n", true, false},
		{"changed image", pin + "\n", strings.Repeat("b", 64), "0", "native_unavailable", "reader\nprepare\ncheck\n", true, false},
		{"qualified", pin + "\n", pin, "0", "launch_refused", "reader\nprepare\ncheck\ntmux\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			write := func(name, content string, mode os.FileMode) string {
				t.Helper()
				path := filepath.Join(home, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), mode); err != nil {
					t.Fatal(err)
				}
				return path
			}
			const email = "owner@example.invalid"
			write(".config/dev-server/skidbladnir-agy-account", email+"\n", 0o600)
			nativeHome := filepath.Join(home, ".gemini")
			if err := os.Mkdir(nativeHome, 0o700); err != nil {
				t.Fatal(err)
			}
			trace := write("trace", "", 0o600)
			t.Setenv("SKID_READER_TEST_TRACE", trace)
			t.Setenv("SKID_READER_TEST_HOME", nativeHome)
			t.Setenv("SKID_READER_TEST_OUTPUT", tc.output)
			t.Setenv("SKID_READER_TEST_NATIVE_PIN", tc.nativePin)
			t.Setenv("SKID_READER_TEST_PREPARE_EXIT", tc.prepareExit)
			t.Setenv("PATH", home)
			write("provider-runtime-agy-assignment", `#!/bin/sh
if test "$*" = --first-input-pin; then printf '%s\n' "$SKID_READER_TEST_NATIVE_PIN"; exit 0; fi
test "$#" = 2 && test "$1" = --check-assignment-home && test "$2" = "$SKID_READER_TEST_HOME" || exit 3
printf 'reader\n' >> "$SKID_READER_TEST_TRACE"
test -n "$SKID_READER_TEST_OUTPUT" || exit 1
printf '%s' "$SKID_READER_TEST_OUTPUT"
`, 0o700)
			t.Setenv("SKID_AGY_RESEARCH_HELPER", write("agy-research", `#!/bin/sh
printf '%s\n' "$1" >> "$SKID_READER_TEST_TRACE"
if test -f "${2%/*}/brief"; then printf 'brief visible too early\n' >> "$SKID_READER_TEST_TRACE"; fi
case "$1" in
    prepare)
        /bin/mkdir -p "$2/research/corpus" || exit 1
        printf 'private corpus' > "$2/research/corpus/source.txt"
        printf 'separate owner' > "$2/sibling"
        exit "$SKID_READER_TEST_PREPARE_EXIT"
        ;;
    check) printf '/native-agy\n%s\n' "$SKID_READER_TEST_NATIVE_PIN" ;;
    *) exit 1 ;;
esac
`, 0o700))
			tmux, err := tmuxclient.New(write("tmux", `#!/bin/sh
printf 'tmux\n' >> "$SKID_READER_TEST_TRACE"
exit 1
`, 0o700), "assignment-test")
			if err != nil {
				t.Fatal(err)
			}
			dirs, err := workdir.New(home, "")
			if err != nil {
				t.Fatal(err)
			}
			profiles := agentruntime.ResolveProfiles(hostconfig.Settings{
				NativeAntigravity: true,
				Profiles:          []hostconfig.Profile{{Name: "agy", Provider: "antigravity", Home: nativeHome, AccountEmail: email}},
			}, home)
			profile := profiles[0]
			profile.NativeAssignment = true // the command must requalify an advertised profile
			manager := &Manager{tmux: tmux, workdir: dirs, mutations: make(chan struct{}, 1),
				recovery: workspaceRecovery{path: filepath.Join(home, "workspace.json")}}
			manager.settings.Store(&runtimeSettings{byKey: map[agentruntime.ProfileKey]agentruntime.Profile{profile.Key: profile}})
			input := api.NewUUID()
			id := api.AssignmentLaunchID(input)
			req := api.AgentLaunchRequest{
				LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchNative,
				Profile: string(profile.Key), ExpectedAccount: agentruntime.ConfiguredAccountScope(profile),
				Assignment: &api.NativeAssignment{InputID: input, Brief: "read the assigned corpus",
					Grant:                      api.DelegationModes{Permission: "Supervised", Interaction: "default"},
					OwnConversationTaskControl: true, Files: []api.AssignmentFile{}, Billing: "included"},
			}
			receipt, err := manager.LaunchAssignment(t.Context(), id, req, "assignment-caller")
			if err != nil || receipt.State != "refused" || receipt.Reason != tc.reason || receipt.Target != nil ||
				receipt.NativeInput == nil || receipt.NativeInput.State != "refused" {
				t.Errorf("assignment receipt: %+v, %v", receipt, err)
			}
			for _, item := range []struct {
				path string
				keep bool
			}{
				{"brief", tc.retainInputs},
				{filepath.Join(input, "research", "corpus", "source.txt"), tc.retainInputs},
				{filepath.Join(input, "sibling"), tc.staged},
				{"state.json", tc.staged},
			} {
				if _, err := os.Stat(filepath.Join(manager.assignmentDir(id), item.path)); item.keep && err != nil ||
					!item.keep && !errors.Is(err, os.ErrNotExist) {
					t.Errorf("assignment staging %s: %v, want present %t", item.path, err, item.keep)
				}
			}
			observed, found, err := manager.AssignmentReplay(t.Context(), id, req, "assignment-caller")
			if err != nil || !found || observed.Reason != receipt.Reason || observed.State != receipt.State {
				t.Errorf("observed original birth: %+v, found %t, %v", observed, found, err)
			}
			if data, err := os.ReadFile(trace); err != nil || string(data) != tc.trace {
				t.Errorf("assignment effects: %q, %v, want %q", data, err, tc.trace)
			}
		})
	}
}
