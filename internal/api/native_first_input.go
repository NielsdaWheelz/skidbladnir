package api

type NativeFirstInputState string

const (
	NativeInputWaiting    NativeFirstInputState = "waiting"
	NativeInputUnresolved NativeFirstInputState = "unresolved"
	NativeInputRefused    NativeFirstInputState = "refused"
	NativeInputAccepted   NativeFirstInputState = "accepted"
)

type NativeFirstInputReceipt struct {
	InputID        string                `json:"inputId"`
	State          NativeFirstInputState `json:"state"`
	SHA256         string                `json:"sha256"`
	ConversationID string                `json:"conversationId,omitempty"`
	Reason         string                `json:"reason,omitempty"`
	Saved          *SavedAddress         `json:"saved,omitempty"`
}

func ValidNativeFirstInputText(text string) bool {
	return ValidTerminalText(text) && NativeBriefRefusal(text) == ""
}
