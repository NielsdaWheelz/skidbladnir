package gateway

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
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
	visit, err := g.sessions.AdmitTerminal(admit, target)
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
	if raw := r.URL.RawQuery; raw != "" {
		store, ok := strings.CutPrefix(raw, "storeIncarnation=")
		if !ok || !api.ValidUUID(store) {
			writeError(w, errorInvalidRequest)
			return api.LiveTarget{}, false
		}
		if api.StoreIncarnation(store) != g.lifecycle.Incarnation() {
			writeError(w, errorSessionIdentityMismatch)
			return api.LiveTarget{}, false
		}
	}
	return g.admitLifecycleTarget(w, r)
}

func (g *Gateway) admitLifecycleTarget(w http.ResponseWriter, r *http.Request) (api.LiveTarget, bool) {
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
	page, err := g.current.Snapshot(r.Context(), g.lifecycle.Identity().Enrollment, query.Get("cursor"))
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
			page.Authority = &api.HostAdvertisement{HostIdentity: g.lifecycle.Identity(), Checkout: api.CheckoutProtocol}
			page.CurrentProtocol = api.CurrentProtocol
			profiles, levels := g.sessions.LaunchProfiles()
			for _, profile := range profiles {
				page.Profiles = append(page.Profiles, apiProfile(profile, levels))
			}
		}
		writeJSONWithin(w, http.StatusOK, page, api.CurrentPageBytes, &errorRequestTooLarge)
	}
}

// One sampler owns publication. Subscription hints coalesce while it is reading.
func (g *Gateway) runLifecycleCurrent(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	started := make(chan struct{})
	changed := make(chan struct{}, 1)
	maintenance := make(chan nativeCurrentSample, 1)
	recheck := make(chan struct{}, 1)
	var workers sync.WaitGroup
	var opening sync.Map
	workers.Go(func() {
		g.sessions.WatchNativePanes(ctx, started, changed, func(report string) {
			g.logger.Info("Terminal.CodexStatus", "server", report)
		})
	})
	// A late provider confirmation may need a catalog read and a pane census.
	// Its time budget is independent of live display and new recovery admissions.
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-recheck:
				if err := g.launches.ObserveRecoveryAttempts(ctx); err != nil && ctx.Err() == nil {
					g.logger.Debug("Recovery.LaunchObservationDeferred", "error", err)
				}
			}
		}
	})
	workers.Go(func() {
		firstInput := lifecycle.NativeFirstInputService{Store: g.lifecycle, Runtime: g.sessions}
		for {
			select {
			case <-ctx.Done():
				return
			case sample := <-maintenance:
				read, cancel := context.WithTimeout(ctx, time.Second)
				native, nativeErr := g.lifecycle.NativeRecoveryCandidates(read)
				managed, managedErr := g.lifecycle.ObserveManagedRecovery(read, g.sessions, false)
				cancel()
				reopen := func(ref api.RecoverySlotRef, loss *lifecycle.ManagedRecoveryLoss) {
					if _, active := opening.LoadOrStore(ref, struct{}{}); active {
						return
					}
					workers.Go(func() {
						defer opening.Delete(ref)
						attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
						defer cancel()
						if _, err := g.launches.ReopenRecovery(attempt, ref, loss); err != nil && ctx.Err() == nil {
							g.logger.Debug("Recovery.ReopenDeferred", "slot", ref.SessionID, "revision", ref.Revision, "error", err)
						}
					})
				}
				for _, ref := range native {
					reopen(ref, nil)
				}
				for _, loss := range managed {
					reopen(loss.Slot, &loss)
				}
				if err := errors.Join(nativeErr, managedErr); err != nil && ctx.Err() == nil {
					g.logger.Debug("Recovery.ReopenScanFailed", "error", err)
				}
				select {
				case recheck <- struct{}{}:
				default:
				}
				if err := errors.Join(g.maintainCurrentNative(ctx, sample), firstInput.Reconcile(ctx)); err != nil && ctx.Err() == nil {
					g.logger.Debug("Current.MaintenanceFailed", "error", err)
				}
			}
		}
	})
	defer workers.Wait()
	select {
	case <-ctx.Done():
		return
	case <-started:
	}
	var latest atomic.Pointer[nativeCurrentSample]
	var selection atomic.Pointer[sessions.RecoverySelectionBatch]
	recoveryWake := make(chan struct{}, 1)
	wake := func(signal chan<- struct{}) {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
	workers.Go(func() {
		hint := time.NewTicker(75 * time.Millisecond)
		defer hint.Stop()
		var files map[string]os.FileInfo
		var lastRead time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-hint.C:
			}
			sample := latest.Load()
			if sample == nil || len(sample.claude) == 0 {
				if !lastRead.IsZero() {
					g.current.PublishClaude(nil, time.Time{})
					files, lastRead = nil, time.Time{}
				}
				continue
			}
			current := make(map[string]os.FileInfo, len(sample.claude))
			for _, row := range sample.claude {
				profile, ok := g.sessions.Profile(row.Agent.Profile)
				if !ok {
					continue
				}
				path := agentruntime.ClaudeRegistryPath(map[string]string{"CLAUDE_CONFIG_DIR": profile.Home}, row.Agent.PID)
				if _, seen := current[path]; path != "" && !seen {
					current[path], _ = os.Lstat(path)
				}
			}
			changedFiles := !maps.EqualFunc(files, current, func(a, b os.FileInfo) bool {
				if a == nil || b == nil {
					return a == nil && b == nil
				}
				return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
			})
			now := time.Now()
			if !changedFiles && now.Sub(lastRead) < 2*time.Second {
				continue
			}
			files, lastRead = current, now
			read, cancel := context.WithTimeout(ctx, 2*time.Second)
			replaced := g.publishClaudeCurrent(read, sample)
			cancel()
			if replaced {
				wake(changed)
			}
		}
	})
	workers.Go(func() {
		tick := time.NewTicker(125 * time.Millisecond)
		defer tick.Stop()
		for ctx.Err() == nil {
			read, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			g.publishManagedCurrent(read)
			cancel()
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
	workers.Go(func() {
		sweep := time.NewTicker(30 * time.Second)
		defer sweep.Stop()
		var settlements sync.Map
		for {
			select {
			case <-ctx.Done():
				return
			case <-recoveryWake:
			case <-sweep.C:
			}
			read, cancel := context.WithTimeout(ctx, 5*time.Second)
			batch, jobs, err := g.lifecycle.ObserveRecovery(read, g.sessions)
			cancel()
			if err != nil && !errors.Is(err, lifecycle.ErrCurrentChanged) {
				if !errors.Is(err, lifecycle.ErrGated) && ctx.Err() == nil {
					g.logger.Debug("Recovery.ObservationFailed", "error", err)
				}
				continue
			}
			selection.Store(&batch)
			if sample := latest.Load(); sample != nil {
				detached := make(map[api.SessionBinding]bool)
				for _, row := range sample.existing {
					if binding, ok := row.Target.Binding.(api.OwnedBinding); ok {
						if _, found := sample.observed[binding]; !found && batch.OwnsRaw(binding) {
							detached[binding] = true
						}
					}
				}
				g.current.PublishDetached(detached)
			}
			for _, job := range jobs {
				key := job.Ref()
				if _, active := settlements.LoadOrStore(key, struct{}{}); active {
					continue
				}
				workers.Go(func() {
					defer settlements.Delete(key)
					if err := g.lifecycle.SettleRecovery(ctx, g.sessions, job); err != nil && ctx.Err() == nil {
						g.logger.Debug("Recovery.SelectionDeferred", "slot", key.SessionID, "revision", key.Revision, "error", err)
					}
				})
			}
		}
	})
	var previousError string
	var notified *sessions.RecoverySelectionBatch
	check := time.NewTicker(250 * time.Millisecond)
	defer check.Stop()
	for maintain := true; ctx.Err() == nil; {
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		sample, err := g.reconcileLifecycleCurrent(read)
		for errors.Is(err, lifecycle.ErrCurrentChanged) && read.Err() == nil {
			sample, err = g.reconcileLifecycleCurrent(read)
		}
		cancel()
		if err == nil {
			latest.Store(&sample)
			g.current.PublishNative(sample.observed, sample.native.ObservedAt)
			previousError = ""
			wake(recoveryWake)
		} else if ctx.Err() == nil {
			latest.Store(nil)
			g.current.PublishNative(nil, time.Time{})
			if message := err.Error(); message != previousError {
				g.logger.Warn("Current.ReconciliationFailed", "error", message)
				previousError = message
			}
		}
		if maintain {
			select {
			case maintenance <- sample:
			default:
			}
		}
		maintain = false
		for {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			case <-tick.C:
				maintain = true
			case <-check.C:
				batch := selection.Load()
				if batch == nil || batch == notified || !batch.Changed() {
					continue
				}
				notified = batch
			}
			break
		}
	}
}

type nativeCurrentSample struct {
	native   sessions.NativeSample
	existing []lifecycle.LiveRow
	observed map[api.SessionBinding]sessions.NativeObservation
	claude   map[api.SessionBinding]sessions.Session
	agy      map[api.SessionBinding]sessions.Session
}

func (g *Gateway) reconcileLifecycleCurrent(ctx context.Context) (nativeCurrentSample, error) {
	revision, existing, err := g.lifecycle.ReadLiveRows(ctx)
	if err != nil {
		return nativeCurrentSample{}, err
	}
	inventory, sampleErr := g.sessions.ObserveCurrentNative(ctx)
	var rows []lifecycle.LiveRow
	sample := nativeCurrentSample{native: inventory, existing: existing, observed: make(map[api.SessionBinding]sessions.NativeObservation),
		claude: make(map[api.SessionBinding]sessions.Session), agy: make(map[api.SessionBinding]sessions.Session)}
	appendObserved := func(row lifecycle.LiveRow, session sessions.Session) {
		if target, valid := row.Target.BindingTarget(); valid {
			display := *row.Display
			if display.ActivePaneID != target.PaneID {
				display.Agent, display.Connection = nil, nil
				display.TerminalStatus = api.UnknownStatus(api.ReasonObservationMissing)
				display.Status = api.PresentStatus(display.TerminalStatus, false, display.Open, time.Time{})
			} else if display.Agent != nil {
				switch session.Agent.Provider {
				case agentruntime.ProviderAntigravity:
					sample.agy[row.Target.Binding] = session
				case agentruntime.ProviderClaude:
					sample.claude[row.Target.Binding] = session
					fallthrough
				default:
					agent := *display.Agent
					agent.Selection = session.Selection
					display.Agent = &agent
				}
			}
			if display.TerminalStatus.Reason == api.ReasonProcessFailed {
				display.Agent = nil
			}
			sample.observed[row.Target.Binding] = sessions.NativeObservation{Display: display, Thread: session.ObservedClaudeThread}
			saved := display.WithoutObservation()
			row.Display = &saved
			rows = append(rows, row)
		} else {
			g.logger.Debug("Current.InvalidNativeBinding", "session", row.Name)
		}
	}
	g.agents.ObserveNativeScreens(ctx, inventory.Sessions)
	for _, session := range inventory.Sessions {
		open := session.Open()
		target := api.Target{TmuxID: session.TmuxID, IdentityToken: session.IdentityToken, PaneID: session.ActivePaneID, Root: session.ObservedImportedRoot}
		updateOnly := target.Root != "" && open.Kind != "direct"
		if updateOnly {
			// An admitted birth keeps its control surface; a visit rechecks eligibility.
			open = api.SessionOpen{Kind: "direct", Target: &target}
			session.Agent, session.Connection = nil, nil
		}
		display := apiSession(session, open)
		row := lifecycle.LiveRow{
			UpdateOnly: updateOnly,
			CurrentRow: api.CurrentRow{
				Name: display.TmuxName, Group: display.Group, Workspace: display.CWD,
				ObservedAt: inventory.ObservedAt, Display: &display,
			},
		}
		for _, pane := range session.RawPanes {
			if display.Open.Kind == "managed" && pane.PaneID == session.ActivePaneID {
				continue
			}
			row.Target.Binding = api.NewOwnedBinding(api.Target{TmuxID: session.TmuxID, IdentityToken: session.IdentityToken, PaneID: pane.PaneID}, pane.Generation)
			appendObserved(row, session)
		}
		if target.Root != "" {
			owned := api.NewOwnedBinding(target, "")
			row.Target.Binding = api.ImportedBinding{Server: owned.Server, Session: owned.Session, Pane: owned.Pane, Birth: target.Root}
			if !row.UpdateOnly || slices.ContainsFunc(existing, func(live lifecycle.LiveRow) bool {
				return live.Phase == "active" && live.Target.Binding == row.Target.Binding
			}) {
				appendObserved(row, session)
			}
		}
	}
	if sampleErr != nil {
		return sample, sampleErr
	}
	if err := g.lifecycle.ReconcileCurrentNative(ctx, revision, rows); err != nil {
		return sample, err
	}
	g.sessions.ObserveWorkspacePlacement(slices.Collect(maps.Keys(sample.observed)))
	return sample, nil
}

func (g *Gateway) publishClaudeCurrent(ctx context.Context, sample *nativeCurrentSample) (replaced bool) {
	at := time.Now()
	bindings := slices.Collect(maps.Keys(sample.claude))
	rows := make([]sessions.Session, len(bindings))
	for i, binding := range bindings {
		rows[i] = sample.claude[binding]
	}
	g.agents.ObserveNativeBatch(ctx, rows)
	current := make(map[api.SessionBinding]sessions.NativeObservation, len(rows))
	for i, row := range rows {
		binding := bindings[i]
		base := sample.observed[binding]
		replaced = replaced || base.Thread != row.ObservedClaudeThread || row.TerminalStatus.Reason == api.ReasonProcessFailed
		display := apiSession(row, base.Display.Open)
		current[binding] = sessions.NativeObservation{Display: display, Thread: row.ObservedClaudeThread}
	}
	g.current.PublishClaude(current, at)
	return replaced
}

func (g *Gateway) publishManagedCurrent(ctx context.Context) {
	targets, err := g.lifecycle.ActiveManagedTargets(ctx)
	if err != nil {
		g.current.PublishManaged(nil)
		return
	}
	managed := make(map[api.LiveTarget]sessions.ManagedObservation)
	var probes sync.WaitGroup
	var mu sync.Mutex
	for _, target := range targets {
		probes.Go(func() {
			if observed, ok := g.currentManagedObservation(ctx, target, target.Binding.(api.ManagedBinding)); ok {
				mu.Lock()
				managed[target] = observed
				mu.Unlock()
			}
		})
	}
	probes.Wait()
	g.current.PublishManaged(managed)
}

// Slow settings and exit proofs run on the ordinary maintenance cadence.
func (g *Gateway) maintainCurrentNative(parent context.Context, sample nativeCurrentSample) error {
	settings, cancelSettings := context.WithTimeout(parent, 200*time.Millisecond)
	defer cancelSettings()
	agents := make(map[api.SessionBinding]api.Agent)
	var probes sync.WaitGroup
	var mu sync.Mutex
	publish := func(binding api.SessionBinding, agent api.Agent) {
		mu.Lock()
		agents[binding] = agent
		mu.Unlock()
	}

	for binding, session := range sample.agy {
		probes.Go(func() {
			selection := g.agents.ObserveAgySelection(settings, session)
			if selection != (sessionselection.Selection{}) {
				agent := apiSession(session, session.Open()).Agent
				agent.Selection = selection
				publish(binding, *agent)
			}
		})
	}
	probes.Wait()
	g.current.PublishAgents(agents)
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	var result error
	for _, row := range sample.existing {
		_, observed := sample.observed[row.Target.Binding]
		if _, native := row.Target.BindingTarget(); !native || observed {
			continue
		}
		proof, err := g.sessions.ObserveNativeExit(ctx, row.Target.Binding)
		if err == nil && proof != "" {
			err = g.lifecycle.RecordObservedExit(ctx, row.Target, proof)
		}
		result = errors.Join(result, err)
	}
	names, cancelNames := context.WithTimeout(parent, time.Second)
	defer cancelNames()
	return errors.Join(result, g.sessions.MaintainNativeNames(names, sample.native))
}

func (g *Gateway) currentManagedObservation(ctx context.Context, live api.LiveTarget, binding api.ManagedBinding) (sessions.ManagedObservation, bool) {
	session, err := g.boundManagedSession(ctx, live, binding)
	if err != nil {
		return sessions.ManagedObservation{}, false
	}
	observed, bound := g.agents.ObserveManaged(ctx, session, binding)
	if !bound {
		return sessions.ManagedObservation{}, false
	}
	current, err := g.lifecycle.Target(ctx, live.Address.Instance)
	if err != nil || current != live {
		return sessions.ManagedObservation{}, false
	}
	agent := observed.Agent
	return sessions.ManagedObservation{Agent: api.Agent{Provider: agent.Provider.String(), PID: int64(agent.PID), StartIdentity: string(agent.StartIdentity),
		Profile: string(agent.Profile), Label: observed.AgentLabel, SessionProtocol: api.ManagedSessionProtocol, Selection: observed.Selection},
		Status: observed.TerminalStatus, ObservedAt: time.Now()}, true
}

func (g *Gateway) boundManagedSession(ctx context.Context, live api.LiveTarget, binding api.ManagedBinding) (sessions.Session, error) {
	conversation, err := g.lifecycle.Writer(ctx, live.Address.Instance)
	if err != nil || conversation.Thread != binding.Conversation || conversation.Account != binding.Account.Scope() {
		return sessions.Session{}, sessions.ErrTerminalTargetChanged
	}
	return g.sessions.ResolveLifecycleManaged(ctx, conversation)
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
		revision, changed, sampleChanged := g.current.Watch()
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
		_ = controller.SetWriteDeadline(time.Time{})
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-sampleChanged:
		case <-ping.C:
		}
	}
}
