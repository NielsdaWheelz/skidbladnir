package fleetclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// PeerSource binds a session address to the process that can receive its replies.
type PeerSource struct {
	Reference
	Foreground *api.PeerForeground `json:"foreground,omitempty"`
}

func (source PeerSource) Encode() string {
	encoded, _ := json.Marshal(source)
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func DecodePeerSource(value string) (PeerSource, error) {
	var source PeerSource
	if len(value) <= 4096 {
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
		if err == nil && json.Unmarshal(decoded, &source) == nil && source.Reference.valid() && source.Foreground != nil && source.Encode() == value {
			return source, nil
		}
	}
	return PeerSource{}, errors.New("invalid peer source")
}

func (client *Client) peerAddress(ctx context.Context, target peer, ref Reference, foreground *api.PeerForeground) Result {
	if ref.ConversationID != "" {
		body, _ := json.Marshal(struct {
			Foreground *api.PeerForeground `json:"foreground,omitempty"`
		}{foreground})
		return client.call(ctx, target, "managed_peer_address", ref.ConversationID, body)
	}
	body, _ := json.Marshal(struct {
		IdentityToken string              `json:"identityToken"`
		PaneID        string              `json:"paneId"`
		Foreground    *api.PeerForeground `json:"foreground,omitempty"`
	}{ref.IdentityToken, ref.PaneID, foreground})
	return client.call(ctx, target, "terminal_address", ref.TmuxID, body)
}

// withReplyAddress verifies one source and composes one line before either
// write. An unavailable implicit source means ordinary one-way delivery.
func (client *Client) withReplyAddress(ctx context.Context, request Request) (text string, included bool, failure *Failure) {
	source := request.PeerSource
	explicit := !request.ReplyTo.IsZero()
	if explicit {
		source = PeerSource{Reference: request.ReplyTo}
	}
	if source.Reference.IsZero() {
		return request.Text, false, nil
	}
	peers := client.peerSnapshot()
	index := slices.IndexFunc(peers, func(candidate peer) bool { return candidate.Machine == source.Machine })
	machineID := strings.TrimPrefix(source.Machine, "mh-")
	if index < 0 || len(machineID) != 32 {
		if explicit {
			return "", false, Failed("reply_address_unavailable", "not_sent").Error
		}
		return request.Text, false, nil
	}
	target := peers[index]
	// Apply the same shortest unambiguous prefix the receiver's local
	// roster resolves. The full identity never appears in terminal text.
	prefixLength := 6
	for _, candidate := range peers {
		if candidate.Machine == source.Machine {
			continue
		}
		other := strings.TrimPrefix(candidate.Machine, "mh-")
		for prefixLength < len(machineID) && strings.HasPrefix(other, machineID[:prefixLength]) {
			prefixLength++
		}
	}
	// An unreachable implicit source must leave time for one-way delivery.
	addressContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	foundAddress := client.peerAddress(addressContext, target, source.Reference, source.Foreground)
	if !foundAddress.OK {
		if explicit {
			return "", false, foundAddress.Error
		}
		return request.Text, false, nil
	}
	value := foundAddress.Value.(api.PeerAddress)
	text = displaytext.SingleLine(value.Sender) + " on " + displaytext.SingleLine(target.Label) + " · skid reply " +
		machineID[:prefixLength] + "." + value.Digest + "\n" + request.Text
	if !api.ValidPromptText(text) {
		return "", false, Failed("input_limit", "not_sent").Error
	}
	return text, true, nil
}
