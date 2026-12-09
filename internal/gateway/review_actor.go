package gateway

import (
	"context"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// A fleet bearer proves the endpoint, not a human gesture. Only the composer
// sends that gesture. A CLI or app submission never gets the owner mark by default.
func composerActor(ctx context.Context, pressed bool) *api.ReviewActor {
	member, _ := ctx.Value(deviceMemberContextKey{}).(fleet.Member)
	device := member.Kind
	if device != "phone" && device != "computer" {
		return nil
	}
	if !pressed {
		return &api.ReviewActor{Kind: "author", Device: device}
	}
	if device == "computer" {
		device = "desktop"
	}
	return &api.ReviewActor{Kind: "owner", Device: device}
}

func (g *Gateway) peerActor(ctx context.Context, source api.ReviewPeerOrigin) (*api.ReviewActor, error) {
	member, _ := ctx.Value(deviceMemberContextKey{}).(fleet.Member)
	ref := source.Session
	managed := ref.ConversationID != ""
	if member.Kind != "computer" || member.Machine != ref.Machine || !sessions.ValidSessionRef(ref) ||
		!api.ValidPeerForeground(source.Foreground) ||
		(managed && source.PaneID != "" || !managed && !tmux.ValidID(source.PaneID, '%')) {
		return nil, review.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var address api.PeerAddress
	var err error
	if ref.Machine == g.machine.String() {
		if managed {
			address, err = g.agents.ManagedAddress(ctx, ref.Machine, ref.ConversationID, &source.Foreground)
		} else {
			target := sessions.TerminalTarget{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: source.PaneID}
			address, err = g.agents.TerminalAddress(ctx, ref.Machine, target, &source.Foreground)
		}
	} else {
		local, _ := g.fleet.Watch()
		target := local.Target(ref.Machine)
		if target.Origin == "" || local.Computer(ref.Machine) != member.DeviceID {
			return nil, review.ErrStale
		}
		if managed {
			err = fleet.Call(ctx, target, http.MethodPost, "/v1/sessions/"+ref.ConversationID+"/peer-address",
				struct {
					Foreground api.PeerForeground `json:"foreground"`
				}{source.Foreground}, &address)
		} else {
			err = fleet.Call(ctx, target, http.MethodPost, "/v1/sessions/"+ref.TmuxID+"/terminal/address",
				terminalRequest{IdentityToken: ref.IdentityToken, PaneID: source.PaneID, Foreground: &source.Foreground}, &address)
		}
	}
	if err != nil || address.Sender == "" || address.Digest == "" {
		return nil, review.ErrStale
	}
	return &api.ReviewActor{Kind: "author", Name: address.Sender, Device: "computer"}, nil
}
