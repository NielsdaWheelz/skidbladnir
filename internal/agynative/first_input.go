package agynative

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
)

func QualifiedFirstInput(ctx context.Context, digest string) bool {
	answer, err := exec.CommandContext(ctx, "provider-runtime-agy-assignment", "--first-input-pin").Output()
	return err == nil && string(answer) == digest+"\n"
}

// VerifyFirstInput observes stock's persisted root. A terminal write alone
// never authorizes clearing the draft, even when its reply was successful.
func VerifyFirstInput(ctx context.Context, home, thread, digest string) bool {
	request, err := json.Marshal(struct {
		Kind   string `json:"kind"`
		Home   string `json:"home"`
		Thread string `json:"conversationId"`
		SHA256 string `json:"briefSha256"`
	}{"first-input", home, thread, digest})
	if err != nil {
		return false
	}
	command := exec.CommandContext(ctx, "provider-runtime-agy-assignment")
	command.Stdin = bytes.NewReader(request)
	data, err := command.Output()
	if err != nil {
		return false
	}
	var response struct {
		OK     bool
		Result struct {
			ConversationID string
			SHA256         string
			StepIndex      *int
		}
	}
	if json.Unmarshal(data, &response) != nil || !response.OK || response.Result.StepIndex == nil {
		return false
	}
	return response.Result.ConversationID == thread && response.Result.SHA256 == digest && *response.Result.StepIndex == 0
}

func (s Sample) StarterSubscriber() string {
	if s.Plan == "Antigravity Starter Quota" {
		return strings.ToLower(strings.TrimSpace(s.Login))
	}
	return ""
}
