package api

import "time"

const AppConversationsPath = "/v1/app-conversations/"

type UsageLimitFailure struct {
	Reason       string `json:"reason"`
	Snoozed      bool   `json:"snoozed,omitempty"`
	Provider     string `json:"provider"`
	Account      string `json:"account"`
	NativeThread string `json:"nativeThread"`
	RunID        string `json:"runId"`
	StoppedAt    string `json:"stoppedAt"`
	ResetsAt     string `json:"resetsAt,omitempty"`
}

type AppLifecycle struct {
	UsageLimit       *UsageLimitFailure `json:"usageLimit,omitempty"`
	ObservedAt       string             `json:"observedAt,omitempty"`
	LatestRunID      string             `json:"latestRunId,omitempty"`
	State            string             `json:"state"`
	SettledAt        string             `json:"settledAt,omitempty"`
	UnsettledAt      string             `json:"unsettledAt,omitempty"`
	SnoozedAt        string             `json:"snoozedAt,omitempty"`
	SnoozedUntil     string             `json:"snoozedUntil,omitempty"`
	LastSnoozeWakeAt string             `json:"lastSnoozeWakeAt,omitempty"`
	WokeAt           string             `json:"wokeAt,omitempty"`
}

type AppLifecycleChange struct {
	Operation           string `json:"operation"`
	Until               string `json:"until,omitempty"`
	ExpectedLatestRunID string `json:"expectedLatestRunId,omitempty"`
}

func (q AppLifecycleChange) Valid() bool {
	if q.ExpectedLatestRunID != "" && (q.Operation != "settle" || !ValidReviewWorkID(q.ExpectedLatestRunID)) {
		return false
	}
	switch q.Operation {
	case "settle", "unsettle", "unsnooze":
		return q.Until == ""
	case "snooze":
		_, err := time.Parse(time.RFC3339Nano, q.Until)
		return err == nil
	}
	return false
}

type AppLifecycleReceipt struct {
	ID        string        `json:"id"`
	Thread    string        `json:"thread"`
	State     string        `json:"state"`
	Reason    string        `json:"reason,omitempty"`
	Lifecycle *AppLifecycle `json:"lifecycle,omitempty"`
}
