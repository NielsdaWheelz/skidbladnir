package gateway

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	"github.com/coder/websocket"
)

type lifecycleManagedPage struct {
	target  api.LiveTarget
	session sessions.Session
	actor   api.ReviewTarget
}

type lifecycleManagedPageKey struct{}

func lifecycleDimension(header http.Header, name string) (int, bool) {
	values := header.Values(name)
	if len(values) != 1 {
		return 0, false
	}
	value, err := strconv.Atoi(values[0])
	return value, err == nil && strconv.Itoa(value) == values[0]
}

func (g *Gateway) openLifecycleTerminal(w http.ResponseWriter, r *http.Request) {
	headers := r.Header.Values(terminal.TargetHeader)
	protocols := r.Header.Values("Sec-WebSocket-Protocol")
	columns, columnsOK := lifecycleDimension(r.Header, terminal.ColumnsHeader)
	rows, rowsOK := lifecycleDimension(r.Header, terminal.RowsHeader)
	if len(headers) != 1 || len(protocols) != 1 || protocols[0] != terminal.PaneProtocol && protocols[0] != terminal.TouchProtocol ||
		!columnsOK || !rowsOK || !terminal.ValidSize(columns, rows) {
		writeError(w, errorInvalidRequest)
		return
	}
	admit, cancelAdmit := context.WithTimeout(r.Context(), terminalStartupTimeout)
	defer cancelAdmit()
	target, ok := g.admitLifecycleVisit(w, r.WithContext(admit))
	if !ok {
		return
	}
	bound, ok := target.BindingTarget()
	if !ok {
		writeError(w, errorInvalidRequest)
		return
	}
	var binding terminal.Binding
	switch b := target.Binding.(type) {
	case api.OwnedBinding:
		binding = terminal.OwnedBinding(b.Generation)
	case api.ImportedBinding:
		binding = terminal.ImportedBinding(b.Birth)
	}
	visit, err := g.sessions.AdmitTerminal(admit, bound.TmuxID, bound.IdentityToken, bound.PaneID, binding)
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	w.Header().Set(terminal.TargetHeader, headers[0])
	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: protocols, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		w.(*trackedResponseWriter).errorCode = errorInvalidRequest.Code
		return
	}
	connection.SetReadLimit(-1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	live := g.register(r.Context().Value(deviceContextKey{}).(string), bound.TmuxID, bound.IdentityToken, cancel)
	if live == nil {
		writeTerminalErrorAndClose(r.Context(), connection, terminal.ErrorReconnectRequired)
		return
	}
	var cleanupErr error
	defer func() { g.unregister(live, cleanupErr) }()
	cleanupErr = g.runTerminal(ctx, connection, visit, terminal.Resize{Columns: columns, Rows: rows}, protocols[0] == terminal.TouchProtocol)
}

func (g *Gateway) admitLifecycleVisit(w http.ResponseWriter, r *http.Request) (api.LiveTarget, bool) {
	headers := r.Header.Values(terminal.TargetHeader)
	if len(headers) != 1 {
		writeError(w, errorInvalidRequest)
		return api.LiveTarget{}, false
	}
	ref, err := api.DecodeLifecycleReference(headers[0])
	target, ok := ref.(api.LiveTarget)
	if err != nil || !ok || string(target.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return api.LiveTarget{}, false
	}
	current, err := g.lifecycle.Target(r.Context(), target.Address.Instance)
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, lifecycle.ErrEnded):
		writeError(w, errorSessionNotFound)
	case errors.Is(err, lifecycle.ErrPendingBinding):
		writeError(w, apiError{api.Error{Code: "InstancePending", Message: err.Error()}, http.StatusServiceUnavailable})
		return api.LiveTarget{}, false
	case errors.Is(err, lifecycle.ErrBinding), err == nil && target != current:
		writeError(w, errorSessionIdentityMismatch)
	case err != nil:
		writeError(w, errorInternal)
	default:
		return target, true
	}
	return api.LiveTarget{}, false
}

func (g *Gateway) openLifecycleManagedView(w http.ResponseWriter, r *http.Request) {
	target, ok := g.admitLifecycleVisit(w, r)
	if !ok {
		return
	}
	binding, managed := target.Binding.(api.ManagedBinding)
	input, ok := decodeJSON[api.ReviewPageRequest](w, r)
	if !ok {
		return
	}
	if !managed || !validPageRequest(input) || input.Target != (api.Target{ConversationID: binding.Conversation}) ||
		input.Kind != "conversation" && input.Kind != "edits" || input.AttachmentPreview != nil ||
		input.CompleteSource && input.FileRevision != "" && r.Header.Get("Accept") != "text/html" {
		writeError(w, errorInvalidRequest)
		return
	}
	if input.Epoch != "" && input.Epoch != binding.Epoch {
		reviewError(w, review.ErrStale)
		return
	}
	conversation, err := g.lifecycle.Writer(r.Context(), target.Address.Instance)
	if err != nil || conversation.Thread != binding.Conversation || conversation.Account != binding.Account.Scope() ||
		input.Conversation != nil && (!input.Conversation.MatchesAccount(conversation.Provider, conversation.Account) ||
			input.Conversation.Thread != conversation.Thread) {
		reviewError(w, review.ErrStale)
		return
	}
	session, err := g.sessions.ResolveLifecycleManaged(r.Context(), conversation)
	if err != nil {
		writeError(w, errorReviewSourceOffline)
		return
	}
	actor, err := g.agents.ReviewTarget(g.machine.String(), session)
	if err != nil || actor.Account != binding.Account.Scope() || actor.Thread != binding.Conversation {
		reviewError(w, review.ErrStale)
		return
	}
	input.Epoch = binding.Epoch
	input.Conversation = &conversation
	ctx := context.WithValue(r.Context(), lifecycleManagedPageKey{}, lifecycleManagedPage{target, session, actor})
	g.openManagedView(w, r.WithContext(ctx), input, sessions.TerminalTarget{})
}

func (g *Gateway) readLifecycleCurrent(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	cursor := query["cursor"]
	if err != nil || len(query) != 0 && (len(query) != 1 || len(cursor) != 1 || cursor[0] == "") {
		writeError(w, errorInvalidRequest)
		return
	}
	page, err := g.current.Snapshot(r.Context(), g.lifecycle.Capabilities().Enrollment, query.Get("cursor"))
	switch {
	case errors.Is(err, sessions.ErrCurrentCursor):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrCurrentCursorExpired):
		writeError(w, apiError{api.Error{Code: "CurrentSnapshotExpired", Message: "The session list changed. Reload this host."}, http.StatusConflict})
	case errors.Is(err, sessions.ErrCurrentBusy):
		writeError(w, apiError{api.Error{Code: "CurrentSnapshotBusy", Message: "The session list is busy. Try again shortly."}, http.StatusServiceUnavailable})
	case err != nil:
		writeError(w, errorInternal)
	default:
		if len(cursor) == 0 {
			capabilities := g.lifecycle.Capabilities()
			page.Authority = &capabilities
			profiles, levels := g.sessions.LaunchProfiles()
			for _, profile := range profiles {
				page.Profiles = append(page.Profiles, apiProfile(profile, levels))
			}
		}
		writeJSONWithin(w, http.StatusOK, page, api.CurrentPageBytes, &errorRequestTooLarge)
	}
}

// runLifecycleCurrent is owned by the service context, independent of clients'
// watch connections. A newer committed view outranks a delayed runtime sample.
func (g *Gateway) runLifecycleCurrent(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	firstInput := lifecycle.NativeFirstInputService{Store: g.lifecycle, Runtime: g.sessions}
	var previousError string
	for ctx.Err() == nil {
		sample, cancel := context.WithTimeout(ctx, time.Second)
		err := g.reconcileLifecycleCurrent(sample)
		cancel()
		inspectInput, cancelInput := context.WithTimeout(ctx, time.Second)
		err = errors.Join(err, firstInput.Reconcile(inspectInput))
		cancelInput()
		if err != nil && ctx.Err() == nil {
			if message := err.Error(); message != previousError {
				g.logger.Warn("Current.ReconciliationFailed", "error", message)
				previousError = message
			}
		} else {
			previousError = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (g *Gateway) reconcileLifecycleCurrent(ctx context.Context) error {
	revision, existing, err := g.lifecycle.ReadCurrent(ctx)
	if err != nil {
		return err
	}
	inventory, sampleErr := g.sessions.ObserveCurrentNative(ctx)
	authority := g.lifecycle.Capabilities()
	var rows []api.CurrentRow
	observed := make(map[api.SessionBinding]bool)
	appendObserved := func(row api.CurrentRow) {
		if _, valid := row.Target.BindingTarget(); valid {
			observed[row.Target.Binding] = true
			rows = append(rows, row)
		} else {
			g.logger.Debug("Current.InvalidNativeBinding", "session", row.Name)
		}
	}
	for _, session := range inventory.Sessions {
		session = g.agents.ObserveNativeStatus(ctx, session)
		display := apiSession(session, api.ScreenStatusProtocol)
		row := api.CurrentRow{
			Target: api.LiveTarget{Address: api.LiveAddress{Enrollment: authority.Enrollment, Host: authority.Host}},
			Name:   display.TmuxName, Group: display.Group, Workspace: display.CWD, Status: &display.TerminalStatus,
			ObservedAt: inventory.ObservedAt, Display: &display,
		}
		if display.Open.Kind == "direct" && display.Open.Target != nil {
			owned := api.NewOwnedBinding(*display.Open.Target, "")
			row.Target.Binding = api.ImportedBinding{Server: owned.Server, Session: owned.Session, Pane: owned.Pane, Birth: display.Open.Target.Root}
			appendObserved(row)
		}
		for _, pane := range session.RawPanes {
			if display.Open.Kind == "managed" && pane.PaneID == session.ActivePaneID {
				continue
			}
			native := row
			native.Target.Binding = api.NewOwnedBinding(api.Target{TmuxID: session.TmuxID, IdentityToken: session.IdentityToken, PaneID: pane.PaneID}, pane.Generation)
			appendObserved(native)
		}
	}
	if sampleErr == nil {
		if err := g.lifecycle.ReconcileCurrentNative(ctx, revision, rows); err != nil {
			return err
		}
	}
	for _, row := range existing {
		if _, native := row.Target.BindingTarget(); !native || observed[row.Target.Binding] {
			continue
		}
		proof, err := g.sessions.ObserveNativeExit(ctx, row.Target.Binding)
		if err != nil {
			sampleErr = errors.Join(sampleErr, err)
			continue
		}
		if proof != "" {
			sampleErr = errors.Join(sampleErr, g.lifecycle.RecordObservedExit(ctx, row.Target, proof))
		}
	}
	return sampleErr
}

func (g *Gateway) watchLifecycleCurrent(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	live := g.register(r.Context().Value(deviceContextKey{}).(string), "", "", cancel)
	if live == nil {
		writeError(w, errorUnauthenticated)
		return
	}
	defer g.unregister(live, nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	controller := http.NewResponseController(w)
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	var sent api.CurrentRevision
	for ctx.Err() == nil {
		if _, err := g.fleet.Authenticate(r); err != nil {
			return
		}
		revision, changed := g.current.Watch()
		_ = controller.SetWriteDeadline(time.Now().Add(terminalWriteTimeout))
		if revision != sent {
			if _, err := fmt.Fprintf(w, "event: revision\ndata: {\"epoch\":\"%s\",\"revision\":%d}\n\n", revision.Epoch, revision.Revision); err != nil {
				return
			}
			sent = revision
		} else if _, err := fmt.Fprint(w, ": current\n\n"); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ping.C:
		}
	}
}
