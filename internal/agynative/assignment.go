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
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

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

func checkInvocation(ctx context.Context, input, conversation string, initial *int, last *string) error {
	if initial == nil || *initial < 0 || last == nil {
		return errors.New("native invocation identity absent")
	}
	path, err := assignmentLog(input)
	if err != nil {
		return err
	}
	data, err := privatefile.Read(path+".permit", 8192)
	if err != nil {
		return err
	}
	var p InvocationPermit
	if json.Unmarshal(data, &p) != nil || p.InputID != input || p.Conversation != conversation || api.BriefSHA256(*last) != p.BriefSHA256 {
		return errors.New("invocation outside accepted assignment")
	}
	f, ok, err := callbackForeground(ctx)
	if err != nil || !ok || f.pane != p.Pane || f.home != p.Home || f.actor.PID != p.PID || f.actor.StartIdentity != p.Start {
		return errors.New("native invocation process changed")
	}
	term, pane, ok := strings.Cut(f.pane, "/")
	if !ok {
		return errors.New("native pane changed")
	}
	sample, ok := Read(term, pane, p.PID, p.Start)
	if !ok || sample.Status.ConversationID != conversation || sample.Login == "" || api.BriefSHA256(strings.ToLower(sample.Login)) != p.Account {
		return errors.New("native invocation account unproven")
	}
	return nil
}

// RecordAssignment appends one callback in native order and answers stock. A
// PreToolUse that cannot be recorded is denied: an unrecorded tool request would
// break the permission identity its dialog depends on.
func RecordAssignment(ctx context.Context, input string, stdin io.Reader, stdout io.Writer) error {
	at := time.Now().UTC()
	var hook struct {
		Event         string `json:"hookEventName"`
		Invocation    *int   `json:"invocationNum"`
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
		if hook.Event == "PreInvocation" {
			err = checkInvocation(ctx, input, hook.Conversation, hook.Invocation, hook.LastUserInput)
		} else {
			err = appendAssignment(ctx, input, at, hook.Event, hook.Conversation, hook.ToolCall, hook.FullyIdle, hook.Termination, hook.LastUserInput)
		}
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

func appendAssignment(ctx context.Context, input string, at time.Time, event, conversation string, tool *struct{ ID string }, idle *bool, termination string, last *string) error {
	switch event {
	case "SessionStart", "PreToolUse", "PostToolUse", "Stop":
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
	e := AssignmentEvent{At: at, Pane: f.pane, PID: f.actor.PID, Start: f.actor.StartIdentity, Home: f.home, Event: event, Conversation: conversation, FullyIdle: idle, TerminationReason: termination}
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
	if e.Event == "Status" {
		events, err := readAssignmentEvents(path)
		if err != nil {
			return err
		}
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
	return errors.Join(err, file.Close())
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
