package api

import (
	"encoding/json"
	"errors"
	"time"
)

// ClaudeUsage carries independently observed quota fields for one verified Claude account.
type ClaudeUsage struct {
	Account       string       `json:"account"`
	FiveHour      ClaudeWindow `json:"fiveHour,omitzero"`
	SevenDay      ClaudeWindow `json:"sevenDay,omitzero"`
	FableSevenDay ClaudeWindow `json:"fableSevenDay,omitzero"`
}

type ClaudeWindow struct {
	Usage *ClaudeAmount `json:"usage,omitempty"`
	Reset *ClaudeReset  `json:"reset,omitempty"`
}

type ClaudeAmount struct {
	UsedPercent float64   `json:"usedPercent"`
	FetchedAt   time.Time `json:"fetchedAt"`
}

type ClaudeReset struct {
	ResetsAt  *time.Time `json:"resetsAt"` // nil is an explicit clear observed at FetchedAt
	FetchedAt time.Time  `json:"fetchedAt"`
}

// UnmarshalJSON keeps an omitted resetsAt distinct from an explicit clear.
func (r *ClaudeReset) UnmarshalJSON(data []byte) error {
	var fields struct {
		ResetsAt  json.RawMessage `json:"resetsAt"`
		FetchedAt time.Time       `json:"fetchedAt"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.ResetsAt == nil || fields.FetchedAt.IsZero() {
		return errors.New("claude reset requires resetsAt and fetchedAt")
	}
	var date *time.Time
	if err := json.Unmarshal(fields.ResetsAt, &date); err != nil {
		return err
	}
	if date != nil && date.IsZero() {
		return errors.New("claude reset date is zero")
	}
	*r = ClaudeReset{ResetsAt: date, FetchedAt: fields.FetchedAt}
	return nil
}

func (r ClaudeUsage) HasReading() bool {
	return r.FiveHour != (ClaudeWindow{}) || r.SevenDay != (ClaudeWindow{}) || r.FableSevenDay != (ClaudeWindow{})
}

// Merge orders each supplied field by the Claude cache's original fetch time.
// On an exact tie, a reset clear wins over a date; otherwise the larger value wins.
func (r *ClaudeUsage) Merge(next ClaudeUsage) {
	if next.Account == "" {
		return
	}
	if r.Account == "" {
		*r = next
		return
	}
	if r.Account != next.Account {
		return
	}
	r.FiveHour.merge(next.FiveHour)
	r.SevenDay.merge(next.SevenDay)
	r.FableSevenDay.merge(next.FableSevenDay)
}

func (w *ClaudeWindow) merge(next ClaudeWindow) {
	if n, old := next.Usage, w.Usage; n != nil && (old == nil || n.FetchedAt.After(old.FetchedAt) ||
		n.FetchedAt.Equal(old.FetchedAt) && n.UsedPercent > old.UsedPercent) {
		w.Usage = n
	}
	if n := next.Reset; n != nil && n.supersedes(w.Reset) {
		w.Reset = n
	}
}

func (r *ClaudeReset) supersedes(old *ClaudeReset) bool {
	if old == nil || r.FetchedAt.After(old.FetchedAt) {
		return true
	}
	if !r.FetchedAt.Equal(old.FetchedAt) || old.ResetsAt == nil {
		return false
	}
	return r.ResetsAt == nil || r.ResetsAt.After(*old.ResetsAt)
}
