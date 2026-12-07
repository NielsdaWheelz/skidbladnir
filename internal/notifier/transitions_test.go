package notifier

import (
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestNativeScreenAttention(t *testing.T) {
	session := fleetclient.Session{Agent: &fleetclient.Agent{Provider: "Codex", PID: 42, StartIdentity: "123"}}
	var previous record
	for i, step := range []struct {
		activity    api.Activity
		interaction api.Interaction
		notice      api.Notice
		reason      api.StatusReason
		delivery    attention.Delivery
		text        string
		episode     int64
	}{
		{api.ActivityStarting, api.InteractionNone, "", api.ReasonRecognized, attention.Clear, "", 0},
		{api.ActivityUnknown, api.InteractionMenu, "", api.ReasonPartial, attention.Clear, "", 0},
		{api.ActivityIdle, api.InteractionNone, "", api.ReasonRecognized, attention.Clear, "", 0},
		{api.ActivityUnknown, api.InteractionPermission, "", api.ReasonPartial, attention.Post, "needs permission", 4},
		{api.ActivityIdle, api.InteractionUnknown, "", api.ReasonPartial, attention.Keep, "needs permission", 4},
		{api.ActivityUnknown, api.InteractionPermission, api.NoticeError, api.ReasonPartial, attention.Post, "needs permission · error shown", 6},
		{api.ActivityUnknown, api.InteractionUnknown, api.NoticeError, api.ReasonEvidenceConflict, attention.Keep, "needs permission · error shown", 6},
		{api.ActivityUnknown, api.InteractionNone, api.NoticeError, api.ReasonEvidenceConflict, attention.Post, "error shown", 8},
		{api.ActivityIdle, api.InteractionNone, api.NoticeError, api.ReasonRecognized, attention.Post, "error shown", 8},
		{api.ActivityUnknown, api.InteractionMenu, "", api.ReasonPartial, attention.Clear, "", 0},
		{api.ActivityIdle, api.InteractionNone, "", api.ReasonRecognized, attention.Post, "ready", 11},
	} {
		status := api.TerminalStatus{Source: api.SourceScreen, Activity: step.activity, Interaction: step.interaction, Notice: step.notice, Reason: step.reason}
		session.TerminalStatus = status
		record, qualified := observe(previous, i != 0, session.Ref.Reference, session, int64(i+1))
		row := project(record, seen{status: status, qualified: qualified})
		if !status.Valid() || !record.valid() || row.Delivery != step.delivery || row.Body != step.text || row.Episode != step.episode ||
			(row.ReadyGeneration != 0) != (step.text == "ready") || row.Decision != (api.PendingDecision{}) {
			t.Fatalf("step %d: status %+v, notification %+v", i, status, row)
		}
		previous = record
	}
}
