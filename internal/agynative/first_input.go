package agynative

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func FirstInputPin(ctx context.Context) string {
	answer, err := exec.CommandContext(ctx, "provider-runtime-agy-assignment", "--first-input-pin").Output()
	pin, terminated := strings.CutSuffix(string(answer), "\n")
	if err != nil || !terminated || !api.ValidSHA256(pin) {
		return ""
	}
	return pin
}

func (s Sample) Ready() bool {
	return s.Plan != "" && s.Status.Model != "" && s.Status.State == "idle" && s.Status.Interaction() == api.InteractionNone
}

type FirstInputProof uint8

const (
	FirstInputPending FirstInputProof = iota
	FirstInputAccepted
	FirstInputConflict
)

// VerifyFirstInput observes stock's persisted root. A terminal write alone
// never authorizes clearing the draft, even when its reply was successful.
func VerifyFirstInput(ctx context.Context, home, thread, digest string) FirstInputProof {
	request, err := json.Marshal(struct {
		Kind   string `json:"kind"`
		Home   string `json:"home"`
		Thread string `json:"conversationId"`
		SHA256 string `json:"briefSha256"`
	}{"first-input", home, thread, digest})
	if err != nil {
		return FirstInputPending
	}
	command := exec.CommandContext(ctx, "provider-runtime-agy-assignment")
	command.Stdin = bytes.NewReader(request)
	data, err := command.Output()
	var response struct {
		OK     bool
		Result struct {
			ConversationID string
			SHA256         string
			StepIndex      *int
		}
		Error struct{ Code string }
	}
	if json.Unmarshal(data, &response) != nil {
		return FirstInputPending
	}
	if err == nil && response.OK && response.Result.StepIndex != nil && *response.Result.StepIndex == 0 &&
		response.Result.ConversationID == thread && response.Result.SHA256 == digest {
		return FirstInputAccepted
	}
	if response.Error.Code == "source_conflict" {
		return FirstInputConflict
	}
	return FirstInputPending
}

func (s Sample) StarterSubscriber() string {
	if s.Plan == "Antigravity Starter Quota" {
		return strings.ToLower(strings.TrimSpace(s.Login))
	}
	return ""
}
