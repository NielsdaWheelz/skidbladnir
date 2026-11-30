package gateway

import (
	"context"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcontrol"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) nativeReviewControls(ctx context.Context, session sessions.Session, target api.ReviewTarget) (api.ReviewControls, error) {
	activity, revision, err := g.agents.NativeReviewEditor(ctx, session)
	controls := api.ReviewControls{Target: target, Activity: string(activity), EditorRevision: revision, AvailableModes: []string{}}
	if revision != 0 {
		controls.AvailableModes = []string{"insert"}
	}
	return controls, err
}

func (g *Gateway) nativeReviewInsert(ctx context.Context, session sessions.Session, in api.ReviewInput) (string, string) {
	err := g.agents.NativeReviewInsert(ctx, session, in.EditorRevision, in.Payload)
	if err == nil {
		return "inserted", ""
	}
	if errors.Is(err, sessions.ErrTerminalWriteUnknown) {
		return "unknown", "inspect the terminal before trying again"
	}
	if errors.Is(err, agentcontrol.ErrNativePasteUnverifiable) {
		return "refused", "the native prompt cannot display this paste in full. use copy or a managed prompt."
	}
	return "refused", "open the native prompt and check its caret"
}
