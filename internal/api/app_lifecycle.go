package api

import (
	"strings"
	"time"
)

const AppConversationsPath = "/v1/app-conversations/"

type UsageLimitFailure struct {
	RequestID     string `json:"requestId,omitempty"`
	RetryID       string `json:"retryId,omitempty"`
	RecoveryState string `json:"recoveryState,omitempty"`
	Reason        string `json:"reason"`
	Snoozed       bool   `json:"snoozed,omitempty"`
	Provider      string `json:"provider"`
	Account       string `json:"account"`
	NativeThread  string `json:"nativeThread"`
	RunID         string `json:"runId"`
	StoppedAt     string `json:"stoppedAt"`
	ResetsAt      string `json:"resetsAt,omitempty"`
}

type AppLifecycle struct {
	Title              string             `json:"title,omitempty"`
	PinOrderKey        string             `json:"pinOrderKey,omitempty"`
	ActiveOrderKey     string             `json:"activeOrderKey,omitempty"`
	AutoSettleDisabled bool               `json:"autoSettleDisabled,omitempty"`
	TriageStamp        string             `json:"triageStamp,omitempty"`
	CanQueueSettle     bool               `json:"canQueueSettle,omitempty"`
	CanQueueSnooze     bool               `json:"canQueueSnooze,omitempty"`
	Read               *bool              `json:"read,omitempty"`
	CompletedRevision  string             `json:"completedRevision,omitempty"`
	PinnedAt           string             `json:"pinnedAt,omitempty"`
	UsageLimit         *UsageLimitFailure `json:"usageLimit,omitempty"`
	ObservedAt         string             `json:"observedAt,omitempty"`
	LatestRunID        string             `json:"latestRunId,omitempty"`
	State              string             `json:"state"`
	SettledAt          string             `json:"settledAt,omitempty"`
	UnsettledAt        string             `json:"unsettledAt,omitempty"`
	SnoozedAt          string             `json:"snoozedAt,omitempty"`
	SnoozedUntil       string             `json:"snoozedUntil,omitempty"`
	LastSnoozeWakeAt   string             `json:"lastSnoozeWakeAt,omitempty"`
	WokeAt             string             `json:"wokeAt,omitempty"`
}

type SavedConversationScope struct {
	Profile string `json:"profile"`
	Account string `json:"account"`
	CWD     string `json:"cwd"`
}

// The gateway passes its checked inactivity observation only on the internal writer route.
type SettlementSnapshot struct {
	Activity  string `json:"activity"`
	Resuming  string `json:"resuming"`
	Idle      string `json:"idle"`
	SettledAt string `json:"settledAt,omitempty"`
}

type AppLifecycleChange struct {
	OrderKey            string                  `json:"orderKey,omitempty"`
	PreviousOrderKey    string                  `json:"previousOrderKey,omitempty"`
	ExpectedTriage      string                  `json:"expectedTriage,omitempty"`
	UndoOf              string                  `json:"undoOf,omitempty"`
	CompletedRevision   string                  `json:"completedRevision,omitempty"`
	Confirm             bool                    `json:"confirm,omitempty"`
	Selection           *SavedConversationScope `json:"selection,omitempty"`
	Operation           string                  `json:"operation"`
	Until               string                  `json:"until,omitempty"`
	ExpectedLatestRunID string                  `json:"expectedLatestRunId,omitempty"`
}

func (q AppLifecycleChange) Valid() bool {
	if q.Confirm != (q.Operation == "delete") {
		return false
	}
	if s := q.Selection; s != nil && (s.Profile == "" || !ValidSHA256(s.Account) || s.CWD == "") {
		return false
	}
	if q.ExpectedLatestRunID != "" && (q.Operation != "settle" || !ValidReviewWorkID(q.ExpectedLatestRunID)) {
		return false
	}
	if q.CompletedRevision != "" && ((q.Operation != "mark-read" && q.Operation != "mark-unread") || !ValidSHA256(q.CompletedRevision)) {
		return false
	}
	if q.ExpectedTriage != "" && (!ValidSHA256(q.ExpectedTriage) || q.Operation != "settle" && q.Operation != "snooze") {
		return false
	}
	if q.UndoOf != "" && (!ValidUUID(q.UndoOf) || q.Operation != "unsettle" && q.Operation != "unsnooze" && q.Operation != "pin" && q.Operation != "restore") {
		return false
	}
	if q.Operation == "reorder-active" || q.Operation == "reorder-pinned" {
		key := strings.TrimPrefix(q.OrderKey, "0")
		return q.Selection != nil && q.Until == "" && key != "" && !strings.HasSuffix(key, "a") && strings.Trim(key, "abcdefghijklmnopqrstuvwxyz") == ""
	}
	if q.OrderKey != "" || q.PreviousOrderKey != "" {
		return false
	}
	switch q.Operation {
	case "auto-settle-follow", "auto-settle-never":
		return q.Until == ""
	case "regenerate-title", "delete", "mark-read", "mark-unread", "settle", "unsettle", "unsnooze", "archive", "restore", "pin", "unpin":
		return q.Until == ""
	case "snooze":
		_, err := time.Parse(time.RFC3339Nano, q.Until)
		return err == nil
	}
	return false
}

type SideChatVisibility struct {
	Thread string `json:"thread"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type AppLifecycleReceipt struct {
	TitleOutcome string               `json:"titleOutcome,omitempty"`
	SideChats    []SideChatVisibility `json:"sideChats,omitempty"`
	ID           string               `json:"id"`
	Thread       string               `json:"thread"`
	State        string               `json:"state"`
	Reason       string               `json:"reason,omitempty"`
	Lifecycle    *AppLifecycle        `json:"lifecycle,omitempty"`
}
