package usagehistory

import (
	"bytes"
	"encoding/json"
	"time"
)

// Adapted from the stable codexUsage driver. The six cumulative channels
// advance together. A context snapshot may repeat, rewind, or omit a request.
type counts [6]int64

const (
	input = iota
	cached
	written
	output
	reasoning
	total
)

func (c counts) valid() bool {
	for _, n := range c {
		if n < 0 {
			return false
		}
	}
	return c[cached] <= c[input]-c[written] && c[reasoning] <= c[output] && c[input] <= c[total]-c[output]
}

func plus(a, b counts) counts {
	for i := range a {
		a[i] += b[i]
	}
	return a
}
func minus(a, b counts) counts {
	for i := range a {
		a[i] -= b[i]
	}
	return a
}

func readCounts(raw json.RawMessage) *counts {
	var v struct {
		Input  *int64 `json:"input_tokens"`
		Cached int64  `json:"cached_input_tokens"`
		Write  int64  `json:"cache_write_input_tokens"`
		Output *int64 `json:"output_tokens"`
		Reason int64  `json:"reasoning_output_tokens"`
		Total  *int64 `json:"total_tokens"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Input == nil || v.Output == nil {
		return nil
	}
	c := counts{*v.Input, v.Cached, v.Write, *v.Output, v.Reason, *v.Input + *v.Output}
	if v.Total != nil {
		c[total] = *v.Total
	}
	if !c.valid() {
		return nil
	}
	return &c
}

type codexRequest struct {
	at           time.Time
	model, speed string
	usage        counts
}

type codexState struct {
	meta, fork, ledger          bool
	anchor, baselineAt, startAt time.Time
	thread, model, speed        string
	baseline, last              *counts
	start                       counts
	pending                     []codexRequest
}

func (s *codexState) request(at time.Time, c counts) codexRequest {
	return codexRequest{at, s.model, s.speed, c}
}

func (s *codexState) record(r codexRequest) event {
	u := r.usage
	return event{Record: Record{At: r.at, Thread: s.thread, Model: r.model, Input: u[input] - u[cached] - u[written],
		CacheRead: u[cached], CacheWrite: u[written], Output: u[output], Reasoning: u[reasoning]}, Speed: r.speed}
}

func (s *codexState) advance(c counts, at time.Time) {
	if s.baseline != nil {
		c = plus(*s.baseline, c)
	}
	s.baseline = &c
	if at.After(s.baselineAt) {
		s.baselineAt = at
	}
}

func (s *codexState) rebase(c *counts, at time.Time) {
	s.baseline, s.pending = c, nil
	if at.After(s.baselineAt) {
		s.baselineAt = at
	}
	if c[input]+c[output] == 0 {
		s.startAt = time.Time{}
	}
}

var markers = [][]byte{[]byte(`"session_meta"`), []byte(`"turn_context"`), []byte(`"thread_settings_applied"`), []byte(`"token_usage_record"`), []byte(`"token_count"`)}

func (s *codexState) parse(line []byte) ([]event, bool) {
	relevant := false
	for _, marker := range markers {
		if bytes.Contains(line, marker) {
			relevant = true
			break
		}
	}
	if !relevant {
		return nil, false
	}
	var row struct {
		Type      string
		Timestamp time.Time
		Payload   struct {
			Type, ID, Model string
			SessionID       string  `json:"session_id"`
			ForkID          *string `json:"forked_from_id"`
			Source          json.RawMessage
			ResponseID      string `json:"response_id"`
			ThreadID        string `json:"thread_id"`
			Usage           json.RawMessage
			Settings        *struct {
				Tier string `json:"service_tier"`
			} `json:"thread_settings"`
			Info *struct {
				Last       json.RawMessage `json:"last_token_usage"`
				Cumulative json.RawMessage `json:"total_token_usage"`
			}
		}
	}
	if json.Unmarshal(line, &row) != nil {
		return nil, true
	}
	p := row.Payload
	at := row.Timestamp
	switch row.Type {
	case "session_meta":
		if !s.meta {
			s.meta, s.thread = true, p.ID
			if s.thread == "" {
				s.thread = p.SessionID
			}
			var src struct {
				Subagent struct {
					Spawn struct {
						Parent *string `json:"parent_thread_id"`
					} `json:"thread_spawn"`
				}
			}
			_ = json.Unmarshal(p.Source, &src)
			s.fork, s.anchor = !at.IsZero() && (p.ForkID != nil || src.Subagent.Spawn.Parent != nil), at
		}
		return nil, false
	case "turn_context":
		s.ledger = false
		if p.Model != "" {
			s.model = p.Model
		}
		return nil, false
	}
	if p.Type == "thread_settings_applied" && p.Settings != nil {
		s.speed = p.Settings.Tier
		if s.speed == "fast" {
			s.speed = "priority"
		}
		return nil, false
	}
	if at.IsZero() || s.model == "" {
		return nil, false
	}
	isRequest := row.Type == "token_usage_record"
	if !isRequest && (p.Type != "token_count" || p.Info == nil) {
		return nil, false
	}
	// Modern request ledgers name the thread that spent the tokens. A
	// real child request can complete inside the legacy fork-copy burst.
	if isRequest && p.ResponseID != "" && p.ThreadID != "" && s.thread != "" {
		if p.ThreadID != s.thread {
			s.ledger = true // its following context snapshot is also a copy
			return nil, false
		}
		s.fork = false
	}
	copy := false
	if s.fork {
		if at.Sub(s.anchor) < time.Second {
			copy, s.anchor = true, at
		} else {
			s.fork, s.last = false, nil
		}
	}
	if isRequest {
		c := readCounts(p.Usage)
		if c == nil {
			return nil, true
		}
		if copy {
			// An identified request on a legacy ledger lacks the spending thread.
			// Keep stable fork suppression and show the gap on this date.
			return nil, p.ResponseID != "" && p.ThreadID == ""
		}
		r := s.request(at, *c)
		s.ledger = p.ResponseID != ""
		if !s.ledger {
			s.pending = append(s.pending, r)
			return nil, false
		}
		var rows []event
		for _, pending := range s.pending {
			s.advance(pending.usage, at)
			rows = append(rows, s.record(pending))
		}
		s.pending = nil
		s.advance(*c, at)
		record := s.record(r)
		record.Key = identity(s.thread, p.ResponseID)
		return append(rows, record), false
	}

	last := readCounts(p.Info.Last)
	hasCumulative := len(p.Info.Cumulative) > 0 && !bytes.Equal(p.Info.Cumulative, []byte("null"))
	cumulative := readCounts(p.Info.Cumulative)
	if copy {
		if cumulative != nil {
			s.rebase(cumulative, at)
		} else if !hasCumulative && last != nil && (s.last == nil || *s.last != *last) {
			s.advance(*last, at)
		}
		s.last = last
		return nil, false
	}
	if s.ledger {
		if cumulative != nil {
			s.rebase(cumulative, at)
		}
		return nil, false
	}
	prev, prevAt, pending := s.baseline, s.baselineAt, s.pending
	if cumulative != nil {
		s.rebase(cumulative, at)
	}
	if last == nil || (hasCumulative && cumulative == nil) {
		return nil, true
	}
	if last[input]+last[output] == 0 {
		s.last = nil
		return nil, false
	}
	if cumulative != nil && prev != nil && *prev == *cumulative {
		return nil, false
	}
	if last[total] != last[input]+last[output] {
		return nil, true
	}

	var records []event
	partial := false
	if cumulative == nil {
		if s.last != nil && *s.last == *last {
			return nil, false
		}
		s.advance(*last, at)
	} else {
		restart := *cumulative == *last
		if restart && at.Equal(s.startAt) && s.start == *last {
			s.baseline = prev
			if prevAt.IsZero() {
				s.baselineAt = prevAt
			}
			return nil, false
		}
		lowered := false
		if prev != nil {
			for i := range *prev {
				if cumulative[i] < prev[i] {
					lowered = true
					break
				}
			}
		}
		rewound := lowered && !prevAt.IsZero() && at.After(prevAt)
		reconciled := false
		if prev == nil || rewound {
			reconciled = minus(*cumulative, *last).valid()
		} else {
			reconciled = minus(*cumulative, *prev) == *last
		}
		if !restart && !reconciled {
			var sum counts
			for _, r := range pending {
				sum = plus(sum, r.usage)
			}
			if prev == nil || len(pending) == 0 || minus(*cumulative, *prev) != sum || !minus(pending[len(pending)-1].usage, *last).valid() {
				if !prevAt.IsZero() && (at.Before(prevAt) || at.Equal(prevAt) && lowered && cumulative[input]+cumulative[output] > 0) {
					s.baseline, s.pending = prev, pending
				}
				return nil, true
			}
			tail := len(pending) - 1
			pending[tail].usage = minus(pending[tail].usage, *last)
			for _, r := range pending {
				if r.usage[input]+r.usage[output] > 0 {
					records = append(records, s.record(r))
				}
			}
		} else if !restart && rewound && len(pending) > 0 {
			partial = len(pending) > 1 || pending[0].usage != *last
		}
		if restart {
			s.startAt, s.start = at, *last
		}
	}
	s.last = last
	return append(records, s.record(s.request(at, *last))), partial
}
