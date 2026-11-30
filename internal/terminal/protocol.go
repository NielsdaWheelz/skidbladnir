package terminal

import (
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const (
	MaximumFrameBytes = 64 * 1024
	MinimumColumns    = 20
	MaximumColumns    = 1024
	MinimumRows       = 5
	MaximumRows       = 512
)

var ErrInvalidFrame = errors.New("invalid terminal frame")

type ErrorCode string

const (
	ErrorInvalidRequest                   ErrorCode = "InvalidRequest"
	ErrorRequestTooLarge                  ErrorCode = "RequestTooLarge"
	ErrorReconnectRequired                ErrorCode = "ReconnectRequired"
	ErrorInternal                         ErrorCode = "InternalError"
	ErrorTerminalConfigurationUnsupported ErrorCode = "TerminalConfigurationUnsupported"
)

var errorMessages = map[ErrorCode]string{
	ErrorInvalidRequest:                   "The request is not valid.",
	ErrorRequestTooLarge:                  "The request is too large.",
	ErrorReconnectRequired:                "Reconnect required.",
	ErrorInternal:                         "Skíðblaðnir could not complete the request.",
	ErrorTerminalConfigurationUnsupported: "tmux requires window-size latest, destroy-unattached off, and detach-on-destroy on.",
}

// ClientFrame is a Detach, or a Resize to Columns x Rows.
type ClientFrame struct {
	Detach        bool
	Columns, Rows int
}

// ServerFrame is the gateway's text envelope. Each client phase accepts its own kinds.
type ServerFrame struct {
	Kind            string     `json:"kind"`
	AttachedClients int        `json:"attachedClients"`
	Error           ErrorFrame `json:"error"`
}

type ErrorFrame struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func ValidSize(columns, rows int) bool {
	return columns >= MinimumColumns && columns <= MaximumColumns && rows >= MinimumRows && rows <= MaximumRows
}

func EncodeHello(attachedClients int) []byte    { return encodeCount("Hello", attachedClients) }
func EncodePresence(attachedClients int) []byte { return encodeCount("Presence", attachedClients) }

func encodeCount(kind string, attachedClients int) []byte {
	payload, _ := json.Marshal(struct {
		Kind            string `json:"kind"`
		AttachedClients int    `json:"attachedClients"`
	}{kind, attachedClients})
	return payload
}

func EncodeError(code ErrorCode) []byte {
	payload, _ := json.Marshal(struct {
		Kind  string     `json:"kind"`
		Error ErrorFrame `json:"error"`
	}{"Error", ErrorFrame{Code: code, Message: errorMessages[code]}})
	return payload
}

func EncodeResize(columns, rows int) []byte {
	payload, _ := json.Marshal(struct {
		Kind    string `json:"kind"`
		Columns int    `json:"columns"`
		Rows    int    `json:"rows"`
	}{"Resize", columns, rows})
	return payload
}

func EncodeDetach() []byte { return []byte(`{"kind":"Detach"}`) }

// ParseClientText strictly decodes gateway ingress: an exact Resize within the
// geometry bounds, or an exact Detach. Callers cap the frame size.
func ParseClientText(encoded []byte) (ClientFrame, error) {
	var resize struct {
		Kind    string `json:"kind"`
		Columns int    `json:"columns"`
		Rows    int    `json:"rows"`
	}
	if strictjson.Decode(encoded, &resize) == nil && resize.Kind == "Resize" && ValidSize(resize.Columns, resize.Rows) {
		return ClientFrame{Columns: resize.Columns, Rows: resize.Rows}, nil
	}
	var detach struct {
		Kind string `json:"kind"`
	}
	if strictjson.Decode(encoded, &detach) == nil && detach.Kind == "Detach" {
		return ClientFrame{Detach: true}, nil
	}
	return ClientFrame{}, ErrInvalidFrame
}

// ParseServerText returns an empty kind when a known field has an incompatible type.
func ParseServerText(encoded []byte) ServerFrame {
	var frame ServerFrame
	if json.Unmarshal(encoded, &frame) != nil {
		return ServerFrame{}
	}
	return frame
}
