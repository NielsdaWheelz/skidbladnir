// Temporary terminal passages rehearsal on macbook. Use explicit opt-in.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcontrol"
	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/gateway"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "terminal-exec", "agent-exec":
			os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
	os.Exit(m.Run())
}

type passageJourney struct {
	t          *testing.T
	state      string
	machine    string
	bearer     string
	server     *httptest.Server
	client     *fleetclient.Client
	profiles   map[string]agentruntime.Profile
	config     gateway.Config
	lock       sync.Mutex
	handler    *gateway.Gateway
	tty        chan api.ReviewReceipt
	lostPath   string
	lostMethod string
	lostCount  int
	lostStatus int
}

func newPassageJourney(t *testing.T) *passageJourney {
	t.Helper()
	python := os.Getenv("SKID_PASSAGE_CANDIDATE_PYTHON")
	if os.Getenv("SKID_PASSAGE_GATEWAY_LIVE") != "1" {
		t.Skip("set SKID_PASSAGE_GATEWAY_LIVE=1 on macbook")
	}
	if !filepath.IsAbs(python) {
		t.Fatal("SKID_PASSAGE_CANDIDATE_PYTHON must name the worker checkout's absolute .venv/bin/python")
	}
	cmd := exec.Command(python, "-B", "-m", "provider_runtime.agent_runtime.worker", "--passage-protocol")
	version, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(version)) != api.PassageProtocol {
		t.Fatalf("candidate passage protocol expected %s, got %q (%v)", api.PassageProtocol, version, err)
	}
	// The named, enrolled server remains in place. Never start/stop/rename it.
	// Existing app sessions remain unmodified. Each fixture owns and removes
	// only its newly created exact name, and its private gateway has no
	// workspace recovery authority over this server.
	epoch, err := exec.Command("tmux", "show-options", "-sv", "@skid_server_epoch").Output()
	if err != nil || !strings.HasPrefix(string(epoch), "v1-") {
		t.Fatal("the installed terminal service must already own a stamped tmux server")
	}
	state, err := os.MkdirTemp("/tmp", "skid-passages-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(state); err != nil {
			t.Error(err)
		}
	})
	mustWrite := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	yaml := filepath.Join(state, "config.yaml")
	mustWrite(yaml, "version: 1\nprofiles: []\nshell: /bin/zsh\n", 0600)
	control, err := fleet.Open(fleet.Options{
		Directory: state, ConfigPath: yaml, HandlePath: filepath.Join(state, "machine-handle"),
		ObserverPath: filepath.Join(state, "observer.json"), Name: "passage-rehearsal",
		Home: home, LoginShell: "/bin/zsh", Version: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := control.Close(); err != nil {
			t.Error(err)
		}
	})
	local, _ := control.Watch()
	j := &passageJourney{
		t: t, state: state, machine: local.Machine, bearer: local.LocalBearer,
		profiles: map[string]agentruntime.Profile{}, tty: make(chan api.ReviewReceipt, 4),
	}
	j.server = httptest.NewServer(http.HandlerFunc(j.serve))
	t.Cleanup(j.server.Close)
	_, port, err := net.SplitHostPort(strings.TrimPrefix(j.server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(python))
	wrappers := []agentruntime.Profile{}
	worker := filepath.Join(state, "worker.py")
	// The real worker still makes real authenticated HTTP calls. Only the
	// destination port of its fixed loopback socket differs in this fixture.
	mustWrite(worker, fmt.Sprintf(`import hashlib
import json
import os
import sys
from http.client import HTTPConnection
from pathlib import Path
from provider_runtime.agent_runtime import worker

port = %s

def connection(host, requested_port, **options):
    if host != "127.0.0.1" or requested_port != 7341:
        raise ValueError("unexpected worker callback endpoint")
    return HTTPConnection(host, port, **options)

worker.HTTPConnection = connection
scope = %q
if scope == "start-stdin":
    import time

    time.sleep(0.75)
if scope == "capacity":
    from provider_runtime.agent_runtime._worker_claude import ClaudeWorker

    native_send = ClaudeWorker._send

    async def send(self, action, text):
        if not text.startswith("earlier conversation and excerpts are quoted background.") or "\n> [commandExecution]\n> " not in text:
            return await native_send(self, action, text)
        raw = text.encode()
        receipt = Path(__file__).with_name("fixture-capacity-receipt.json")
        with receipt.open("x") as out:
            json.dump({"actionId": action, "length": len(raw), "sha256": hashlib.sha256(raw).hexdigest()}, out)
        assert self.root.id == action
        outcome = self._for_root(self.root, {
            "type": "result", "session_id": self.thread_id, "user_message_uuids": [action],
            "terminal_reason": "prompt_too_long", "subtype": "error_during_execution", "is_error": True,
        })
        assert outcome.reason == "capacity_refused"
        self.root.result.set_result(outcome)

    ClaudeWorker._send = send

provider = sys.argv[1]
sys.argv[1:] = [provider,
    "--socket", os.environ["SKID_MANAGED_SOCKET"],
    "--results", os.environ["SKID_MANAGED_RESULTS"],
    "--executable", os.environ["PASSAGE_TEST_PROVIDER"],
    *sys.argv[2:]]
worker.main()
`, port, os.Getenv("SKID_PASSAGE_GATEWAY_SCOPE")), 0600)
	for _, provider := range []agentruntime.Provider{agentruntime.ProviderCodex, agentruntime.ProviderClaude} {
		label := strings.ToLower(provider.String())
		profileName := "work2"
		if provider == agentruntime.ProviderClaude && os.Getenv("SKID_PASSAGE_CLAUDE_PROFILE") == "work" {
			profileName = "work"
		}
		profileHome := filepath.Join(home, "."+label+"-"+profileName)
		t.Logf("fixture %s native profile %s", label, profileName)
		executable := filepath.Join(home, ".local", "bin", label)
		if _, err := os.Stat(executable); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(state, label)
		accountEnv := "CODEX_HOME"
		extra := "--approval-policy never --sandbox read-only"
		if provider == agentruntime.ProviderClaude {
			accountEnv = "CLAUDE_CONFIG_DIR"
			extra = ""
		}
		mustWrite(path, fmt.Sprintf("#!/bin/sh\nexport %s=%q SKID_MANAGED_PROVIDER=%q PASSAGE_TEST_PROVIDER=%q PYTHONDONTWRITEBYTECODE=1\nexec %q %q %s %s \"$@\"\n",
			accountEnv, profileHome, provider, executable, python, worker, label, extra), 0700)
		p := agentruntime.Profile{Key: agentruntime.ProfileKey(label + "-fixture"), Label: label, Managed: true, Command: path, Provider: provider, Home: profileHome}
		j.profiles[label] = p
		wrappers = append(wrappers, p)
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	work, err := workdir.New(home, "")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the installed tmux lease. Start only this manager's recovery
	// lifecycle, and fence workspace recovery using its private checkpoint so
	// it can never restore or stamp any host sessions during the fixture.
	branch := filepath.Join(state, "session-branches-"+local.Machine+".json")
	mustWrite(branch, `{"nodes":{}}`, 0600)
	mustWrite(branch+".format", "2\n", 0600)
	mustWrite(filepath.Join(state, "workspace.json"), "fenced test workspace", 0600)
	manager, err := sessions.New(sessions.Config{
		WorkerExecutable: filepath.Join(root, "bin", "provider-runtime-worker"),
		Machine:          control.Machine(), CheckpointPath: filepath.Join(state, "workspace.json"),
		TmuxPath: tmux, ShellPath: "/bin/zsh", Workdir: work, Profiles: wrappers,
	})
	if err != nil {
		t.Fatal(err)
	}
	stopRecovery, err := manager.StartRecovery(context.Background(), func(sessions.RecoveryChange) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stopRecovery(); err != nil {
			t.Error(err)
		}
	})
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	j.config = gateway.Config{Agents: agentcontrol.New(manager), Sessions: manager, Workdir: work, Checkout: checkout.New(home, git),
		Fleet: control, StateDir: state, Machine: control.Machine(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	j.restartGateway()
	// Route this client as a paired observer over the private fixture listener.
	// The real service still authenticates its original local bearer.
	local.Machines[0].Origin = j.server.URL
	local.Machine = "mh-ffffffffffffffffffffffffffffffff"
	local.Bearer = j.bearer
	j.client = fleetclient.New(state, local)
	t.Logf("macbook enrolled tmux=%s gateway=%s candidate=%s", strings.TrimSpace(string(epoch)), j.server.URL, root)
	return j
}

func (j *passageJourney) restartGateway() {
	j.lock.Lock()
	defer j.lock.Unlock()
	j.handler = gateway.New(j.config)
}

func (j *passageJourney) serve(w http.ResponseWriter, r *http.Request) {
	j.lock.Lock()
	handler := j.handler
	lost := r.Method == j.lostMethod && r.URL.Path == j.lostPath
	if lost {
		j.lostPath = ""
		j.lostCount++
	}
	j.lock.Unlock()
	if !lost && r.URL.Path != "/v1/internal/managed-submit" {
		handler.ServeHTTP(w, r)
		return
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if lost {
		j.lock.Lock()
		j.lostStatus = rec.Code
		j.lock.Unlock()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	if rec.Code == http.StatusOK {
		var receipt api.ReviewReceipt
		if json.Unmarshal(rec.Body.Bytes(), &receipt) == nil {
			j.tty <- receipt
		}
	}
	for key, values := range rec.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

func (j *passageJourney) request(ctx context.Context, method, path string, in, out any) (int, []byte) {
	j.t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		j.t.Fatal(err)
	}
	var payload io.Reader
	if in != nil {
		payload = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, j.server.URL+path, payload)
	if err != nil {
		j.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+j.bearer)
	req.Header.Set("Skidbladnir-Machine", j.machine)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.PassageProtocolHeader, api.PassageProtocol)
	response, err := j.server.Client().Do(req)
	if err != nil {
		j.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	encoded, err := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if err != nil {
		j.t.Fatal(err)
	}
	if out != nil && response.StatusCode >= 200 && response.StatusCode < 300 {
		if err := json.Unmarshal(encoded, out); err != nil {
			j.t.Fatalf("%s %s returned invalid JSON: %v", method, path, err)
		}
	}
	return response.StatusCode, encoded
}

func (j *passageJourney) ok(ctx context.Context, method, path string, in, out any, want int) {
	j.t.Helper()
	got, body := j.request(ctx, method, path, in, out)
	if got != want {
		j.t.Fatalf("%s %s returned %d, want %d: %.1200s", method, path, got, want, body)
	}
}

func (j *passageJourney) cleanSession(name string) {
	j.t.Helper()
	j.t.Cleanup(func() {
		target := "=" + name
		if err := exec.Command("tmux", "has-session", "-t", target).Run(); err != nil {
			return
		}
		if out, err := exec.Command("tmux", "kill-session", "-t", target).CombinedOutput(); err != nil {
			j.t.Errorf("fixture cleanup %s: %s (%v)", name, out, err)
		} else if err := exec.Command("tmux", "has-session", "-t", target).Run(); err == nil {
			j.t.Errorf("fixture %s still present after cleanup", name)
		} else {
			j.t.Logf("fixture %s removed", name)
		}
	})
}

func (j *passageJourney) create(ctx context.Context, model, provider string) api.Target {
	j.t.Helper()
	name := "pass-journey-" + fleetclient.NewBranchID()[:12]
	j.cleanSession(name)
	var created api.ObservedSession
	j.ok(ctx, http.MethodPost, "/v1/sessions", map[string]string{
		"kind": "agent", "interface": "auto", "profile": string(j.profiles[provider].Key),
		"optionalTmuxName": name, "cwd": j.state, "model": model,
	}, &created, http.StatusCreated)
	s := created.Session
	j.t.Logf("created %s %s target %s/%s", provider, model, s.TmuxID, s.ActivePaneID)
	return api.Target{TmuxID: s.TmuxID, IdentityToken: s.IdentityToken, PaneID: s.ActivePaneID}
}

func editPath(target api.Target, id string) string {
	return "/v1/sessions/" + target.TmuxID + "/managed/editor/" + id
}

func (j *passageJourney) awaitPage(ctx context.Context, target api.Target, accepts func(api.ReviewPage) bool) api.ReviewPage {
	j.t.Helper()
	var last []byte
	for ctx.Err() == nil {
		var page api.ReviewPage
		code, body := j.request(ctx, http.MethodPost, "/v1/review-pages", api.ReviewPageRequest{Target: target, Kind: "conversation", Latest: true}, &page)
		if code == http.StatusOK && page.Target != nil && page.Editor != nil {
			if page.Interaction != nil {
				if page.Conversation.Provider != "Claude" ||
					page.Interaction.Kind != "approval" ||
					strings.SplitN(page.Interaction.Message, "\n", 2)[0] != "claude requested mcp__jarvis-memory__memory_view" {
					j.t.Fatalf("unexpected provider interaction %s: %q", page.Interaction.Kind, strings.SplitN(page.Interaction.Message, "\n", 2)[0])
				}
				path := "/v1/sessions/" + target.TmuxID + "/managed/interactions/" + page.Interaction.ID + "/answer"
				j.ok(ctx, http.MethodPut, path, api.ReviewInteractionAnswer{Target: *page.Target, Epoch: page.Epoch, Answer: "allow"}, nil, http.StatusNoContent)
			} else if accepts(page) {
				return page
			}
		}
		last = body
		select {
		case <-time.After(230 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	pane, _ := exec.Command("tmux", "capture-pane", "-p", "-t", target.PaneID).Output()
	j.t.Fatalf("waiting for %s: last %.1400s, fixture pane tail %.320s", target.PaneID, last, bytes.TrimSpace(pane))
	return api.ReviewPage{}
}

func liveText(text string) api.ReviewSegment { return api.ReviewSegment{Text: &text} }

func liveID() string {
	value := fleetclient.NewBranchID()
	return value[:8] + "-" + value[8:12] + "-4" + value[13:16] + "-8" + value[17:20] + "-" + value[20:]
}

func (j *passageJourney) edit(ctx context.Context, target api.Target, page api.ReviewPage, id string, start, end, caret int, segments ...api.ReviewSegment) api.ReviewEditorResult {
	j.t.Helper()
	var out api.ReviewEditorResult
	edit := api.ReviewEditorEdit{Target: *page.Target, Epoch: page.Epoch, Editor: page.Editor.ID,
		ExpectedRevision: page.Editor.Revision, Start: start, End: end, Caret: caret, Segments: segments}
	j.ok(ctx, http.MethodPut, editPath(target, id), edit, &out, http.StatusOK)
	if out.State != "applied" {
		j.t.Fatalf("edit not applied: %+v", out)
	}
	return out
}

func (j *passageJourney) deliver(ctx context.Context, p api.ReviewPage, rev int64, scope, mode string, segments ...api.ReviewSegment) api.ReviewDelivery {
	j.t.Helper()
	var out api.ReviewDelivery
	in := api.ReviewDeliveryRequest{Target: *p.Target, Session: &p.Session, Scope: scope, Mode: mode,
		Epoch: p.Epoch, ObservedRoot: p.CurrentRoot, EditorRevision: rev, Segments: segments}
	action := liveID()
	path := "/v1/reviews/" + p.Session.Handle() + "/deliveries/" + action
	j.ok(ctx, http.MethodPut, path, in, &out, http.StatusOK)
	if out.Receipt == nil || out.Receipt.ActionID != action || out.Receipt.State == "unknown" || out.Receipt.State == "refused" {
		j.t.Fatalf("delivery did not have its accepted action: %+v", out.Receipt)
	}
	return out
}

func (j *passageJourney) seek(ctx context.Context, target api.Target, view api.ReviewPage, seek api.ReviewSeek) api.ReviewPage {
	j.t.Helper()
	for ctx.Err() == nil {
		var out api.ReviewPage
		j.ok(ctx, http.MethodPost, "/v1/review-pages", api.ReviewPageRequest{Target: target, Kind: "conversation", Conversation: view.Conversation, Seek: &seek}, &out, http.StatusOK)
		if out.SeekState == "found" {
			return out
		}
		if out.SeekState != "finding" || out.Continuation == "" {
			j.t.Fatalf("unexpected seek state %+v", out)
		}
		seek.Continuation = out.Continuation
	}
	j.t.Fatal("seek deadline")
	return api.ReviewPage{}
}

func liveReady(page api.ReviewPage) bool {
	return page.Activity == "idle" && slices.Contains(page.Modes, "direct")
}

func liveAssistant(block api.ReviewBlock) bool {
	return block.Sealed && (block.Source.ItemKind == "agentMessage" || block.Source.ItemKind == "assistant")
}

func TestPassagesStartStdinLive(t *testing.T) {
	if os.Getenv("SKID_PASSAGE_GATEWAY_SCOPE") != "start-stdin" {
		t.Skip("set SKID_PASSAGE_GATEWAY_SCOPE=start-stdin")
	}
	j := newPassageJourney(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	binary, directory := j.viewerBinary(ctx)
	name := "pass-stdin-" + fleetclient.NewBranchID()[:12]
	j.cleanSession(name)
	const answer = "SKID-INITIAL-PROMPT-OBSERVED"
	prompt := "Reply with exactly " + answer + ". Do not use tools except any required memory startup."
	cmd := exec.CommandContext(ctx, binary, "--config", directory, "start", name, "--machine-id", j.machine,
		"--profile", string(j.profiles["codex"].Key), "--model", "gpt-6.2-sol", "--cwd", j.state, "--stdin", "--json")
	cmd.Stdin = strings.NewReader(prompt)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, runErr := cmd.Output()
	var receipt struct {
		OK     bool `json:"ok"`
		Result struct {
			Creation string               `json:"creation"`
			Prompt   string               `json:"prompt"`
			Target   string               `json:"target"`
			Failure  *fleetclient.Failure `json:"failure"`
		} `json:"result"`
		Error *fleetclient.Failure `json:"error"`
	}
	if err := json.Unmarshal(stdout, &receipt); err != nil || !receipt.OK || receipt.Result.Creation != "created" {
		t.Fatalf("start did not report an exact created target: %.1500s %.300s (%v, %v)", stdout, stderr.Bytes(), runErr, err)
	}
	ref, err := fleetclient.DecodeReference(receipt.Result.Target)
	if err != nil || ref.Machine != j.machine {
		t.Fatalf("start did not identify this fixture's session: %+v (%v)", ref, err)
	}
	target := api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}
	var users, replies []api.ReviewBlock
	ready := j.awaitPage(ctx, target, func(page api.ReviewPage) bool {
		users, replies = nil, nil
		for _, block := range page.Blocks {
			if block.Source.ItemKind == "userMessage" || block.Source.ItemKind == "user" {
				users = append(users, block)
			}
			if liveAssistant(block) && strings.TrimSuffix(strings.TrimSpace(block.VisibleText), ".") == answer {
				replies = append(replies, block)
			}
		}
		return liveReady(page) && (receipt.Result.Prompt != "written" || len(replies) != 0)
	})
	if runErr != nil || receipt.Result.Prompt != "written" || receipt.Result.Failure != nil {
		failure := receipt.Result.Failure
		if failure == nil {
			failure = receipt.Error
		}
		code, dispatch := "", ""
		if failure != nil {
			code, dispatch = failure.Code, failure.Dispatch
		}
		t.Fatalf("created=%s prompt=%s code=%s dispatch=%s worker=%s native_user_items=%d (%v)",
			receipt.Result.Creation, receipt.Result.Prompt, code, dispatch, ready.Activity, len(users), runErr)
	}
	if len(users) != 1 || len(replies) != 1 || users[0].VisibleText != prompt || users[0].Source.Item == "" ||
		users[0].Source.Turn == "" || users[0].Source.Turn != replies[0].Source.Turn {
		t.Fatalf("expected one exact stdin user item and its finished reply, got %d user items and %d matching replies", len(users), len(replies))
	}
	t.Logf("actual start --stdin wrote exactly one native %s item after delayed worker readiness: child=%s/%s thread=%s root=%s item=%s reply=%s prompt sha256=%x",
		ready.Model, ref.TmuxID, ref.PaneID, ready.Conversation.Thread, users[0].Source.Turn, users[0].Source.Item, replies[0].Source.Item, sha256.Sum256([]byte(prompt)))
}

func TestPassagesGatewayLive(t *testing.T) {
	j := newPassageJourney(t)
	ctx, cancel := context.WithTimeout(context.Background(), 130*time.Second)
	defer cancel()
	target := j.create(ctx, "gpt-6.2-sol", "codex")
	initial := j.awaitPage(ctx, target, liveReady)
	if os.Getenv("SKID_PASSAGE_GATEWAY_SCOPE") == "capacity" {
		// Only the provider request triggered by the revised short question uses
		// real model quota. The parent supplies routing identity without a turn.
		const text = "synthetic capacity reply"
		source := api.ReviewSource{Kind: "item", Provider: initial.Conversation.Provider, Account: initial.Conversation.Account,
			Thread: initial.Conversation.Thread, Projection: 1, Turn: "fixture-turn", Item: "fixture-reply", ItemKind: "agentMessage", Cutoff: "fixture-reply"}
		part := api.ReviewAnchor{Source: source, Text: text, EndByte: len(text), PrefixDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
		j.capacityRefusal(ctx, initial, api.ReviewCitation{ID: liveID(), Route: initial.Session, Text: text, Parts: []api.ReviewAnchor{part}})
		return
	}
	const phrase = "skid café-ship twin"
	for turn := range 2 {
		prompt := fmt.Sprintf("Reply with exactly this single line, no decoration: %s. This is test %d; omit the test number. Do not use tools except any required memory startup.", phrase, turn)
		draft := j.edit(ctx, target, initial, liveID(), 0, 0, len([]rune(prompt)), liveText(prompt))
		j.deliver(ctx, initial, draft.Editor.Revision, "main", "direct")
		initial = j.awaitPage(ctx, target, func(p api.ReviewPage) bool {
			hits := 0
			for _, block := range p.Blocks {
				if liveAssistant(block) && strings.Contains(block.VisibleText, phrase) {
					hits++
				}
			}
			return liveReady(p) && hits == turn+1
		})
	}
	hits := []api.ReviewBlock{}
	for _, block := range initial.Blocks {
		if liveAssistant(block) && strings.Contains(block.VisibleText, phrase) {
			hits = append(hits, block)
		}
	}
	first, second := hits[0], hits[1]
	if first.Source.Item == second.Source.Item {
		t.Fatal("two finished replies share one item")
	}
	from := second.StartByte + strings.Index(second.VisibleText, phrase)
	selection := api.ReviewAnchor{Source: second.Source, Text: phrase, StartByte: from, EndByte: from + len(phrase)}
	sealed := j.seek(ctx, target, initial, api.ReviewSeek{Seal: true, Parts: []api.ReviewAnchor{selection}})
	if sealed.Citation == nil || len(sealed.Citation.Parts) != 1 || sealed.Citation.Text != phrase ||
		sealed.Citation.Parts[0].PrefixDigest == "" || sealed.Citation.Parts[0].Source.Item != second.Source.Item {
		t.Fatalf("wrong saved occurrence: %+v", sealed.Citation)
	}
	citation := *sealed.Citation
	jump := j.seek(ctx, target, initial, api.ReviewSeek{Parts: citation.Parts})
	if !slices.ContainsFunc(jump.Blocks, func(b api.ReviewBlock) bool { return b.Source.Item == second.Source.Item }) {
		t.Fatal("the original source is not in the jump window")
	}
	bad := citation.Parts[0]
	bad.PrefixDigest = strings.Repeat("0", 64)
	j.ok(ctx, http.MethodPost, "/v1/review-pages", api.ReviewPageRequest{Target: target, Kind: "conversation",
		Conversation: initial.Conversation, Seek: &api.ReviewSeek{Parts: []api.ReviewAnchor{bad}}}, nil, http.StatusGone)

	left := j.edit(ctx, target, initial, liveID(), 0, 0, 4, liveText("leftright"))
	initial.Editor = &left.Editor
	inputID := liveID()
	cited := j.edit(ctx, target, initial, inputID, 4, 4, 5, api.ReviewSegment{Citation: &citation})
	replay := j.edit(ctx, target, initial, inputID, 4, 4, 5, api.ReviewSegment{Citation: &citation})
	if replay.AppliedRevision != cited.AppliedRevision || cited.Caret != 5 || len(cited.Editor.Segments) != 3 {
		t.Fatalf("citation caret or retried edit changed: %+v %+v", cited, replay)
	}
	stale := api.ReviewEditorEdit{Target: *initial.Target, Epoch: initial.Epoch, Editor: left.Editor.ID,
		ExpectedRevision: left.Editor.Revision, Start: 4, End: 4, Caret: 5, Segments: []api.ReviewSegment{liveText("x")}}
	j.ok(ctx, http.MethodPut, editPath(target, liveID()), stale, nil, http.StatusConflict)
	if _, err := exec.Command("tmux", "send-keys", "-t", target.PaneID, "Enter").CombinedOutput(); err != nil {
		t.Fatal(err)
	}
	var accepted api.ReviewReceipt
	select {
	case accepted = <-j.tty:
	case <-ctx.Done():
		t.Fatal("the gateway did not receive a scoped TTY callback")
	}
	if accepted.State != "accepted" || accepted.ActionID == "" || accepted.ActualRoot == "" {
		t.Fatalf("unexpected tty receipt: %+v", accepted)
	}
	view := j.awaitPage(ctx, target, func(p api.ReviewPage) bool {
		return liveReady(p) && slices.ContainsFunc(p.Blocks, func(b api.ReviewBlock) bool {
			return b.Source.Turn == accepted.ActualRoot && strings.Contains(b.VisibleText, "\n> "+phrase+"\n")
		})
	})
	j.restartGateway()
	var frozen api.ReviewDelivery
	j.ok(ctx, http.MethodGet, "/v1/reviews/"+view.Session.Handle()+"/deliveries/"+accepted.ActionID, nil, &frozen, http.StatusOK)
	if frozen.Receipt == nil || frozen.Receipt.AcceptedItem == "" || frozen.Input.Payload != "left\n[1]\n> "+phrase+"\nright" ||
		len(frozen.Citations) != 1 || frozen.Citations[0].ID != citation.ID {
		t.Fatalf("home action did not retain the exact TTY segments and binding: %+v", frozen)
	}
	var response api.ReviewBindingResponse
	j.ok(ctx, http.MethodPost, "/v1/review-bindings", api.ReviewBindingQuery{Provider: view.Conversation.Provider, Account: view.Conversation.Account,
		Thread: view.Conversation.Thread, Items: []api.ReviewBindingItem{{Turn: accepted.ActualRoot, Item: frozen.Receipt.AcceptedItem}}}, &response, http.StatusOK)
	bindings := response.Bindings
	if len(bindings) != 1 || bindings[0].ActionID != accepted.ActionID || len(bindings[0].Markers) != 1 ||
		bindings[0].Markers[0] != 5 || bindings[0].Citations[0].Parts[0].Source.Item != second.Source.Item {
		t.Fatalf("sent link not exact after gateway recreation: %+v", bindings)
	}
	t.Logf("sealed second %s distinct from %s prefix sha256=%s; tty action %s -> %s; gateway reopened the durable binding", second.Source.Item, first.Source.Item, citation.Parts[0].PrefixDigest, accepted.ActionID, frozen.Receipt.AcceptedItem)
	view = j.restartWorker(ctx, target, view, "codex", "gpt-6.2-sol")
	j.seek(ctx, target, view, api.ReviewSeek{Parts: citation.Parts})
	view = j.desktop(ctx, view, phrase, second.Source.Item)
	view = j.independentNote(ctx, target, view, first, citation)
	if os.Getenv("SKID_PASSAGE_GATEWAY_SCOPE") == "desktop" {
		return
	}
	child := j.crossProvider(ctx, view, citation, "claude", "sonnet", true)
	childTarget := api.Target{TmuxID: child.Session.TmuxID, IdentityToken: child.Session.IdentityToken, PaneID: child.Target.PaneID}
	var selected *api.ReviewCitation
	for _, b := range child.Blocks {
		if liveAssistant(b) && strings.Contains(b.VisibleText, "ASIDE-OBSERVED") {
			start := b.StartByte + strings.Index(b.VisibleText, "ASIDE-OBSERVED")
			part := api.ReviewAnchor{Source: b.Source, Text: "ASIDE-OBSERVED", StartByte: start, EndByte: start + len("ASIDE-OBSERVED")}
			selected = j.seek(ctx, childTarget, child, api.ReviewSeek{Seal: true, Parts: []api.ReviewAnchor{part}}).Citation
			break
		}
	}
	if selected == nil {
		t.Fatal("Claude reply was not independently sealable")
	}
	j.crossProvider(ctx, child, *selected, "codex", "gpt-6.2-sol", false)
}

func (j *passageJourney) capacityRefusal(ctx context.Context, source api.ReviewPage, citation api.ReviewCitation) {
	j.t.Helper()
	profile := j.profiles["claude"]
	account, err := agentruntime.AccountScope(profile)
	if err != nil {
		j.t.Fatal(err)
	}
	cwd := filepath.Join(j.state, "portable-claude-capacity")
	if err := os.Mkdir(cwd, 0700); err != nil {
		j.t.Fatal(err)
	}
	setup := api.ReviewAsideSetup{Machine: j.machine, Profile: string(profile.Key), Provider: profile.Provider.String(),
		Account: account, Model: "haiku", CWD: cwd, Supervisor: source.Session}
	question := []api.ReviewSegment{{Citation: &citation}, liveText("Reply only CAPACITY-SHORT-OBSERVED.")}
	endpoint := citation.Parts[0].Source
	first := endpoint
	first.Item, first.ItemKind = "synthetic-capacity-tool", "commandExecution"
	request := api.ReviewContextPrepare{Source: source.Session, Destination: setup, Question: question,
		Range: &api.ReviewContextRange{Target: *source.Target, Candidates: []api.ReviewSource{endpoint}}}
	// Supply only synthetic projected history at the source writer seam. All
	// preview, paging, staging, child admission and provider input are real.
	random := make([]byte, 125000)
	rand.NewChaCha8(sha256.Sum256([]byte("skid synthetic capacity fixture"))).Read(random)
	history := "> [commandExecution]\n> " + base64.StdEncoding.EncodeToString(random) + "\n> [agentMessage]\n> " + citation.Text + "\n"
	firstAside, firstAction := liveID(), liveID()
	j.cleanSession("ask-" + firstAside)
	manifest, err := review.New(j.state, j.machine).PrepareContext(ctx, firstAction, request, func(dst io.Writer) (api.ReviewContextBounds, error) {
		_, err := io.WriteString(dst, history)
		return api.ReviewContextBounds{First: first, Last: endpoint}, err
	})
	if err != nil || manifest.Length < 128<<10 {
		j.t.Fatalf("capacity fixture preparation: %d bytes (%v)", manifest.Length, err)
	}
	var preview bytes.Buffer
	for offset := 0; offset < manifest.Length; {
		page, err := j.client.ReadAsideContext(ctx, manifest, offset)
		if err != nil {
			j.t.Fatal(err)
		}
		offset += len(page.Data)
		preview.Write(page.Data)
	}
	if manifest.SHA256 != fmt.Sprintf("%x", sha256.Sum256(preview.Bytes())) || !bytes.Contains(preview.Bytes(), []byte(history)) {
		j.t.Fatal("capacity fixture changed through preview paging")
	}
	j.lock.Lock()
	j.lostMethod, j.lostPath = http.MethodPut, "/v1/review-asides/"+firstAside+"/input/"+firstAction
	beforeLoss := j.lostCount
	j.lock.Unlock()
	if _, err := j.client.OpenPreparedAside(ctx, manifest, firstAside); err == nil {
		j.t.Fatal("first of the prepared context's staging acknowledgements should be lost")
	}
	j.lock.Lock()
	lost, status := j.lostCount, j.lostStatus
	j.lock.Unlock()
	if lost != beforeLoss+1 || status != http.StatusOK {
		j.t.Fatalf("large input failed before the planned staging interruption: status %d", status)
	}
	j.ok(ctx, http.MethodGet, "/v1/review-asides/"+firstAside, nil, nil, http.StatusNotFound)
	parent := source.Session
	turn, err := j.client.ResumeAside(ctx, parent.Machine, parent.Handle(), firstAside, firstAction, manifest.SHA256)
	if err != nil || turn.Child == nil || turn.Receipt == nil || turn.Receipt.State != "accepted" {
		j.t.Fatalf("Haiku did not admit the exact recovered first input: %+v (%v)", turn.Receipt, err)
	}
	oldChild := *turn.Child
	for turn.Result == nil && ctx.Err() == nil {
		turn, err = j.client.ReadAside(ctx, parent.Machine, parent.Handle(), firstAside, firstAction)
		if err != nil {
			j.t.Fatal(err)
		}
		if turn.Result == nil {
			time.Sleep(240 * time.Millisecond)
		}
	}
	if turn.Result == nil || turn.Result.State != api.JobFailed || turn.Result.Reason != "capacity_refused" ||
		turn.Receipt == nil || turn.Result.ActualRoot != turn.Receipt.ActualRoot {
		j.t.Fatalf("expected the original accepted root's structured capacity refusal: %+v", turn.Result)
	}
	firstResult := *turn.Result
	var arrived struct {
		ActionID string `json:"actionId"`
		Length   int    `json:"length"`
		SHA256   string `json:"sha256"`
	}
	witness, err := os.ReadFile(filepath.Join(j.state, "fixture-capacity-receipt.json"))
	if err != nil || json.Unmarshal(witness, &arrived) != nil || arrived.ActionID != firstAction ||
		arrived.SHA256 != manifest.SHA256 || arrived.Length != manifest.Length {
		j.t.Fatalf("structured refusal fixture received different bytes or action: %+v (%v)", arrived, err)
	}
	for attempt := 0; ; attempt++ {
		pane, err := exec.CommandContext(ctx, "tmux", "capture-pane", "-p", "-t", oldChild.PaneID).Output()
		if err == nil && bytes.Contains(pane, []byte("model refused the input")) {
			break
		}
		if attempt == 10 || ctx.Err() != nil {
			j.t.Fatalf("the refused child did not display its capacity outcome: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	j.t.Logf("fixture SDK result in real %s worker recorded staged-page recovery and capacity refusal: %d bytes sha256=%s action=%s root=%s child=%s",
		turn.LaunchReceipt.EffectiveModel, manifest.Length, manifest.SHA256, firstAction, firstResult.ActualRoot, oldChild.TmuxID)

	request.Range = nil
	newAside, newAction := liveID(), liveID()
	j.cleanSession("ask-" + newAside)
	shortened, err := j.client.PrepareAsideContext(ctx, request, newAction)
	if err != nil {
		j.t.Fatal(err)
	}
	shortPreview, err := j.client.ReadAsideContext(ctx, shortened, 0)
	if err != nil || shortened.Bounds != nil || len(shortPreview.Data) != shortened.Length ||
		shortened.SHA256 != fmt.Sprintf("%x", sha256.Sum256(shortPreview.Data)) ||
		bytes.Contains(shortPreview.Data, []byte("commandExecution")) {
		j.t.Fatalf("the revised question did not omit the rejected history: %v", err)
	}
	opened, err := j.client.OpenPreparedAside(ctx, shortened, newAside)
	if err != nil || opened.Child == nil || *opened.Child == oldChild || opened.Receipt == nil || opened.Receipt.State != "accepted" {
		j.t.Fatalf("revised question did not open a fresh child: %+v (%v)", opened.Receipt, err)
	}
	answer := j.awaitPage(ctx, *opened.Child, func(p api.ReviewPage) bool {
		return liveReady(p) && slices.ContainsFunc(p.Blocks, func(b api.ReviewBlock) bool {
			return liveAssistant(b) && strings.Contains(b.VisibleText, "CAPACITY-SHORT-OBSERVED")
		})
	})
	inputs := 0
	for _, block := range answer.Blocks {
		if block.Source.ItemKind == "user" || block.Source.ItemKind == "userMessage" {
			inputs++
			if block.VisibleText != string(shortPreview.Data) {
				j.t.Fatal("revised native input changed from preview")
			}
		}
	}
	if inputs != 1 {
		j.t.Fatalf("revised child recorded %d provider inputs", inputs)
	}
	j.restartGateway()
	original, err := j.client.ReadAside(ctx, parent.Machine, parent.Handle(), firstAside, firstAction)
	if err != nil || original.Child == nil || *original.Child != oldChild || original.Result == nil || *original.Result != firstResult {
		j.t.Fatalf("previous child and refusal must stay inspectable after reopen: %v", err)
	}
	var branch api.BranchNode
	j.ok(ctx, http.MethodPost, "/v1/sessions/"+parent.TmuxID+"/branch", api.BranchRequest{Protocol: api.BranchProtocol,
		Action: "inspect", IdentityToken: parent.IdentityToken}, &branch, http.StatusOK)
	for _, ref := range []api.Target{oldChild, *opened.Child} {
		if !slices.ContainsFunc(branch.Children, func(edge api.BranchRegistration) bool {
			return edge.Child.Machine == j.machine && edge.Child.TmuxID == ref.TmuxID && edge.Child.IdentityToken == ref.IdentityToken
		}) {
			j.t.Fatalf("parent lost a child: %s", ref.TmuxID)
		}
		var child api.BranchNode
		j.ok(ctx, http.MethodPost, "/v1/sessions/"+ref.TmuxID+"/branch", api.BranchRequest{Protocol: api.BranchProtocol,
			Action: "inspect", IdentityToken: ref.IdentityToken}, &child, http.StatusOK)
		if child.Relationship.Parent == nil || *child.Relationship.Parent != parent {
			j.t.Fatalf("child %s lost its original parent", ref.TmuxID)
		}
	}
	j.t.Logf("same parent %s retained refused child %s and distinct shortened child %s; %d exact bytes sha256=%s admitted once, action=%s",
		parent.TmuxID, oldChild.TmuxID, opened.Child.TmuxID, shortened.Length, shortened.SHA256, newAction)
}

func (j *passageJourney) independentNote(ctx context.Context, target api.Target, page api.ReviewPage, first api.ReviewBlock, second api.ReviewCitation) api.ReviewPage {
	j.t.Helper()
	from := first.StartByte + strings.Index(first.VisibleText, second.Text)
	part := api.ReviewAnchor{Source: first.Source, Text: second.Text, StartByte: from, EndByte: from + len(second.Text)}
	sealed := j.seek(ctx, target, page, api.ReviewSeek{Seal: true, Parts: []api.ReviewAnchor{part}}).Citation
	if sealed == nil || !reflect.DeepEqual(sealed.Parts[0].Source, first.Source) || sealed.ID == second.ID {
		j.t.Fatal("note's first citation did not resolve to the independent source")
	}
	note := j.deliver(ctx, page, 0, "note", "direct",
		liveText("literal [1] is text"), api.ReviewSegment{Citation: sealed}, liveText("First comment."),
		api.ReviewSegment{Citation: &second}, liveText("Second comment. Reply only SKID-NOTE-ONLY."))
	out := j.awaitPage(ctx, target, func(p api.ReviewPage) bool {
		return liveReady(p) && slices.ContainsFunc(p.Blocks, func(b api.ReviewBlock) bool {
			return b.Source.Turn == note.Receipt.ActualRoot && liveAssistant(b) && strings.Contains(b.VisibleText, "SKID-NOTE-ONLY")
		})
	})
	if !reflect.DeepEqual(page.Editor, out.Editor) {
		j.t.Fatalf("note modified the shared draft from revision %d to %d", page.Editor.Revision, out.Editor.Revision)
	}
	var confirmed api.ReviewDelivery
	j.ok(ctx, http.MethodGet, "/v1/reviews/"+out.Session.Handle()+"/deliveries/"+note.Receipt.ActionID, nil, &confirmed, http.StatusOK)
	if confirmed.Receipt == nil || confirmed.Receipt.AcceptedItem == "" || len(confirmed.Citations) != 2 || len(confirmed.Markers) != 2 {
		j.t.Fatalf("note did not bind two markers to its own native item: %+v", confirmed)
	}
	payload := confirmed.Input.Payload
	firstMarker, secondMarker := confirmed.Markers[0], confirmed.Markers[1]
	if firstMarker != strings.Index(payload, "\n[1]")+1 || secondMarker != strings.Index(payload, "\n[2]")+1 ||
		confirmed.Citations[0].ID != sealed.ID || confirmed.Citations[1].ID != second.ID ||
		!slices.ContainsFunc(out.Blocks, func(b api.ReviewBlock) bool {
			return b.Source.Item == confirmed.Receipt.AcceptedItem && b.VisibleText == payload
		}) {
		j.t.Fatal("note markers, ordered excerpts, or exact native bytes differed")
	}
	j.t.Logf("private two-excerpt note action=%s item=%s persisted without changing shared draft revision %d",
		confirmed.Receipt.ActionID, confirmed.Receipt.AcceptedItem, out.Editor.Revision)
	return out
}

func (j *passageJourney) restartWorker(ctx context.Context, target api.Target, page api.ReviewPage, provider, model string) api.ReviewPage {
	j.t.Helper()
	text := "restored draft é"
	edit := j.edit(ctx, target, page, liveID(), 0, 0, 16, liveText(text))
	row, err := j.config.Sessions.ResolveTerminal(ctx, sessions.TerminalTarget{TmuxID: target.TmuxID, IdentityToken: target.IdentityToken, PaneID: target.PaneID})
	if err != nil || row.Agent == nil || int64(row.Agent.PID) != page.Target.Foreground.PID || row.Agent.WorkerSocket == "" ||
		!strings.HasPrefix(row.Agent.WorkerSocket, j.state+"/") {
		j.t.Fatalf("refusing to restart an unverified worker: %v", err)
	}
	key, err := managedworker.InputKeyPath(j.state, row.Agent.WorkerSocket)
	if err != nil {
		j.t.Fatal(err)
	}
	tmux := func(args ...string) string {
		j.t.Helper()
		out, err := exec.CommandContext(ctx, "tmux", args...).CombinedOutput()
		if err != nil {
			j.t.Fatalf("fixture tmux %s: %s (%v)", args[0], out, err)
		}
		return strings.TrimSpace(string(out))
	}
	tmux("set-option", "-p", "-t", target.PaneID, "remain-on-exit", "on")
	if err := syscall.Kill(int(row.Agent.PID), syscall.SIGTERM); err != nil {
		j.t.Fatal(err)
	}
	for {
		if _, err := os.Stat(row.Agent.WorkerSocket); os.IsNotExist(err) {
			break
		}
		select {
		case <-ctx.Done():
			j.t.Fatal("worker failed to shut down")
		case <-time.After(170 * time.Millisecond):
		}
	}
	command := fmt.Sprintf("exec env SKID_MANAGED_INPUT_KEY_FILE=%q SKID_MANAGED_SOCKET=%q SKID_MANAGED_RESULTS=%q %q --model %q",
		key, row.Agent.WorkerSocket, managedworker.ResultDirectory(j.state), j.profiles[provider].Command, model)
	tmux("respawn-pane", "-k", "-t", target.PaneID, "-c", j.state, command)
	reopened := j.awaitPage(ctx, target, liveReady)
	if reopened.Epoch == page.Epoch || *reopened.Conversation != *page.Conversation ||
		reopened.Editor.ID != edit.Editor.ID || reopened.Editor.Revision != edit.Editor.Revision ||
		len(reopened.Editor.Segments) != 1 || reopened.Editor.Segments[0].Text == nil || *reopened.Editor.Segments[0].Text != text {
		j.t.Fatalf("worker did not recover identity, draft, and new epoch: %+v", reopened.Editor)
	}
	j.t.Logf("real %s worker restarted with same thread %s, draft revision %d, and fresh epoch", provider, reopened.Conversation.Thread, reopened.Editor.Revision)
	return reopened
}

func (j *passageJourney) crossProvider(ctx context.Context, source api.ReviewPage, citation api.ReviewCitation, provider, model string, includeHistory bool) api.ReviewPage {
	j.t.Helper()
	destination := j.profiles[provider]
	scope, err := agentruntime.AccountScope(destination)
	if err != nil {
		j.t.Fatal(err)
	}
	cwd := filepath.Join(j.state, "portable-"+provider)
	if err := os.MkdirAll(cwd, 0700); err != nil {
		j.t.Fatal(err)
	}
	question := api.ReviewContextPrepare{
		Source: source.Session,
		Destination: api.ReviewAsideSetup{Machine: j.machine, Profile: string(destination.Key), Provider: destination.Provider.String(), Account: scope,
			Model: model, CWD: cwd, Supervisor: source.Session},
		Question: []api.ReviewSegment{{Citation: &citation}, liveText("Say only ASIDE-OBSERVED.")},
	}
	if includeHistory {
		question.Range = &api.ReviewContextRange{Target: *source.Target, Candidates: []api.ReviewSource{citation.Parts[0].Source}}
	}
	action, aside := liveID(), liveID()
	j.cleanSession("ask-" + aside)
	manifest, err := j.client.PrepareAsideContext(ctx, question, action)
	if err != nil {
		j.t.Fatal(err)
	}
	var preview []byte
	for offset := 0; offset < manifest.Length; {
		page, err := j.client.ReadAsideContext(ctx, manifest, offset)
		if err != nil {
			j.t.Fatal(err)
		}
		preview = append(preview, page.Data...)
		offset += len(page.Data)
	}
	if manifest.SHA256 != fmt.Sprintf("%x", sha256.Sum256(preview)) ||
		!bytes.Contains(preview, []byte(citation.Text)) || bytes.Contains(preview, []byte("\n> left\n")) ||
		includeHistory && (manifest.Bounds == nil || manifest.Bounds.Last.Item != citation.Parts[0].Source.Item) ||
		!includeHistory && (manifest.Bounds != nil || bytes.Contains(preview, []byte("\nearlier conversation\n")) ||
			bytes.Contains(preview, []byte("café-ship twin"))) {
		j.t.Fatalf("preview bytes or endpoint wrong: %+v", manifest)
	}
	// Copy only the intentional fixture transcript across provider accounts.
	// If the native agent performed onboarding or an unexpected tool call,
	// reject its exported block before allowing any destination input.
	for line := range strings.SplitSeq(string(preview), "\n") {
		if strings.HasPrefix(line, "> [") && line != "> [userMessage]" && line != "> [agentMessage]" && line != "> [user]" && line != "> [assistant]" {
			j.t.Fatal("unexpected projected block in the fixture preview")
		}
	}
	lostPath, lostBoundary := "/v1/review-input/"+action, "first input"
	if !includeHistory {
		lostPath, lostBoundary = "/v1/review-asides/"+aside, "launch"
	}
	j.lock.Lock()
	j.lostPath, j.lostMethod = lostPath, http.MethodPut
	beforeLoss := j.lostCount
	j.lock.Unlock()
	opened, err := j.client.OpenPreparedAside(ctx, manifest, aside)
	if err == nil {
		j.t.Fatalf("the %s acknowledgement was not lost: %+v", lostBoundary, opened.Receipt)
	}
	j.lock.Lock()
	lost := j.lostCount
	j.lock.Unlock()
	if lost != beforeLoss+1 {
		j.t.Fatalf("client failed before the planned acknowledgement loss: %v", err)
	}
	j.restartGateway()
	recovered, err := j.client.ResumeAside(ctx, source.Session.Machine, source.Session.Handle(), aside, action, manifest.SHA256)
	if err != nil || recovered.Child == nil || recovered.Receipt == nil || recovered.Receipt.State != "accepted" ||
		recovered.LaunchReceipt == nil || recovered.LaunchReceipt.EffectiveModel == "" {
		j.t.Fatalf("could not recover exact launched child and input: %+v %v", recovered, err)
	}
	page := j.awaitPage(ctx, *recovered.Child, func(p api.ReviewPage) bool {
		if !liveReady(p) {
			return false
		}
		if slices.ContainsFunc(p.Blocks, func(b api.ReviewBlock) bool {
			return liveAssistant(b) && strings.Contains(b.VisibleText, "ASIDE-OBSERVED")
		}) {
			return true
		}
		var result api.ReviewAsidePage
		status, _ := j.request(ctx, http.MethodGet, "/v1/review-input/"+action+"/result?offset=0", nil, &result)
		if status == http.StatusOK && result.Result().State != api.JobAnswered {
			j.t.Fatalf("provider child could not answer: %s (%s)", result.Result().State, result.Result().Reason)
		}
		return false
	})
	matches := 0
	acceptedItem := ""
	for _, b := range page.Blocks {
		if b.Source.ItemKind == "userMessage" || b.Source.ItemKind == "user" {
			matches++
			acceptedItem = b.Source.Item
			if b.VisibleText != string(preview) {
				j.t.Fatalf("recorded provider input differs from preview: got %d bytes, want %d", len(b.VisibleText), len(preview))
			}
		}
	}
	if matches != 1 || page.Conversation.Account != scope || page.Conversation.Provider != destination.Provider.String() ||
		page.Model != recovered.LaunchReceipt.EffectiveModel {
		j.t.Fatalf("provider was called %d times on %+v", matches, page.Conversation)
	}
	var receipt api.ReviewReceipt
	j.ok(ctx, http.MethodGet, "/v1/review-input/"+action, nil, &receipt, http.StatusOK)
	if receipt.AcceptedItem == "" || receipt.AcceptedItem != acceptedItem {
		j.t.Fatalf("child receipt is not bound to the one observed provider input: %+v", receipt)
	}
	query := api.ReviewBindingQuery{Provider: page.Conversation.Provider, Account: page.Conversation.Account,
		Thread: page.Conversation.Thread, Items: []api.ReviewBindingItem{{Turn: receipt.ActualRoot, Item: receipt.AcceptedItem}}}
	var route api.ReviewBindingResponse
	j.ok(ctx, http.MethodPost, "/v1/review-bindings", query, &route, http.StatusOK)
	bindings, err := j.client.ReviewBindings(ctx, page.Session.Machine, query)
	if err != nil || len(bindings) != 1 || bindings[0].ActionID != action || len(bindings[0].Citations) != 1 || bindings[0].Citations[0].ID != citation.ID ||
		len(bindings[0].Markers) != 1 || bindings[0].Markers[0] != bytes.Index(preview, []byte("\n[1]"))+1 {
		j.t.Fatalf("child marker missing after shipped receipt reconciliation: %+v, raw links=%d/routes=%d, err=%v",
			bindings, len(route.Bindings), len(route.Asides), err)
	}
	j.t.Logf("sent marker restored through fleetclient: item=%s markerByte=%d lateHomeRoute=%t", receipt.AcceptedItem, bindings[0].Markers[0], len(route.Asides) != 0)
	j.t.Logf("history=%t cross-provider child %s model %s consumed %d preview bytes sha256=%s once after lost %s ack action=%s item=%s", includeHistory,
		recovered.Child.TmuxID, recovered.LaunchReceipt.EffectiveModel, manifest.Length, manifest.SHA256, lostBoundary, action, receipt.AcceptedItem)
	return page
}

func (j *passageJourney) viewerBinary(ctx context.Context) (binary, directory string) {
	j.t.Helper()
	directory = filepath.Join(j.state, "viewer")
	if err := os.Mkdir(directory, 0700); err != nil {
		j.t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]any{
		"machine": "mh-ffffffffffffffffffffffffffffffff", "name": "fixture-viewer",
		"fleet": map[string]any{"bearer": j.bearer, "state": map[string]any{
			"hub": j.machine, "machines": []map[string]string{
				{"machine": j.machine, "name": "passage-rehearsal", "origin": j.server.URL},
			},
		}},
	})
	if err != nil {
		j.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "fleet.json"), encoded, 0600); err != nil {
		j.t.Fatal(err)
	}
	binary = filepath.Join(directory, "skid")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		j.t.Fatalf("fixture skid build: %s (%v)", out, err)
	}
	return binary, directory
}

// Exercise the shipped enter command and raw SGR mouse events in a separate
// viewer tmux. This qualifies the software path, not a physical trackpad.
func (j *passageJourney) desktop(ctx context.Context, page api.ReviewPage, phrase, sourceItem string) api.ReviewPage {
	j.t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	binary, desktopState := j.viewerBinary(ctx)
	socket := filepath.Join(desktopState, "viewer.sock")
	j.t.Cleanup(func() {
		if err := exec.Command("tmux", "-S", socket, "list-sessions").Run(); err == nil {
			if out, err := exec.Command("tmux", "-S", socket, "kill-server").CombinedOutput(); err != nil {
				j.t.Errorf("viewer teardown: %s (%v)", out, err)
			}
		}
	})
	tmux := func(args ...string) string {
		j.t.Helper()
		key := []string{"-S", socket, "-f", "/dev/null"}
		out, err := exec.CommandContext(ctx, "tmux", append(key, args...)...).CombinedOutput()
		if err != nil {
			j.t.Fatalf("viewer tmux %s: %s (%v)", args[0], out, err)
		}
		return string(out)
	}
	ref := fleetclient.Reference{Machine: j.machine, TmuxID: page.Session.TmuxID, PaneID: page.Target.PaneID, IdentityToken: page.Session.IdentityToken}
	size := func() string {
		j.t.Helper()
		out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", ref.PaneID, "#{pane_width}x#{pane_height}").Output()
		if err != nil {
			j.t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	beforeSize := size()
	command := fmt.Sprintf("exec %q --config %q enter --ref %q", binary, desktopState, ref.Encode())
	tmux("new-session", "-d", "-s", "viewer", "-x", "178", "-y", "62", command)
	target := "viewer:0.0"
	awaitText := func(predicate func(string) bool) string {
		j.t.Helper()
		var last string
		for ctx.Err() == nil {
			last = tmux("capture-pane", "-p", "-t", target)
			if predicate(last) {
				return last
			}
			time.Sleep(100 * time.Millisecond)
		}
		j.t.Fatalf("desktop viewer did not paint expected state: %.800s", last)
		return ""
	}
	paint := awaitText(func(s string) bool { return strings.Contains(s, phrase) && strings.Contains(s, "restored draft") })
	ordinal, known := 0, false
	for _, block := range page.Blocks {
		for line := range strings.SplitSeq(block.VisibleText, "\n") {
			if strings.TrimSuffix(strings.TrimSpace(line), ".") == phrase {
				ordinal++
				if block.Source.Item == sourceItem {
					known = true
					break
				}
			}
		}
		if known {
			break
		}
	}
	if !known {
		j.t.Fatal("the fixture's original item is outside its gateway's latest page")
	}
	sourcePosition := func(paint string) (int, int) {
		j.t.Helper()
		seen := 0
		for i, line := range strings.Split(paint, "\n") {
			if strings.TrimSuffix(strings.TrimSpace(line), ".") == phrase {
				seen++
				if seen == ordinal {
					return strings.Index(line, phrase) + 1, i + 1
				}
			}
		}
		j.t.Fatalf("no standalone reply at gateway ordinal %d: %.1800s", ordinal, paint)
		return 0, 0
	}
	x, y := sourcePosition(paint)
	raw := func(sequence string) {
		args := []string{"send-keys", "-t", target, "-H"}
		for _, b := range []byte(sequence) {
			args = append(args, hex.EncodeToString([]byte{b}))
		}
		tmux(args...)
	}
	drag := func(mod int) {
		from, to := x, x+len([]rune(phrase))
		raw(fmt.Sprintf("\x1b[<%d;%d;%dM\x1b[<%d;%d;%dM\x1b[<%d;%d;%dm", mod, from, y, mod+32, to, y, mod, to, y))
	}
	drag(0)
	awaitText(func(s string) bool { return strings.Contains(s, "copy") && !strings.Contains(s, "q quote") })
	raw("Z")
	current := j.awaitPage(ctx, api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}, func(p api.ReviewPage) bool {
		return len(p.Editor.Segments) == 1 && p.Editor.Segments[0].Text != nil && strings.Contains(*p.Editor.Segments[0].Text, "Z")
	})
	paint = awaitText(func(s string) bool { return strings.Contains(s, "Z") && strings.Contains(s, phrase) })
	x, y = sourcePosition(paint)
	drag(8)
	awaitText(func(s string) bool {
		return strings.Contains(s, "q quote") && strings.Contains(s, "j jump")
	})
	raw("q")
	next := j.awaitPage(ctx, api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}, func(p api.ReviewPage) bool {
		return p.Editor.Revision > current.Editor.Revision && slices.ContainsFunc(p.Editor.Segments, func(seg api.ReviewSegment) bool {
			return seg.Citation != nil && seg.Citation.Text == phrase && len(seg.Citation.Parts) == 1 && seg.Citation.Parts[0].Source.Item == sourceItem
		})
	})
	if size() != beforeSize {
		j.t.Fatal("desktop viewer resized the provider terminal")
	}
	j.t.Logf("desktop enter raw SGR copy preserved typing, option-drag quoted exact item %s at editor revision %d, provider terminal stayed %s", sourceItem, next.Editor.Revision, beforeSize)
	return next
}
