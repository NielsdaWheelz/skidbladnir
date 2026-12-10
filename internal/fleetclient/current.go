package fleetclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

// CurrentRoute distinguishes a new enrollment or pinned origin from an old
// watch even when the user-visible machine label and handle stayed the same.
func (client *Client) CurrentRoute(handle string) string {
	peer, _ := client.peerByMachine(handle)
	return peer.route
}

type CurrentWatch struct {
	body   io.ReadCloser
	scan   *bufio.Scanner
	cancel context.CancelFunc
	idle   *time.Timer
}

const currentWatchIdle = 45 * time.Second // the gateway sends a heartbeat every 15 seconds

// The previous gateway rejects unknown paths with 400 InvalidRequest. On a
// fixed, well-formed current endpoint this and a missing route require an update.
func currentEndpointFailure(status int, failure *Failure) *Failure {
	if status == http.StatusNotFound || status == http.StatusBadRequest && failure.Code == "InvalidRequest" {
		return Failed("LifecycleProtocolMismatch", "not_sent").Error
	}
	return failure
}

func (client *Client) OpenCurrentWatch(ctx context.Context, machine string) (*CurrentWatch, error) {
	target, ok := client.peerByMachine(machine)
	if !ok {
		return nil, Failed("machine_unknown", "not_sent").Error
	}
	ctx, cancel := context.WithCancel(ctx)
	idle := time.AfterFunc(currentWatchIdle, cancel)
	const path = "/v2/current/watch"
	response, failure := client.openResponse(ctx, target, "current-watch", wireRoute{method: http.MethodGet, path: path, status: http.StatusOK}, nil, "text/event-stream")
	if failure != nil {
		idle.Stop()
		cancel()
		return nil, failure
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || response.StatusCode != http.StatusOK || media != "text/event-stream" {
		defer cancel()
		defer idle.Stop()
		defer response.Body.Close()
		if body, err := io.ReadAll(io.LimitReader(response.Body, MaximumControlBytes)); err == nil {
			if failure := decodeFailure("current-watch", body, "not_sent", machine); failure != nil {
				return nil, currentEndpointFailure(response.StatusCode, failure)
			}
		}
		return nil, currentEndpointFailure(response.StatusCode, Failed("protocol_error", "not_sent").Error)
	}
	scan := bufio.NewScanner(response.Body)
	scan.Buffer(make([]byte, 256), 1024)
	return &CurrentWatch{body: response.Body, scan: scan, cancel: cancel, idle: idle}, nil
}

func (w *CurrentWatch) Close() error {
	w.idle.Stop()
	w.cancel()
	return w.body.Close()
}

func (w *CurrentWatch) Next() (revision api.CurrentRevision, err error) {
	for w.scan.Scan() {
		w.idle.Reset(currentWatchIdle)
		line := w.scan.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if line != "event: revision" || !w.scan.Scan() {
			break
		}
		data, ok := strings.CutPrefix(w.scan.Text(), "data: ")
		if !ok || json.Unmarshal([]byte(data), &revision) != nil || !api.ValidUUID(revision.Epoch) || !w.scan.Scan() || w.scan.Text() != "" {
			break
		}
		return revision, nil
	}
	return revision, errors.Join(io.ErrUnexpectedEOF, w.scan.Err())
}

// CurrentPeer opens one enrolled host's bounded current snapshot. Pages from
// a different host, enrollment, epoch or revision never reach the UI.
func (client *Client) CurrentPeer(ctx context.Context, machine string) Result {
	target, ok := client.peerByMachine(machine)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		peer, failure := client.readCurrentPeer(ctx, target, target.enrollment)
		if target.route != client.CurrentRoute(machine) {
			return Failed("authority_changed", "not_sent")
		}
		if failure == nil {
			return success(peer)
		}
		if failure.Code != "CurrentSnapshotExpired" || attempt != 0 {
			return Result{Error: failure}
		}
	}
	return Failed("unavailable", "not_sent")
}

func (client *Client) readCurrentPeer(ctx context.Context, target peer, enrollment string) (Peer, *Failure) {
	peer := Peer{Machine: target.Machine, Label: target.Label, OK: true, Sessions: []Session{}}
	var authority api.HostCapabilities
	var revision api.CurrentRevision
	var last api.RecoverySessionID
	var cursor string
	instances := make(map[api.InstanceID]bool)
	for {
		path := "/v2/current"
		if cursor != "" {
			path += "?cursor=" + url.QueryEscape(cursor)
		}
		body, failure := client.exchange(ctx, target, "current", wireRoute{method: http.MethodGet, path: path, status: http.StatusOK}, nil, api.CurrentPageBytes)
		if failure != nil {
			if cursor == "" {
				failure = currentEndpointFailure(failure.HTTPStatus, failure)
			}
			return Peer{}, failure
		}
		var page api.CurrentPage
		if json.Unmarshal(body, &page) != nil || page.Rows == nil || len(page.Rows) > api.CurrentPageRows || page.ObservedAt.IsZero() {
			return Peer{}, Failed("protocol_error", "not_sent").Error
		}
		if cursor == "" {
			if page.Authority == nil {
				return Peer{}, Failed("protocol_error", "not_sent").Error
			}
			if page.Authority.Protocol != api.LifecycleProtocol || page.CurrentProtocol != api.CurrentProtocol {
				return Peer{}, Failed("LifecycleProtocolMismatch", "not_sent").Error
			}
			if page.Authority.Host != target.Machine ||
				!api.ValidEnrollment(page.Authority.Enrollment) || enrollment != "" && page.Authority.Enrollment != enrollment ||
				!api.ValidUUID(string(page.Authority.StoreIncarnation)) || !api.ValidUUID(page.Epoch) {
				return Peer{}, Failed("MachineIdentityMismatch", "not_sent").Error
			}
			authority, revision, peer.Profiles, peer.ObservedAt = *page.Authority, page.CurrentRevision, page.Profiles, page.ObservedAt
			if peer.Profiles == nil {
				peer.Profiles = []api.Profile{}
			}
		} else if page.Authority != nil || page.CurrentProtocol != "" || page.CurrentRevision != revision || !peer.ObservedAt.Equal(page.ObservedAt) {
			return Peer{}, Failed("protocol_error", "not_sent").Error
		}
		for _, row := range page.Rows {
			if row.Slot.SessionID <= last {
				return Peer{}, Failed("protocol_error", "not_sent").Error
			}
			last = row.Slot.SessionID
			if row.State.Kind != "open" {
				if _, err := group.Parse(row.Group); err != nil {
					return Peer{}, Failed("protocol_error", "not_sent").Error
				}
				peer.Pending = append(peer.Pending, row)
				continue
			}
			live := *row.State.Target
			addr := live.Address
			if addr.Host != authority.Host || addr.Enrollment != authority.Enrollment || instances[addr.Instance] {
				return Peer{}, Failed("protocol_error", "not_sent").Error
			}
			instances[addr.Instance] = true
			session, ok := currentSession(row, live)
			if !ok {
				return Peer{}, Failed("protocol_error", "not_sent").Error
			}
			session.Slot, session.Readiness, session.Surface, session.Scope = &row.Slot, row.State.Readiness, row.State.Surface, row.Scope
			session.LiveTargets = []api.LiveTarget{live}
			peer.Sessions = append(peer.Sessions, session)
		}
		if page.Next == "" {
			break
		}
		if len(page.Rows) == 0 || page.Next == cursor {
			return Peer{}, Failed("CurrentSnapshotExpired", "not_sent").Error
		}
		cursor = page.Next
	}
	slices.SortFunc(peer.Sessions, CompareSessions)
	for i := range peer.Sessions {
		row := &peer.Sessions[i]
		if len(row.LiveTargets) == 1 {
			if ref, err := api.EncodeLifecycleReference(row.LiveTargets[0]); err == nil {
				row.CloseRef = "s2c." + string(authority.StoreIncarnation) + "." + ref
			}
		}
	}
	peer.Current, peer.LifecycleAuthority, peer.ReceivedAt = &revision, &authority, time.Now()
	return peer, nil
}

func currentSession(row api.CurrentRow, target api.LiveTarget) (Session, bool) {
	session, ok := decodeCurrentDisplay(row, target)
	if !ok {
		return Session{}, false
	}
	if a := row.ManagedAgent; a != nil && session.Open.Kind == "managed" &&
		a.PaneID == "" && a.Profile != "" && a.SessionProtocol == api.ManagedSessionProtocol &&
		api.ValidPeerForeground(api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}) {
		session.Selection, session.LaunchProfile = a.Selection, a.Profile
	}
	session.Parent, session.Revision, session.ParentUnresolved = nil, row.ParentRevision, row.ParentUnresolved
	session.Family, session.Detached = row.Family, row.Detached
	if parent := row.Parent; parent != nil {
		if !parent.Valid() {
			return Session{}, false
		}
		if binding, managed := parent.Binding.(api.ManagedBinding); managed {
			session.Parent = &api.SessionRef{Machine: parent.Address.Host, ConversationID: binding.Conversation}
		} else if t, native := parent.BindingTarget(); native {
			ref := t.SessionRef(parent.Address.Host)
			session.Parent = &ref
		}
	}
	return session, true
}

func decodeCurrentDisplay(row api.CurrentRow, target api.LiveTarget) (Session, bool) {
	if row.Display != nil {
		session, ok := clientSession(*row.Display, target.Address.Host)
		if !ok {
			return Session{}, false
		}
		if native, ok := RawTerminalForLive(target); ok {
			if !session.HasTerminal(native) {
				return Session{}, false
			}
			if native.Root == "" {
				session.RawPanes = slices.DeleteFunc(session.RawPanes, func(p api.RawPane) bool { return p.PaneID != native.PaneID || p.Generation != native.Generation })
				session.Foreground = session.RawPanes[0].Foreground
				if session.ActivePaneID != native.PaneID {
					session.Agent, session.Connection = nil, nil
				}
				session.Ref, session.ActivePaneID = native.cliRef(), native.PaneID
				session.TerminalHandle = session.Ref.Handle()
				if session.Open.Kind == "choosePane" || session.Open.Kind == "terminal" {
					session.Open = api.SessionOpen{Kind: "terminal", PaneID: native.PaneID, Generation: native.Generation}
				}
			}
			return session, true
		}
		managed, ok := target.Binding.(api.ManagedBinding)
		return session, ok && session.Ref.ConversationID == managed.Conversation
	}
	label, err := group.Parse(row.Group)
	if err != nil {
		return Session{}, false
	}
	status := api.UnknownStatus(api.ReasonNativeUnobserved)
	if row.Status != nil && row.Status.Valid() {
		status = *row.Status
	}
	session := Session{Name: row.Name, NameMode: string(api.NameAutomatic), CWD: row.Workspace, Group: label, TerminalStatus: status}
	if native, ok := RawTerminalForLive(target); ok {
		session.Ref, session.ActivePaneID = native.cliRef(), native.PaneID
		if native.Root != "" {
			target := native.Reference.Target()
			session.Open = api.SessionOpen{Kind: "direct", Target: &target}
		} else {
			session.Open = api.SessionOpen{Kind: "terminal", PaneID: native.PaneID, Generation: native.Generation}
			session.RawPanes = []api.RawPane{{PaneID: native.PaneID, Generation: native.Generation, CWD: row.Workspace}}
		}
	} else if managed, ok := target.Binding.(api.ManagedBinding); ok {
		session.Ref = Ref{Reference{Machine: target.Address.Host, ConversationID: managed.Conversation}}
		target := session.Ref.Reference.Target()
		session.Open = api.SessionOpen{Kind: "managed", Target: &target}
	} else {
		return Session{}, false
	}
	session.TerminalHandle = session.Ref.Handle()
	return session, true
}

// WithoutClosedTargets removes only the bindings proved gone by a receipt.
// The next host observation supplies current display metadata for survivors.
func (row Session) WithoutClosedTargets(closed []api.LiveTarget) (Session, bool) {
	if !slices.ContainsFunc(row.LiveTargets, func(t api.LiveTarget) bool { return slices.Contains(closed, t) }) {
		return row, true
	}
	var terminals []RawTerminalTarget
	row.LiveTargets = slices.DeleteFunc(slices.Clone(row.LiveTargets), func(t api.LiveTarget) bool {
		if !slices.Contains(closed, t) {
			return false
		}
		if native, ok := RawTerminalForLive(t); ok {
			terminals = append(terminals, native)
		}
		return true
	})
	if len(row.LiveTargets) == 0 {
		return Session{}, false
	}
	row.CloseRef = ""
	active := RawTerminalTarget{Reference: row.Ref.Reference, Generation: row.Ref.Generation}
	if active.Generation == "" {
		if row.Open.PaneID == active.PaneID {
			active.Generation = row.Open.Generation
		} else if i := slices.IndexFunc(row.RawPanes, func(p api.RawPane) bool { return p.PaneID == active.PaneID }); i >= 0 {
			active.Generation = row.RawPanes[i].Generation
		}
	}
	row.RawPanes = slices.DeleteFunc(slices.Clone(row.RawPanes), func(p api.RawPane) bool {
		target := row.RawTerminal(p)
		return slices.ContainsFunc(terminals, target.RefersTo)
	})
	if slices.ContainsFunc(terminals, active.RefersTo) {
		next, ok := decodeCurrentDisplay(api.CurrentRow{}, row.LiveTargets[0])
		if ok {
			row.Ref, row.Open, row.ActivePaneID, row.TerminalHandle = next.Ref, next.Open, next.ActivePaneID, next.TerminalHandle
			row.Agent, row.unqualifiedAgent, row.Selection, row.TerminalStatus = nil, false, next.Selection, next.TerminalStatus
			if pane := slices.IndexFunc(row.RawPanes, func(p api.RawPane) bool { return p.PaneID == next.ActivePaneID }); pane >= 0 {
				row.CWD, row.Foreground = row.RawPanes[pane].CWD, row.RawPanes[pane].Foreground
			} else {
				row.RawPanes = append(row.RawPanes, next.RawPanes...)
				row.CWD, row.Foreground = "", ""
			}
		}
	}
	return row, true
}

// ManagedLiveTarget identifies an application conversation already admitted by
// the current registry. A reader still needs its worker's epoch and peer proof.
func (row Session) ManagedLiveTarget() (api.LiveTarget, bool) {
	for _, target := range row.LiveTargets {
		if binding, managed := target.Binding.(api.ManagedBinding); managed && binding.Conversation == row.Ref.ConversationID {
			return target, true
		}
	}
	return api.LiveTarget{}, false
}

// ResolveRecovery submits exactly the saved selection under the observed host authority.
func (c *Client) ResolveRecovery(ctx context.Context, caps api.HostCapabilities, key api.OperationKey, slot api.RecoverySlotRef, conversation api.ReviewConversation) (api.LifecycleLaunchReceipt, error) {
	return c.PutLifecycleLaunch(ctx, caps, key, api.ResolveRecoveryCreate{SessionID: slot.SessionID, ExpectedRevision: slot.Revision,
		Saved: api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment, Conversation: conversation}})
}

func (c *Client) DiscardRecovery(ctx context.Context, caps api.HostCapabilities, key api.OperationKey, slot api.RecoverySlotRef) (api.LifecycleCloseResult, error) {
	return lifecycleJSON[api.LifecycleCloseResult](ctx, c, caps.Host, caps.Enrollment, http.MethodPut, "/v2/closes/"+key.String(), api.CloseCommand{Kind: api.DiscardRecovery, Pending: &slot})
}

func (s Session) RecoveryNotice() string {
	switch s.Readiness {
	case api.RecoveryNeedsChoice:
		return "would need a conversation choice"
	case api.RecoveryCannotOpen:
		return "recovery blocked"
	}
	return ""
}

func RecoveryLabel(state api.RecoveryCurrentState) string {
	switch state.Kind {
	case "choose":
		return "choose a conversation"
	case "opening":
		return "reopening…"
	case "unverified":
		return "opened terminal · conversation unverified"
	case "blocked":
		return "blocked · " + strings.ReplaceAll(state.Reason, "_", " ")
	}
	return ""
}
