package fleetclient

import (
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// RawTerminalTarget carries one selected inventory row across to the terminal
// process. Session control references continue to identify a pane separately.
type RawTerminalTarget struct {
	Reference
	Generation string `json:"generation"`
}

func (row Session) RawTerminal(pane api.RawPane) RawTerminalTarget {
	ref := row.Ref.Reference
	ref.PaneID = pane.PaneID
	return RawTerminalTarget{Reference: ref, Generation: pane.Generation}
}

func (target RawTerminalTarget) valid() bool {
	return target.Reference.valid() && api.ValidUUID(target.Generation)
}

func (target RawTerminalTarget) Encode() string {
	encoded, _ := json.Marshal(target)
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func DecodeRawTerminalTarget(encoded string) (RawTerminalTarget, error) {
	var target RawTerminalTarget
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if len(encoded) > 4096 || err != nil || json.Unmarshal(data, &target) != nil || !target.valid() || target.Encode() != encoded {
		return RawTerminalTarget{}, errors.New("invalid raw terminal target")
	}
	return target, nil
}
