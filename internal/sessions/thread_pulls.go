package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

type ThreadPullRequestQuery struct {
	History   bool                     `json:"history,omitempty"`
	Cursor    string                   `json:"cursor,omitempty"`
	Query     string                   `json:"query,omitempty"`
	Selection *api.PullWatchSelection  `json:"selection,omitempty"`
	Event     string                   `json:"event,omitempty"`
	Thread    string                   `json:"thread"`
	ID        string                   `json:"id,omitempty"`
	Operation string                   `json:"operation,omitempty"`
	Reference string                   `json:"reference,omitempty"`
	URL       string                   `json:"url,omitempty"`
	Until     string                   `json:"until,omitempty"`
	Snapshot  *api.PullRequestContext  `json:"snapshot,omitempty"`
	Refresh   []api.PullRequestContext `json:"refresh,omitempty"`

	ExpectedRevision *string `json:"expectedRevision,omitempty"`
}

type ThreadPullRequestLinks struct {
	NextCursor    string                      `json:"nextCursor,omitempty"`
	InvalidCursor bool                        `json:"invalidCursor,omitempty"`
	Sources       []api.PullWatchSource       `json:"sources,omitempty"`
	Linked        []api.ThreadPullRequestLink `json:"linked"`
	Recorded      bool                        `json:"recorded,omitempty"`
	Conflict      bool                        `json:"conflict,omitempty"`
}

func (m *Manager) ThreadPullRequests(ctx context.Context, query ThreadPullRequestQuery) (out ThreadPullRequestLinks, err error) {
	if !api.ValidUUID(query.Thread) {
		return out, ErrRetainedUnavailable
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "pullRequests": query})
	if err != nil {
		return out, err
	}
	if err = m.readConversationCatalog(ctx, data, &out); err == nil && out.Linked == nil {
		err = ErrRetainedUnavailable
	}
	return
}

type PullWatchTarget struct {
	LastEvent  string            `json:"lastEvent,omitempty"`
	Versions   map[string]string `json:"versions,omitempty"`
	URL        string            `json:"url"`
	Generation string            `json:"generation"`
	Before     json.RawMessage   `json:"before"`
}

type PullWatchAdvance struct {
	PullWatchTarget
	Next     json.RawMessage         `json:"next"`
	Snapshot *api.PullRequestContext `json:"snapshot,omitempty"`
	Kinds    []string                `json:"kinds,omitempty"`
	Remarks  []api.PullWatchRemark   `json:"remarks,omitempty"`
	Ended    bool                    `json:"ended,omitempty"`
}

type PullWatchNotice struct {
	ID       string                     `json:"id"`
	Text     string                     `json:"text"`
	Delivery *api.ReviewDeliveryRequest `json:"delivery,omitempty"`
}

type PullWatchOwner struct {
	Thread  string            `json:"thread"`
	CWD     string            `json:"cwd"`
	Settled bool              `json:"settled"`
	Links   []PullWatchTarget `json:"links"`
	Pending []PullWatchNotice `json:"pending"`
}

type PullWatchCommand struct {
	Operation string                     `json:"operation"`
	Thread    string                     `json:"thread,omitempty"`
	After     string                     `json:"after,omitempty"`
	ID        string                     `json:"id,omitempty"`
	At        string                     `json:"at,omitempty"`
	Text      string                     `json:"text,omitempty"`
	Updates   []PullWatchAdvance         `json:"updates,omitempty"`
	Delivery  *api.ReviewDeliveryRequest `json:"delivery,omitempty"`
	Previous  *api.ReviewDeliveryRequest `json:"previous,omitempty"`
	Receipt   *api.ReviewReceipt         `json:"receipt,omitempty"`
}

type PullWatchPage struct {
	Candidates []PullWatchOwner  `json:"candidates"`
	Pending    []PullWatchNotice `json:"pending"`
	Next       string            `json:"next"`
}

func (m *Manager) PullWatch(ctx context.Context, query PullWatchCommand) (out PullWatchPage, err error) {
	if query.Operation != "list" && !api.ValidUUID(query.Thread) {
		return out, ErrRetainedUnavailable
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "pullWatch": query})
	if err != nil {
		return out, err
	}
	// The complete observation must reach one SQLite transaction, even when
	// previews or equal-timestamp ids span several private catalog pages.
	// Compact JSON has no literal newline, so keep the pages as raw UTF-8
	// bytes (a page boundary may fall inside a code point).
	var pages bytes.Buffer
	for len(data) != 0 {
		n := min(len(data), api.RequestBodyLimit-1)
		pages.Write(data[:n])
		pages.WriteByte('\n')
		data = data[n:]
	}
	command := exec.CommandContext(ctx, m.workerExecutable, "--pull-watch-catalog", managedworker.ResultDirectory(filepath.Dir(m.recovery.path)), m.recovery.machine.String())
	command.Stdin = &pages
	command.WaitDelay = time.Second
	reply, err := command.Output()
	if err != nil {
		return out, ErrRetainedUnavailable
	}
	var document bytes.Buffer
	for len(reply) != 0 {
		page, rest, ok := bytes.Cut(reply, []byte{'\n'})
		if !ok || len(page) == 0 || len(page) >= 256<<10 {
			return out, ErrRetainedUnavailable
		}
		document.Write(page)
		reply = rest
	}
	if json.Unmarshal(document.Bytes(), &out) != nil {
		return out, ErrRetainedUnavailable
	}
	return out, nil
}
