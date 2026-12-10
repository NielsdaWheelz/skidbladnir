package agentcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestOrchestrationCommandSubjects(t *testing.T) {
	saved := api.SavedAddress{
		Host: "mh-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Enrollment: "d-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Conversation: api.AgentConversation{Provider: "codex", Account: "personal", Thread: "one"},
	}
	savedRef, err := api.EncodeLifecycleReference(saved)
	if err != nil {
		t.Fatal(err)
	}
	key := api.OperationKey{Incarnation: "00000000-0000-4000-8000-000000000001", ID: "00000000-0000-4000-8000-000000000002"}
	input := api.InputSubject(saved, key)
	inputRef, err := input.Ref()
	if err != nil {
		t.Fatal(err)
	}
	wait, err := parse([]string{"wait", inputRef, "--timeout", "0", "--json"})
	if err != nil || wait.subject == nil || !wait.subject.Matches(input) || !wait.immediateWait {
		t.Fatalf("zero timeout did not observe the exact input: %v", err)
	}
	wait, err = parse([]string{"wait", inputRef})
	if err != nil || wait.immediateWait || wait.request.WaitTimeout != 0 {
		t.Fatalf("untimed wait has a local deadline: %v", err)
	}
	read, err := parse([]string{"read", savedRef, "--view", "activity", "--cursor", "next"})
	if err != nil || read.saved == nil || *read.saved != saved || read.historyView != "activity" || read.historyCursor != "next" {
		t.Fatalf("lost history scope: %v", err)
	}
	turn := api.OrchestrationTurn{Conversation: saved, WriterEpoch: key.ID, ReceivingTurn: "turn/one"}
	turnRef, err := turn.Ref()
	if err != nil {
		t.Fatal(err)
	}
	send, err := parse([]string{"send", savedRef, "--id", key.String(), "--steer", turnRef, "--return", "--wait", "--stdin"})
	if err != nil || send.saved == nil || *send.saved != saved || send.subject == nil || *send.subject != input ||
		send.steer == nil || *send.steer != turn || !send.wantReturn || !send.waitAfterSend || !send.stdin {
		t.Fatalf("lost submitted scope or delivery options: %v", err)
	}
	independent, err := parse([]string{"send", savedRef, "--", "exact bytes"})
	if err != nil || independent.steer != nil || independent.request.Text != "exact bytes" {
		t.Fatalf("lost independent disposition: %v", err)
	}
	reply, err := parse([]string{"reply", inputRef, "--stdin", "--id", key.String()})
	if err != nil || reply.subject == nil || *reply.subject != input || reply.controlKey != key {
		t.Fatalf("lost inbound origin selection: %v", err)
	}
	question := api.OrchestrationQuestion{Conversation: saved, WriterEpoch: string(key.Incarnation), InteractionID: key.ID}
	questionRef, err := question.Ref()
	if err != nil {
		t.Fatal(err)
	}
	answer, err := parse([]string{"answer", questionRef, "--id", key.String(), "--stdin"})
	mode, ok := answer.answer.mode.(sendQuestionAnswer)
	if err != nil || !ok || mode.ref != api.MessageQuestionRef(question) || mode.key != key {
		t.Fatalf("lost question or operation key: %v", err)
	}
	for _, target := range []string{inputRef, turnRef} {
		stop, err := parse([]string{"stop", target, "--id", key.String()})
		if err != nil || stop.stopScope == nil || stop.controlKey != key {
			t.Fatalf("lost stop scope or operation key: %v", err)
		}
		got, _ := stop.stopScope.Ref()
		if got != target {
			t.Fatalf("stop widened from %q to %q", target, got)
		}
	}
	for _, args := range [][]string{
		{"wait", savedRef}, {"wait", inputRef, "--state", "idle"}, {"read", inputRef},
		{"read", "t-0123456789abcdef"}, {"result", key.ID, "--machine", "here"}, {"ack", inputRef},
		{"send", savedRef, "--mode", "queue", "--id", key.ID, "--stdin"},
		{"send", savedRef, "--id", key.ID, "--stdin"}, {"send", savedRef, "--stdin", "--timeout", "1s"},
		{"send", "t-0123456789abcdef", "hi"}, {"send", savedRef, "--steer", inputRef, "--stdin"},
		{"stop", savedRef, "--id", key.String()}, {"stop", turnRef, "--id", key.ID},
		{"answer", "t-0123456789abcdef", "--id", key.ID, "--stdin"}, {"answer", inputRef, "--id", key.String(), "--stdin"},
		{"reply", "old-return-address", "--stdin"}, {"reply", inputRef}, {"reply", inputRef, "--id", key.ID, "--stdin"},
		{"keys", "t-0123456789abcdef", "C-c"}, {"terminal", "read", "t-0123456789abcdef", "--mode", "queue"},
	} {
		if _, err := parse(args); err == nil {
			t.Fatalf("accepted obsolete or mismatched selector %v", args)
		}
	}
	raw, err := parse([]string{"terminal", "read", "t-0123456789abcdef"})
	if err != nil || !raw.rawTerminal || raw.request.Handle != "t-0123456789abcdef" {
		t.Fatalf("lost native pane selection: %v", err)
	}
	native, err := parse([]string{"result", "--assignment-id", key.ID, "--machine-id", saved.Host})
	if err != nil || native.request.Assignment == nil || native.request.Assignment.InputID != key.ID {
		t.Fatalf("lost explicit native assignment: %v", err)
	}
}

// The public shell wait observes an exact input and verifies the sealed bytes.
// A pending input must remain independently observable without reading or acknowledging a result.
func TestExactWaitShellOutput(t *testing.T) {
	saved := api.SavedAddress{
		Host: "mh-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Enrollment: "d-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Conversation: api.AgentConversation{Provider: "codex", Account: "owner", Thread: api.NewUUID()},
	}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	input := api.InputSubject(saved, key)
	ref, _ := input.Ref()
	addr, _ := api.EncodeLifecycleReference(saved)
	path := "/v2/orchestration/" + addr + "/input/" + key.String()
	const answer = "déjà vu\n\n"
	page := api.OrchestrationResultPage{
		Manifest: api.OrchestrationManifest{
			Subject: input, Input: input,
			Binding: api.OrchestrationBinding{Conversation: saved, WriterEpoch: api.NewUUID(), AcceptedItem: "item", ReceivingTurn: "turn"},
			Digest:  strings.Repeat("b", 64),
			Result:  api.ReviewAsideResult{ActualRoot: "turn", State: api.ReviewResultAnswered, Length: len(answer), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))},
		},
		Page: base64.StdEncoding.EncodeToString([]byte(answer)),
	}
	var done atomic.Bool
	var holdPoll atomic.Bool
	var observations atomic.Int32
	var resultReads atomic.Int32
	polls := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("wait mutated %s", r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var value any
		switch r.URL.Path {
		case path:
			observations.Add(1)
			budget := r.URL.Query().Get("timeoutMs")
			if budget != "0" {
				select {
				case polls <- budget:
				default:
				}
				if holdPoll.Load() {
					<-r.Context().Done()
					return
				}
			}
			if done.Load() || budget != "0" {
				value = api.DoneWait(input, api.AnsweredOutcome(input))
			} else {
				value = api.PendingWait(input, api.InputProgress(api.QueuedAdmission("q-1")))
			}
		case path + "/result":
			resultReads.Add(1)
			value = page
		default:
			t.Errorf("looked up a different target %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewEncoder(w).Encode(value); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	config := fmt.Sprintf(`{"machine":{"id":"mh-11111111111111111111111111111111","lifecycle_generation":"%s"},"fleet":{"deviceId":"d-11111111111111111111111111111111","state":{"machines":[{"machine":"%s","name":"test","origin":"%s"}],"members":[{"kind":"computer","machine":"%s","deviceId":"%s"}]}}}`, key.Incarnation, saved.Host, server.URL, saved.Host, saved.Enrollment)
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"wait", ref, "--config", dir}
	var out, status bytes.Buffer
	run := func(ctx context.Context, flags ...string) int {
		out.Reset()
		status.Reset()
		return Run(ctx, append(args, flags...), strings.NewReader(""), &out, &status)
	}
	code := run(t.Context(), "--timeout", "0")
	if code != 4 || out.Len() != 0 || observations.Load() != 1 || resultReads.Load() != 0 || !strings.Contains(status.String(), "queue q-1") {
		t.Fatalf("pending input: exit %d, stdout %q, stderr %q", code, out.Bytes(), status.String())
	}
	done.Store(true)
	code = run(t.Context(), "--timeout", "0")
	if code != 0 || out.String() != answer || observations.Load() != 2 || resultReads.Load() != 1 || !strings.Contains(status.String(), ref) {
		t.Fatalf("answered input: exit %d, stdout %q, stderr %q", code, out.Bytes(), status.String())
	}

	done.Store(false)
	code = run(t.Context())
	if code != 0 || out.String() != answer || resultReads.Load() != 2 || len(polls) != 1 || <-polls != "30000" {
		t.Fatalf("untimed input: exit %d, stdout %q, stderr %q", code, out.Bytes(), status.String())
	}

	holdPoll.Store(true)
	code = run(t.Context(), "--timeout", "250ms")
	if code != 4 || out.Len() != 0 || resultReads.Load() != 2 || !strings.Contains(status.String(), "queue q-1") || len(polls) != 1 {
		t.Fatalf("timed input: exit %d, stdout %q, stderr %q", code, out.Bytes(), status.String())
	}
	<-polls

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	go func() {
		select {
		case <-polls:
			cancel()
		case <-ctx.Done():
		}
	}()
	code = run(ctx)
	if code != 1 || out.Len() != 0 || resultReads.Load() != 2 || !strings.Contains(status.String(), "unavailable · not_sent · "+ref) {
		t.Fatalf("cancelled input: exit %d, stdout %q, stderr %q", code, out.Bytes(), status.String())
	}
}

func TestExactFeedbackBeforeCapabilities(t *testing.T) {
	const host = "mh-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const enrollment = "d-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	incarnation := api.StoreIncarnation(api.NewUUID())
	prior := api.OperationKey{Incarnation: incarnation, ID: api.NewUUID()}
	key := api.OperationKey{Incarnation: incarnation, ID: api.NewUUID()}
	conversation := api.ReviewConversation{Provider: "Codex", Account: strings.Repeat("b", 64), Thread: api.NewUUID()}
	saved, err := json.Marshal(conversation)
	if err != nil {
		t.Fatal(err)
	}
	address := api.SavedAddress{Host: host, Enrollment: enrollment, Conversation: conversation}
	savedRef, err := api.EncodeLifecycleReference(address)
	if err != nil {
		t.Fatal(err)
	}
	turnRef, err := (api.OrchestrationTurn{Conversation: address, WriterEpoch: api.NewUUID(), ReceivingTurn: "running-turn"}).Ref()
	if err != nil {
		t.Fatal(err)
	}
	inputRef, err := api.InputSubject(address, key).Ref()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		args  []string
		input string
		want  string
	}{
		{
			name:  "keyed start",
			args:  []string{"start", "--machine-id", host, "--interface", "managed", "--profile", "work", "--id", key.String(), "--stdin"},
			input: "start this work",
			want:  "preparing launch on " + host + " · id " + key.String() + " · not sent\n",
		},
		{
			name: "observe launch",
			args: []string{"start", "--machine-id", host, "--id", key.String(), "--observe"},
			want: "checking launch on " + host + " · id " + key.String() + "\n",
		},
		{
			name: "reopen",
			args: []string{"start", "--machine-id", host, "--id", key.String(), "--resume-from", prior.String(), "--conversation", string(saved)},
			want: "reopening saved chat " + conversation.Thread + " on " + host + " · id " + key.String() + " · not sent\n",
		},
		{
			name:  "steer",
			args:  []string{"send", savedRef, "--steer", turnRef, "--id", key.String(), "--stdin"},
			input: "continue the selected turn",
			want: "preparing steer · " + turnRef + " · not sent\n" +
				"input " + inputRef + "\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contacted := make(chan struct{}, 1)
			respond := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v2/capabilities" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				contacted <- struct{}{}
				select {
				case <-respond:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"code":"CapabilitiesUnavailable","dispatch":"not_sent"}`)
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			config := fmt.Sprintf(`{"machine":{"id":"mh-11111111111111111111111111111111","lifecycle_generation":"%s"},"fleet":{"deviceId":"d-11111111111111111111111111111111","state":{"machines":[{"machine":"%s","name":"test","origin":"%s"}],"members":[{"kind":"computer","machine":"%s","deviceId":"%s"}]}}}`, incarnation, host, server.URL, host, enrollment)
			if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			stdout, err := os.CreateTemp(dir, "stdout")
			if err != nil {
				t.Fatal(err)
			}
			defer stdout.Close()
			stderr, err := os.CreateTemp(dir, "stderr")
			if err != nil {
				t.Fatal(err)
			}
			defer stderr.Close()
			exit := make(chan int, 1)
			go func() {
				exit <- Run(ctx, append(tc.args, "--config", dir, "--json"), strings.NewReader(tc.input), stdout, stderr)
			}()
			select {
			case <-contacted:
			case <-time.After(2 * time.Second):
				t.Fatal("command did not reach the stalled capability read")
			}
			before, err := os.ReadFile(stderr.Name())
			if err != nil {
				t.Fatal(err)
			}
			provisionalStdout, err := os.ReadFile(stdout.Name())
			if err != nil {
				t.Fatal(err)
			}
			close(respond)
			if code := <-exit; code != 1 {
				t.Errorf("capability refusal exited %d", code)
			}
			if string(before) != tc.want {
				t.Errorf("feedback before the capability response = %q, want %q", before, tc.want)
			}
			after, err := os.ReadFile(stderr.Name())
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != tc.want {
				t.Errorf("unexpected additional progress: %q", after)
			}
			final, err := os.ReadFile(stdout.Name())
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				OK    bool      `json:"ok"`
				Error api.Error `json:"error"`
			}
			if len(provisionalStdout) != 0 || json.Unmarshal(final, &envelope) != nil || envelope.OK ||
				envelope.Error.Code != "CapabilitiesUnavailable" || envelope.Error.Dispatch != "not_sent" {
				t.Errorf("unexpected JSON: before response %q, final %q", provisionalStdout, final)
			}
		})
	}
}

func TestKeyedDelegationFeedback(t *testing.T) {
	const host = "mh-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--profile", "work", "--stdin"}, "preparing delegation to " + host + " · id " + key.String() + " · not sent\n"},
		{[]string{"--observe"}, "checking delegation to " + host + " · id " + key.String() + "\n"},
	} {
		args := []string{"start", "--delegate", "--machine-id", host, "--id", key.String(), "--config", t.TempDir(), "--json"}
		var out, status bytes.Buffer
		code := Run(t.Context(), append(args, tc.flags...), strings.NewReader("do this work"), &out, &status)
		if code != 1 || status.String() != tc.want || !strings.Contains(out.String(), "configuration_invalid") {
			t.Errorf("before configuration: exit %d, stderr %q, stdout %q", code, status.String(), out.String())
		}
	}
}

func TestReplyProgressBeforeCallerProof(t *testing.T) {
	incarnation := api.StoreIncarnation(api.NewUUID())
	key := api.OperationKey{Incarnation: incarnation, ID: api.NewUUID()}
	address := api.SavedAddress{
		Host: "mh-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Enrollment: "d-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Conversation: api.ReviewConversation{Provider: "codex", Account: "personal", Thread: "one"},
	}
	ref, err := api.InputSubject(address, key).Ref()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config := fmt.Sprintf(`{"machine":{"id":"mh-11111111111111111111111111111111","lifecycle_generation":"%s"},"fleet":{"deviceId":"d-11111111111111111111111111111111"}}`, incarnation)
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	var out, status bytes.Buffer
	code := Run(t.Context(), []string{"reply", ref, "--stdin", "--id", key.String(), "--config", dir, "--json"},
		strings.NewReader("note"), &out, &status)
	want := "preparing reply · " + ref + " · not sent\n" +
		"reply to " + ref + " · id " + key.String() + "\n"
	if status.String() != want {
		t.Errorf("reply progress = %q, want %q", status.String(), want)
	}
	var result struct {
		OK    bool      `json:"ok"`
		Error api.Error `json:"error"`
	}
	if code != 1 || json.Unmarshal(out.Bytes(), &result) != nil || result.OK ||
		result.Error.Code != "replying_conversation_unproved" || result.Error.Dispatch != "not_sent" {
		t.Fatalf("unproved caller exited %d, stdout %q", code, out.String())
	}
}
