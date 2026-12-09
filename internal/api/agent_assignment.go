package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"strings"
	"unicode"
)

// NativeAssignment gives one fresh stock agy conversation a whole brief over an
// immutable corpus. The grant is explicit: the caller admits stock's implicit
// control of this conversation's own tasks, supplies every readable file and
// names the funding. The host's research helper enforces the file-only scope.
type NativeAssignment struct {
	InputID                    string           `json:"inputId"`
	Brief                      string           `json:"brief"`
	Grant                      DelegationModes  `json:"grant"`
	OwnConversationTaskControl bool             `json:"ownConversationTaskControl"`
	Files                      []AssignmentFile `json:"files"`
	Billing                    string           `json:"billing"` // "included": the subscriber's included quota, paid credits off
	Parent                     *AssignmentTask  `json:"parent,omitempty"`
}

// AssignmentFile is one corpus object copied, immutable, into the workspace.
type AssignmentFile struct {
	Name           string `json:"name"`
	SHA256         string `json:"sha256"`
	ContentsBase64 string `json:"contentsBase64"`
}

// AssignmentTask names the managed parent's delegated task that owns this input.
type AssignmentTask struct {
	Session SessionRef `json:"session"`
	Task    string     `json:"task"`
}

// AssignmentBinding is established only after the stock root reproduces the brief byte for byte.
type AssignmentBinding struct {
	InputID        string `json:"inputId"`
	BriefSHA256    string `json:"briefSha256"`
	ConversationID string `json:"conversationId"`
	AcceptedItem   string `json:"acceptedItem"`
	ActualRoot     string `json:"actualRoot"`
}

// NativeInputDisposition describes the first input independently of terminal birth.
type NativeInputDisposition struct {
	InputID        string `json:"inputId"`
	State          string `json:"state"`
	ProcessID      int    `json:"processId,omitempty"`
	ProcessStart   string `json:"processStart,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
}

// AssignmentNotice is one proven native permission dialog, in observation order.
type AssignmentNotice struct {
	Seq     int    `json:"seq"`
	ID      string `json:"id"`
	PaneRef string `json:"paneRef"`
	Pending bool   `json:"pending"`
}

// AssignmentProgress pages notices after a caller's cursor. Empty means pending.
type AssignmentProgress struct {
	State   string             `json:"state"` // "progress"
	Notices []AssignmentNotice `json:"notices"`
	Next    int                `json:"next"`
}

const AssignmentNoticePage = 32

// AssignmentInputLimit bounds the entire public stdin document before host metadata is added.
const AssignmentInputLimit = 65_536

// AssignmentLaunchID is the birth id that owns assignment input.
func AssignmentLaunchID(input string) string { return WorkflowID("native assignment", input) }

func BriefSHA256(brief string) string {
	sum := sha256.Sum256([]byte(brief))
	return hex.EncodeToString(sum[:])
}

// NativeBriefRefusal identifies text the stock terminal would reinterpret on submit.
func NativeBriefRefusal(brief string) string {
	if strings.HasPrefix(brief, "/") || strings.HasPrefix(brief, "!") {
		return "terminal_command_unsupported"
	}
	if strings.TrimSpace(brief) != brief || strings.ContainsFunc(brief, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) {
		return "terminal_text_unsupported"
	}
	return ""
}

// FitsInput measures the public stdin fields. A parent supplies its grant after
// admission, so it is not charged against the delegated caller's input.
func (a DelegatedAssignment) FitsInput(brief string, grant *DelegationModes) bool {
	body, err := EncodeJSON(struct {
		Brief string           `json:"brief"`
		Grant *DelegationModes `json:"grant,omitempty"`
		DelegatedAssignment
	}{brief, grant, a})
	if err != nil {
		return false
	}
	size := len(body)
	if size <= AssignmentInputLimit {
		return true
	}
	// encoding/json escapes these two valid three-byte UTF-8 literals as six
	// bytes. Their literal spelling fits on stdin; preserve that admission.
	escapeOverhead := func(s string) int {
		return 3 * (strings.Count(s, "\u2028") + strings.Count(s, "\u2029"))
	}
	size -= escapeOverhead(brief)
	for _, file := range a.Files {
		size -= escapeOverhead(file.Name)
	}
	return size <= AssignmentInputLimit
}

func (a *NativeAssignment) FitsInput() bool {
	grant := &a.Grant
	if a.Parent != nil {
		grant = nil
	}
	corpus := DelegatedAssignment{
		OwnConversationTaskControl: a.OwnConversationTaskControl, Files: a.Files, Billing: a.Billing,
	}
	return corpus.FitsInput(a.Brief, grant)
}

func validCorpusName(name string) bool {
	return name != "" && len(name) <= 255 && name != "." && name != ".." && !strings.ContainsAny(name, "/\\") && !strings.HasPrefix(name, ".") &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// ValidAssignment admits only the fields an assignment birth defines. A stock
// process reads only the host-owned corpus. CWD names the caller’s original workspace.
func (request AgentLaunchRequest) ValidAssignment(id string) bool {
	a := request.Assignment
	if a == nil || !ValidUUID(a.InputID) || id != AssignmentLaunchID(a.InputID) || TrimPromptText(a.Brief) == "" || !ValidPromptText(a.Brief) ||
		!a.Grant.Valid() || !a.OwnConversationTaskControl || a.Billing != "included" || a.Files == nil ||
		a.Parent != nil && !ValidUUID(a.Parent.Task) || request.Profile == "" || !ValidSHA256(request.ExpectedAccount) || !a.FitsInput() {
		return false
	}
	names := make(map[string]bool, len(a.Files))
	for _, f := range a.Files {
		data, err := base64.StdEncoding.Strict().DecodeString(f.ContentsBase64)
		sum := sha256.Sum256(data)
		if err != nil || !validCorpusName(f.Name) || names[f.Name] || hex.EncodeToString(sum[:]) != f.SHA256 {
			return false
		}
		names[f.Name] = true
	}
	if cwd := request.CWD; cwd != "" && cwd != "~" && (!filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd || len(cwd) > 4096 || strings.ContainsFunc(cwd, unicode.IsControl)) {
		return false
	}
	if request.RunAs != nil && *request.RunAs != *PinSubscriber(request.ExpectedAccount) ||
		request.EnrollmentScope != "" && !ValidSHA256(string(request.EnrollmentScope)) {
		return false
	}
	request.RunAs, request.EnrollmentScope = nil, ""
	return reflect.DeepEqual(request, AgentLaunchRequest{LaunchProtocol: AgentLaunchProtocol, Interface: LaunchNative, Profile: request.Profile, CWD: request.CWD, Model: request.Model, Effort: request.Effort, ExpectedAccount: request.ExpectedAccount, Assignment: a})
}
