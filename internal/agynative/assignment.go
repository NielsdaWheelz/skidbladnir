package agynative

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// CheckAssignmentReader returns the resolved reader and the exact stock digest
// it qualified for this home. An empty result grants no assignment capability.
func CheckAssignmentReader(ctx context.Context, home string) (string, string) {
	reader, err := exec.LookPath("provider-runtime-agy-assignment")
	if err != nil || !filepath.IsAbs(reader) || !filepath.IsAbs(home) {
		return "", ""
	}
	reader, err = filepath.EvalSymlinks(reader)
	if err != nil {
		return "", ""
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(check, reader, "--check-assignment-home", home).Output()
	digest, terminated := strings.CutSuffix(string(output), "\n")
	if err != nil || !terminated || !api.ValidSHA256(digest) {
		return "", ""
	}
	return reader, digest
}

// AssignmentEvent is one lifecycle callback, bound to the stock process and
// pane that proved to be its origin. It keeps digests, never prompt text.
type AssignmentEvent struct {
	At                  time.Time             `json:"at"`
	Pane                string                `json:"pane"`
	PID                 process.PID           `json:"pid"`
	Start               process.StartIdentity `json:"start"`
	Home                string                `json:"home"`
	Event               string                `json:"event"`
	Conversation        string                `json:"conversation"`
	Account             string                `json:"account,omitempty"`
	Tool                string                `json:"tool,omitempty"`
	FullyIdle           *bool                 `json:"fullyIdle,omitempty"`
	TerminationReason   string                `json:"terminationReason,omitempty"`
	Invocation          *int                  `json:"invocationNum,omitempty"`
	InitialSteps        *int                  `json:"initialNumSteps,omitempty"`
	InvocationDecision  string                `json:"invocationDecision,omitempty"`
	LastUserInputSHA256 string                `json:"lastUserInputSha256,omitempty"`
}

func assignmentLog(input string) (string, error) {
	state, err := appdir.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "agy", "assignments", input+".jsonl"), nil
}

// InvocationPermit binds every native model invocation to the process and
// account that were observed before Skid staged the first brief for delivery.
type InvocationPermit struct {
	InputID, Pane, Home, Account, Conversation, BriefSHA256 string
	PID                                                     process.PID
	Start                                                   process.StartIdentity
}

func AllowInvocation(p InvocationPermit) error {
	path, err := assignmentLog(p.InputID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path+".permit", data)
}

// CloseInvocation closes the native model gate for this one assignment.
func CloseInvocation(input string) error {
	path, err := assignmentLog(input)
	if err != nil {
		return err
	}
	if err = os.Remove(path + ".permit"); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Called under the native journal lock. The first admitted invocation consumes
// the brief gate; later user input may steer that execution until its own Stop.
func invocationDecision(path, input string, e AssignmentEvent, events []AssignmentEvent) string {
	if e.Invocation == nil || *e.Invocation < 0 || e.InitialSteps == nil || *e.InitialSteps < 1 || e.LastUserInputSHA256 == "" {
		return "missing_evidence"
	}
	data, err := privatefile.Read(path+".permit", 8192)
	if err != nil {
		return "permit_absent"
	}
	var p InvocationPermit
	if json.Unmarshal(data, &p) != nil || p.InputID != input || e.Conversation != p.Conversation || e.Pane != p.Pane || e.Home != p.Home || e.PID != p.PID || e.Start != p.Start {
		return "origin_changed"
	}
	term, pane, ok := strings.Cut(e.Pane, "/")
	if !ok {
		return "origin_changed"
	}
	sample, ok := Read(term, pane, p.PID, p.Start)
	if !ok || sample.Status.ConversationID != p.Conversation || sample.Login == "" || api.BriefSHA256(strings.ToLower(sample.Login)) != p.Account {
		return "account_unverified"
	}
	first := true
	for _, old := range events {
		if old.Pane != e.Pane || old.Home != e.Home || old.PID != e.PID || old.Start != e.Start || old.Conversation != e.Conversation {
			continue
		}
		if old.Event == "Stop" {
			return "execution_closed"
		}
		if old.InvocationDecision == "first" {
			first = false
		}
	}
	if first {
		if *e.Invocation != 0 || *e.InitialSteps != 1 || e.LastUserInputSHA256 != p.BriefSHA256 {
			return "first_input_mismatch"
		}
		return "first"
	}
	return "continue"
}

// RecordAssignment appends one callback in native order and answers stock. A
// PreToolUse that cannot be recorded is denied: an unrecorded tool request would
// break the permission identity its dialog depends on.
func RecordAssignment(ctx context.Context, input string, stdin io.Reader, stdout io.Writer) error {
	at := time.Now().UTC()
	var hook struct {
		Event         string `json:"hookEventName"`
		Invocation    *int   `json:"invocationNum"`
		InitialSteps  *int   `json:"initialNumSteps"`
		Conversation  string `json:"conversationId"`
		FullyIdle     *bool  `json:"fullyIdle"`
		Termination   string `json:"terminationReason"`
		LastUserInput *string
		ToolCall      *struct{ ID string }
	}
	data, err := io.ReadAll(io.LimitReader(stdin, (1<<20)+1))
	if err == nil && len(data) > 1<<20 {
		err = errors.New("oversized native callback")
	}
	if err == nil {
		err = json.Unmarshal(data, &hook)
	}
	if err == nil && (!api.ValidUUID(input) || !api.ValidUUID(hook.Conversation)) {
		err = errors.New("invalid native callback")
	}
	if err == nil {
		err = appendAssignment(ctx, input, at, hook.Event, hook.Conversation, hook.ToolCall, hook.FullyIdle, hook.Termination, hook.LastUserInput, hook.Invocation, hook.InitialSteps)
	}
	if hook.Event == "PreToolUse" {
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, `{"decision":"allow"}`+"\n")
		return err
	}
	_, werr := io.WriteString(stdout, "{}\n")
	return errors.Join(err, werr)
}

func appendAssignment(ctx context.Context, input string, at time.Time, event, conversation string, tool *struct{ ID string }, idle *bool, termination string, last *string, invocation, steps *int) error {
	switch event {
	case "SessionStart", "PreToolUse", "PostToolUse", "Stop", "PreInvocation":
	default:
		return errors.New("unsupported native callback")
	}
	if (event == "PreToolUse" || event == "PostToolUse") && (tool == nil || tool.ID == "") {
		return errors.New("tool callback without its id")
	}
	f, ok, err := callbackForeground(ctx)
	if err != nil || !ok {
		return errors.Join(err, errors.New("callback origin unproven"))
	}
	e := AssignmentEvent{At: at, Pane: f.pane, PID: f.actor.PID, Start: f.actor.StartIdentity, Home: f.home, Event: event, Conversation: conversation, FullyIdle: idle, TerminationReason: termination, Invocation: invocation, InitialSteps: steps}
	if tool != nil {
		e.Tool = tool.ID
	}
	if last != nil {
		sum := sha256.Sum256([]byte(*last))
		e.LastUserInputSHA256 = hex.EncodeToString(sum[:])
	}
	return saveAssignmentEvent(ctx, input, e, false)
}

// The status redraw and tool callbacks share one journal. Publishing the proven
// dialog here preserves even a prompt answered before the gateway polls again.
func saveAssignmentEvent(ctx context.Context, input string, e AssignmentEvent, pending bool) error {
	path, err := assignmentLog(input)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	var events []AssignmentEvent
	if e.Event == "Status" || e.Event == "PreInvocation" {
		events, err = readAssignmentEvents(path)
		if err != nil {
			return err
		}
	}
	if e.Event == "PreInvocation" {
		e.InvocationDecision = invocationDecision(path, input, e, events)
	}
	if e.Event == "Status" {
		open := map[string]bool{}
		seen := map[string]bool{}
		lastAccount := ""
		for _, old := range events {
			if old.Conversation != e.Conversation || old.Pane != e.Pane || old.PID != e.PID || old.Start != e.Start {
				continue
			}
			switch old.Event {
			case "PreToolUse":
				if !old.At.After(e.At) {
					open[old.Tool] = true
				}
			case "PostToolUse":
				if !old.At.After(e.At) {
					delete(open, old.Tool)
				}
			case "Status":
				lastAccount = old.Account
				seen[old.Tool] = true
			}
		}
		if pending && len(open) == 1 {
			for id := range open {
				if !seen[id] {
					e.Tool = id
				}
			}
		}
		if e.Account == lastAccount && e.Tool == "" {
			return nil
		}
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(line, '\n'))
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err == nil && e.Event == "PreInvocation" && e.InvocationDecision != "first" && e.InvocationDecision != "continue" {
		return errors.New(e.InvocationDecision)
	}
	return err
}

// AssignmentEvents reads every complete recorded callback in order.
func AssignmentEvents(ctx context.Context, input string) ([]AssignmentEvent, error) {
	path, err := assignmentLog(input)
	if err != nil {
		return nil, err
	}
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return readAssignmentEvents(path)
}

func readAssignmentEvents(path string) ([]AssignmentEvent, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var events []AssignmentEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 64<<10)
	for scanner.Scan() {
		var e AssignmentEvent
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, scanner.Err()
}
