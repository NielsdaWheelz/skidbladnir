package terminal

import (
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const (
	MaximumFrameBytes = 64 * 1024
	maximumLinkBytes  = 4096
	MinimumColumns    = 20
	MaximumColumns    = 1024
	MinimumRows       = 5
	MaximumRows       = 512
	TargetHeader      = "Skidbladnir-Target"
	ColumnsHeader     = "Skidbladnir-Columns"
	RowsHeader        = "Skidbladnir-Rows"
)

var ErrInvalidFrame = errors.New("invalid terminal frame")

type ErrorCode string

const (
	ErrorInvalidRequest            ErrorCode = "InvalidRequest"
	ErrorRequestTooLarge           ErrorCode = "RequestTooLarge"
	ErrorReconnectRequired         ErrorCode = "ReconnectRequired"
	ErrorTerminalTargetChanged     ErrorCode = "TerminalTargetChanged"
	ErrorInternal                  ErrorCode = "InternalError"
	ErrorTerminalCapabilityMissing ErrorCode = "TerminalCapabilityMissing"
	ErrorTerminalSizeUnsupported   ErrorCode = "TerminalSizeUnsupported"
)

var errorMessages = map[ErrorCode]string{
	ErrorInvalidRequest:            "The request is not valid.",
	ErrorRequestTooLarge:           "The request is too large.",
	ErrorReconnectRequired:         "Terminal connection ended. Reopen it from sessions.",
	ErrorTerminalTargetChanged:     "Terminal changed. Reopen it from sessions.",
	ErrorInternal:                  "Skíðblaðnir could not complete the request.",
	ErrorTerminalCapabilityMissing: "Waiting for existing terminals to finish.",
	ErrorTerminalSizeUnsupported:   "Enlarge to attach.",
}

type ClientFrame interface{ clientFrame() }

type Detach struct{}
type Resize struct{ Columns, Rows int }

func (Detach) clientFrame() {}
func (Resize) clientFrame() {}

type ServerFrame interface{ serverFrame() }

type Hello struct {
	AttachedClients      int
	ClipboardUnavailable bool
}
type Presence struct{ AttachedClients int }
type Failure struct{ Error ErrorFrame }
type OpenLink struct{ URL string }
type ResizeRejected struct{ Columns, Rows int }

func (Hello) serverFrame()          {}
func (Presence) serverFrame()       {}
func (Failure) serverFrame()        {}
func (OpenLink) serverFrame()       {}
func (ResizeRejected) serverFrame() {}

type ErrorFrame struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func ValidSize(columns, rows int) bool {
	return columns >= MinimumColumns && columns <= MaximumColumns && rows >= MinimumRows && rows <= MaximumRows
}

func EncodeHello(attachedClients int, clipboardUnavailable bool) []byte {
	return encodeCount("Hello", attachedClients, clipboardUnavailable)
}
func EncodePresence(attachedClients int) []byte {
	return encodeCount("Presence", attachedClients, false)
}

func encodeCount(kind string, attachedClients int, clipboardUnavailable bool) []byte {
	payload, _ := json.Marshal(struct {
		Kind                 string `json:"kind"`
		AttachedClients      int    `json:"attachedClients"`
		ClipboardUnavailable bool   `json:"clipboardUnavailable,omitempty"`
	}{kind, attachedClients, clipboardUnavailable})
	return payload
}

func EncodeError(code ErrorCode) []byte {
	payload, _ := json.Marshal(struct {
		Kind  string     `json:"kind"`
		Error ErrorFrame `json:"error"`
	}{"Error", ErrorFrame{Code: code, Message: errorMessages[code]}})
	return payload
}

func EncodeOpenLink(url string) []byte {
	payload, _ := json.Marshal(struct {
		Kind string `json:"kind"`
		URL  string `json:"url"`
	}{"OpenLink", url})
	return payload
}

func EncodeResizeRejected(columns, rows int) []byte {
	return encodeSize("ResizeRejected", columns, rows)
}

func EncodeResize(columns, rows int) []byte { return encodeSize("Resize", columns, rows) }

func encodeSize(kind string, columns, rows int) []byte {
	payload, _ := json.Marshal(struct {
		Kind    string `json:"kind"`
		Columns int    `json:"columns"`
		Rows    int    `json:"rows"`
	}{kind, columns, rows})
	return payload
}

func EncodeDetach() []byte { return []byte(`{"kind":"Detach"}`) }

type wireSize struct {
	Kind    string `json:"kind"`
	Columns int    `json:"columns"`
	Rows    int    `json:"rows"`
}

type wireKind struct {
	Kind string `json:"kind"`
}

// ParseClientText strictly decodes an exact Resize within the geometry bounds,
// or an exact Detach. Callers cap the frame size.
func ParseClientText(encoded []byte) (ClientFrame, error) {
	var resize wireSize
	if strictjson.Decode(encoded, &resize) == nil && resize.Kind == "Resize" && ValidSize(resize.Columns, resize.Rows) {
		return Resize{Columns: resize.Columns, Rows: resize.Rows}, nil
	}
	var detach wireKind
	if strictjson.Decode(encoded, &detach) == nil && detach.Kind == "Detach" {
		return Detach{}, nil
	}
	return nil, ErrInvalidFrame
}

type PaneControl interface{ paneControl() }

type PaneReady struct{}

func (PaneReady) paneControl()      {}
func (OpenLink) paneControl()       {}
func (ResizeRejected) paneControl() {}

// ParsePaneControl uses the link and resize schemas already used on the wire.
// Ready is private to the native server and gateway.
func ParsePaneControl(encoded []byte) PaneControl {
	if control, ok := ParseServerText(encoded).(PaneControl); ok {
		return control
	}
	var ready wireKind
	if strictjson.Decode(encoded, &ready) == nil && ready.Kind == "Ready" {
		return PaneReady{}
	}
	return nil
}

// ParseServerText rejects an unknown kind or a frame that violates its schema.
func ParseServerText(encoded []byte) ServerFrame {
	var kind wireKind
	if json.Unmarshal(encoded, &kind) != nil {
		return nil
	}
	switch kind.Kind {
	case "Hello", "Presence":
		var frame struct {
			Kind                 string          `json:"kind"`
			AttachedClients      *int            `json:"attachedClients"`
			ClipboardUnavailable json.RawMessage `json:"clipboardUnavailable"`
		}
		if strictjson.Decode(encoded, &frame) == nil && frame.AttachedClients != nil && *frame.AttachedClients >= 0 {
			unavailable := string(frame.ClipboardUnavailable) == "true"
			if kind.Kind == "Hello" && (unavailable || len(frame.ClipboardUnavailable) == 0) {
				return Hello{AttachedClients: *frame.AttachedClients, ClipboardUnavailable: unavailable}
			}
			if kind.Kind == "Presence" && len(frame.ClipboardUnavailable) == 0 {
				return Presence{AttachedClients: *frame.AttachedClients}
			}
		}
	case "Error":
		var frame struct {
			Kind  string     `json:"kind"`
			Error ErrorFrame `json:"error"`
		}
		if strictjson.Decode(encoded, &frame) == nil && frame.Error.Code != "" && frame.Error.Message != "" {
			return Failure{Error: frame.Error}
		}
	case "OpenLink":
		var frame struct {
			Kind string `json:"kind"`
			URL  string `json:"url"`
		}
		if strictjson.Decode(encoded, &frame) == nil && frame.URL != "" && len(frame.URL) <= maximumLinkBytes {
			return OpenLink{URL: frame.URL}
		}
	case "ResizeRejected":
		var frame wireSize
		if strictjson.Decode(encoded, &frame) == nil && ValidSize(frame.Columns, frame.Rows) {
			return ResizeRejected{Columns: frame.Columns, Rows: frame.Rows}
		}
	}
	return nil
}
