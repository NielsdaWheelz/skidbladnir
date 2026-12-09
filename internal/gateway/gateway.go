package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcontrol"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/notifier"
	"github.com/NielsdaWheelz/skidbladnir/internal/pressure"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

const MaximumBodyBytes int64 = api.RequestBodyLimit

type Config struct {
	Lifecycle     *lifecycle.Store
	Agents        *agentcontrol.Service
	Sessions      *sessions.Manager
	Workdir       *workdir.Service
	Checkout      *checkout.Service
	Pressure      *pressure.Monitor
	Fleet         *fleet.Service
	Peers         *fleetclient.Client
	Notifications *notifier.Observer
	Logger        *slog.Logger // the process's one logging.New; its doc is the event-line contract
	Machine       machine.Handle
	StateDir      string
}

type Gateway struct {
	closes           *lifecycle.CloseService
	closeWake        chan struct{}
	lifecycle        *lifecycle.Store
	current          *sessions.CurrentService
	launches         lifecycle.LaunchService
	agents           *agentcontrol.Service
	sessions         *sessions.Manager
	workdir          *workdir.Service
	checkout         *checkout.Service
	checkoutActions  checkout.Actions
	reviews          *review.Store
	schedules        *automation.Store
	workflows        *automation.Workflows
	pressure         *pressure.Monitor
	fleet            *fleet.Service
	notifications    *notifier.Observer
	logger           *slog.Logger
	machine          machine.Handle
	stateDir         string
	quota            *quota.Observer
	usage            quotaState
	linkedFile       linkedFileCache
	questionMu       sync.Mutex // serializes optional question decisions with cold writer startup
	delegationMu     sync.Mutex // serializes task admission and parent stop intent
	pullWatchChanged chan struct{}
	delegationWork   sync.Map // per-task reconciliation in flight
	peers            *fleetclient.Client
	routes           *http.ServeMux

	// liveMutex guards the live connections, closing and the closed devices (terminal.go).
	liveMutex     sync.Mutex
	live          map[*liveConnection]struct{}
	closing       bool
	closedDevices map[string]bool
}

// A matched route supplies its admission policy before any handler runs.
// Plain http.HandlerFuncs have neither a query nor a default dispatch.
type endpoint struct {
	http.HandlerFunc
	notSent, query bool
}

func New(host context.Context, config Config) *Gateway {
	dirs, _ := appdir.All()
	managedLibexec := filepath.Join(dirs.Data, "current", "managed", "libexec")
	var incarnation api.StoreIncarnation
	if config.Lifecycle != nil {
		incarnation = config.Lifecycle.Incarnation()
	}
	gateway := &Gateway{
		lifecycle:        config.Lifecycle,
		pullWatchChanged: make(chan struct{}, 1),
		agents:           config.Agents,
		sessions:         config.Sessions,
		workdir:          config.Workdir,
		checkout:         config.Checkout,
		reviews:          review.New(config.StateDir, config.Machine.String(), managedLibexec),
		schedules:        automation.New(config.StateDir, incarnation),
		pressure:         config.Pressure,
		fleet:            config.Fleet,
		peers:            config.Peers,
		notifications:    config.Notifications,
		logger:           config.Logger,
		machine:          config.Machine,
		stateDir:         config.StateDir,
		live:             make(map[*liveConnection]struct{}),
		closedDevices:    make(map[string]bool),
	}
	if config.Sessions != nil && config.Lifecycle != nil {
		config.Sessions.SetAppHistoryWriterGuard(func(ctx context.Context, thread string) error {
			err := config.Lifecycle.RequireRetiredAppWriter(ctx, thread)
			if errors.Is(err, lifecycle.ErrWriterClaim) {
				return sessions.ErrAppLifecycleWriterLive
			}
			return err
		})
	}
	gateway.workflows = automation.NewWorkflows(config.StateDir, managedLibexec, gateway.workflowAgent)
	if config.Fleet != nil && config.Sessions != nil {
		local, _ := config.Fleet.Watch()
		gateway.AdoptQuotaSettings(local)
	}
	// Each pattern without its method is the route name in the request log.
	gateway.routes = http.NewServeMux()
	gateway.registerLifecycleRoutes()
	gateway.registerLifecycleClose(host)
	// A session mutation's error answers were not dispatched unless the handler says unknown. PATCH
	// rename is not one: its InternalError can follow a tmux naming effect.
	mutation := func(pattern string, handler http.HandlerFunc) {
		gateway.routes.Handle(pattern, endpoint{HandlerFunc: handler, notSent: true})
	}
	gateway.routes.HandleFunc("GET /v1/conversations/{conversationId}/predecessor", gateway.managedPredecessor)
	mutation("PUT "+api.AgentDelegationsPath+"{id}", gateway.agentDelegation)
	gateway.routes.HandleFunc("GET "+api.AgentDelegationsPath+"{id}", gateway.agentDelegation)
	mutation("PUT /v1/agent-sessions/{launchId}/stops/{stopId}", gateway.putAssignmentStop)
	gateway.routes.Handle("GET /v1/agent-assignments/{input}/attention", endpoint{HandlerFunc: gateway.assignmentAttention, query: true})
	gateway.routes.HandleFunc("POST /v1/app-history", gateway.appHistory)
	gateway.routes.HandleFunc("GET /v1/workflow-hooks", gateway.workflowHooks)
	gateway.routes.HandleFunc("GET "+api.AppConversationsPath+"{thread}/archived-draft", gateway.archivedDraft)
	mutation("PUT "+api.AppConversationsPath+"{thread}/archived-draft", gateway.archivedDraft)
	gateway.routes.HandleFunc("GET "+api.AppConversationsPath+"{thread}/lifecycle", gateway.appLifecycle)
	gateway.routes.HandleFunc("GET "+api.AppConversationsPath+"{thread}/lifecycle/{id}", gateway.appLifecycle)
	mutation("PUT "+api.AppConversationsPath+"{thread}/lifecycle/{id}", gateway.appLifecycle)
	gateway.routes.HandleFunc("POST "+api.AppConversationsPath+"{thread}/mcp-apps/{id}", gateway.mcpApp)
	gateway.routes.HandleFunc("GET "+api.AppConversationsPath+"{thread}/project-actions", gateway.projectActions)
	mutation("PUT "+api.AppConversationsPath+"{thread}/project-actions/{verb}", gateway.projectActions)
	gateway.routes.Handle("GET "+api.WorktreeLayoutPath, endpoint{HandlerFunc: gateway.worktreeLayout, query: true})
	mutation("PUT "+api.WorktreeLayoutPath+"/{verb}", gateway.worktreeLayout)
	gateway.routes.HandleFunc("POST "+api.AgentWorkspaceTrustPath, gateway.inspectWorkspaceTrust)
	mutation("PUT "+api.AgentWorkspaceTrustPath+"/{id}", gateway.grantWorkspaceTrust)
	gateway.routes.HandleFunc("GET "+api.AgentWorkspaceTrustPath+"/{id}", gateway.observeWorkspaceTrust)
	mutation("PUT /v1/sessions/{tmuxId}/group", gateway.setSessionGroup)
	gateway.routes.HandleFunc("PATCH /v1/sessions/{tmuxId}", gateway.renameSession)
	mutation("POST /v1/sessions/{tmuxId}/terminal/{operation}", gateway.terminalOperation)
	mutation("POST /v1/sessions/{session}/peer-address", gateway.managedPeerAddress)
	gateway.routes.HandleFunc("POST /v1/sessions/{tmuxId}/checkout", gateway.readCheckout)
	mutation("POST /v1/sessions/{tmuxId}/checkout/steps", gateway.startCheckoutSteps)
	gateway.routes.HandleFunc("GET /v1/passage-protocol", gateway.passageProtocol)
	gateway.routes.HandleFunc("POST /v1/review-pages", gateway.openReviewPage)
	gateway.routes.HandleFunc("POST "+api.ReviewTranscriptPath, gateway.exportTranscript)
	gateway.registerReviewRoutes()
	gateway.routes.HandleFunc("POST "+workflowAgentPath+"{operation}", gateway.hostWorkflowAgent)
	gateway.routes.HandleFunc("POST /v1/directory-listings", gateway.listDirectory)
	gateway.routes.HandleFunc("POST /v1/directory-searches", gateway.searchDirectories)
	gateway.routes.HandleFunc("POST "+api.AgentConversationsPath, gateway.agentConversations)
	gateway.routes.HandleFunc("GET "+api.AgentConversationsPath+"/{thread}/{id}", gateway.agentConversationRead)
	gateway.routes.HandleFunc("POST "+api.AgentWorktreesPath, gateway.agentWorktrees)
	gateway.routes.HandleFunc("PUT "+api.AgentWorktreeRemovalsPath+"{id}", gateway.agentWorktreeRemoval)
	gateway.routes.HandleFunc("GET "+api.AgentWorktreeRemovalsPath+"{id}", gateway.agentWorktreeRemoval)
	gateway.routes.HandleFunc("PUT "+api.AgentConversationActionsPath+"{id}", gateway.agentConversationAction)
	gateway.routes.HandleFunc("GET /v1/terminal-contexts/{connectionId}", gateway.readTerminalContext)
	gateway.routes.Handle("GET /v1/new-thread-defaults", endpoint{HandlerFunc: gateway.getNewThreadDefaults, query: true})
	mutation("PUT /v1/new-thread-defaults", gateway.putNewThreadDefaults)
	gateway.routes.Handle("GET /v1/claude-compaction-window", endpoint{HandlerFunc: gateway.claudeCompactionWindow, query: true})
	mutation("PUT /v1/claude-compaction-window", gateway.claudeCompactionWindow)
	gateway.routes.HandleFunc("PUT "+api.UsagePricePath, gateway.setUsagePrice)
	gateway.routes.Handle("GET "+api.UsageHistoryPath, endpoint{HandlerFunc: gateway.readUsageHistory, query: true})
	gateway.routes.Handle("GET "+api.QuotaProfilesPath, endpoint{HandlerFunc: gateway.readProfileUsage, query: true})
	gateway.routes.HandleFunc("GET "+api.QuotaProfilesPath+"/{key}/prepare", gateway.prepareReset)
	gateway.routes.HandleFunc("GET "+api.QuotaObservationPath, gateway.readHostQuota)
	gateway.routes.HandleFunc("GET "+api.QuotaObservationPath+"/{key}", gateway.readHostQuota)
	gateway.routes.HandleFunc("GET "+api.QuotaEvidencePath, gateway.readHostQuota)
	mutation("POST "+api.QuotaProfilesPath+"/{key}/redeem", gateway.redeemUsage)
	gateway.routes.HandleFunc("GET /v1/pressure", gateway.readPressure)
	gateway.routes.HandleFunc("/", func(writer http.ResponseWriter, _ *http.Request) { writeError(writer, errorInvalidRequest) })
	return gateway
}

// ServeHTTP admits a request and routes it; the first failure answers.
func (gateway *Gateway) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	path := request.URL.Path
	tracked := &trackedResponseWriter{ResponseWriter: writer, requestLimit: MaximumBodyBytes}
	route := "unmatched"
	startedAt := time.Now()
	defer func() {
		if tracked.status == 0 {
			return
		}
		method := "OTHER"
		switch request.Method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			method = request.Method
		}
		attrs := []any{"http.request.method", method, "http.response.status_code", tracked.status, "http.route", route, "skidbladnir.duration.ms", time.Since(startedAt).Milliseconds()}
		if tracked.errorCode != "" {
			attrs = append(attrs, "skidbladnir.error.code", tracked.errorCode)
		}
		gateway.logger.Info("Request.Completed", attrs...)
	}()
	if strings.HasPrefix(request.URL.EscapedPath(), "/api/hooks/") {
		// The secret path is its credential. Keep it out of request logs.
		route = "/api/hooks/{hook}/{token}"
		gateway.deliverWorkflowHook(tracked, request)
		return
	}
	direct := strings.HasPrefix(path, "/v2/")
	if request.URL.RawPath != "" || !(direct || strings.HasPrefix(path, "/v1/")) {
		writeError(tracked, errorInvalidRequest)
		return
	}
	// Fleet authenticates its own requests.
	if path == "/v1/fleet" || strings.HasPrefix(path, "/v1/fleet/") || strings.HasPrefix(path, "/v1/local/") {
		route = "/v1/fleet/{operation}"
		if strings.HasPrefix(path, "/v1/local/") {
			route = "/v1/local/{operation}"
		}
		gateway.fleet.Handler().ServeHTTP(tracked, request)
		if tracked.status >= 400 && tracked.errorCode == "" {
			tracked.errorCode = "FleetError"
		}
		return
	}
	notifications := strings.HasPrefix(path, "/v1/notifications/")
	// Clean also rejects trailing slashes, which no route has.
	canonical := pathpkg.Clean(path) == path
	var matched endpoint
	if notifications {
		route = "/v1/notifications/{operation}"
	} else if handler, pattern := gateway.routes.Handler(request); canonical && pattern != "/" {
		route = pattern[strings.IndexByte(pattern, ' ')+1:]
		matched, _ = handler.(endpoint)
		if matched.notSent {
			tracked.dispatch = "not_sent"
		}
	}
	member, authenticated := gateway.authenticate(tracked, request)
	if !authenticated {
		return
	}
	switch auth.BindMachine(request, gateway.machine.String()) {
	case auth.AdmissionInvalid:
		writeError(tracked, errorInvalidRequest)
		return
	case auth.AdmissionMachineMismatch:
		writeError(tracked, errorMachineIdentityMismatch)
		return
	}
	if direct && path != "/v2/capabilities" {
		versions := request.Header.Values(api.LifecycleProtocolHeader)
		current := request.Header.Values(api.CurrentProtocolHeader)
		if len(versions) != 1 || versions[0] != api.LifecycleProtocol ||
			len(current) != 1 || current[0] != api.CurrentProtocol || gateway.lifecycle == nil || gateway.sessions == nil {
			tracked.dispatch = "not_sent"
			writeError(tracked, errorLifecycleVersion)
			return
		}
	}
	switch {
	case strings.HasPrefix(path, "/v2/orchestration/"), route == "/v2/launches/{op}",
		route == "/v1/review-input/{a}", route == "/v1/reviews/{r}/deliveries/{a}", route == questionAnswerRoute:
		if !requireOrchestrationProtocol(tracked, request) {
			return
		}
	}
	if strings.HasPrefix(path, "/v1/review") || strings.Contains(path, "/managed/") {
		versions := request.Header.Values(api.PassageProtocolHeader)
		if len(versions) != 1 || versions[0] != api.PassageProtocol {
			tracked.dispatch = "not_sent"
			writeError(tracked, errorPassageClientMismatch)
			return
		}
	}
	if request.URL.RawQuery != "" && (!matched.query || request.Method == http.MethodHead) {
		writeError(tracked, errorInvalidRequest)
		return
	}
	switch route {
	case "/v1/agent-sessions/{launchId}", "/v2/launches/{op}":
		if request.Method == http.MethodPut {
			tracked.requestLimit = api.PromptWireLimit
		}
	case questionAnswerRoute:
		tracked.requestLimit = api.QuestionAnswerWireLimit
	case "/v1/review-input/{a}", api.AgentDelegationsPath + "{id}", "/v1/reviews/{r}/deliveries/{a}", "/v1/sessions/{session}/managed/editor/{editId}", "/v1/sessions/{session}/managed/editor/{editId}/receipt":
		tracked.requestLimit = api.PromptWireLimit
	}
	if request.ContentLength > tracked.requestLimit {
		writeError(tracked, errorRequestTooLarge)
		return
	}
	if notifications {
		ctx, cancel := context.WithCancel(request.Context())
		defer cancel()
		connection := gateway.register(member.DeviceID, "", "", cancel)
		if connection == nil { // the device was closed or the gateway is closing
			if _, authenticated := gateway.authenticate(tracked, request); authenticated {
				writeError(tracked, errorUnauthenticated)
			}
			return
		}
		defer gateway.unregister(connection, nil)
		if gateway.notifications == nil {
			writeError(tracked, apiError{api.Error{Code: "NotificationsUnavailable", Message: "notification hub unavailable; check skid status and service logs"}, http.StatusServiceUnavailable})
			return
		}
		var phoneID string
		if member.Kind == "phone" {
			phoneID = member.DeviceID
		}
		gateway.notifications.ServeMember(tracked, request.WithContext(ctx), phoneID)
		if tracked.status >= 400 && tracked.errorCode == "" {
			tracked.errorCode = "NotificationsUnavailable"
		}
		return
	}
	// ServeMux would serve HEAD from GET routes and redirect non-canonical paths; the wire answers both 400.
	if request.Method == http.MethodHead || !canonical {
		writeError(tracked, errorInvalidRequest)
		return
	}
	ctx := context.WithValue(request.Context(), deviceContextKey{}, member.DeviceID)
	ctx = context.WithValue(ctx, deviceMemberContextKey{}, member)
	gateway.routes.ServeHTTP(tracked, request.WithContext(ctx))
}

// deviceContextKey carries the authenticated member's DeviceID to routed handlers.
type deviceContextKey struct{}
type deviceMemberContextKey struct{}

func (gateway *Gateway) authenticate(writer *trackedResponseWriter, request *http.Request) (fleet.Member, bool) {
	member, err := gateway.fleet.Authenticate(request)
	if err == nil {
		return member, true
	}
	var failure *fleet.Error
	if errors.As(err, &failure) {
		writer.errorCode = "FleetError"
		if failure.Code == "Unauthenticated" {
			writer.errorCode = "Unauthenticated"
		}
		if failure.Status == http.StatusUnauthorized {
			writer.Header().Set("WWW-Authenticate", "Bearer")
		}
		writeJSON(writer, failure.Status, api.Error{Code: failure.Code, Message: failure.Message, Dispatch: writer.dispatch}, nil)
	} else {
		writeError(writer, errorInternal)
	}
	return fleet.Member{}, false
}

func (gateway *Gateway) apiMachine() api.Machine {
	platform := "Linux" // only darwin and linux build: pressure has no other collector
	if runtime.GOOS == "darwin" {
		platform = "Darwin"
	}
	return api.Machine{Handle: gateway.machine.String(), Platform: platform, BranchProtocol: api.BranchProtocol}
}

func (gateway *Gateway) readPressure(writer http.ResponseWriter, _ *http.Request) {
	startedAt := time.Now()
	snapshot := gateway.pressure.Snapshot()
	gateway.logger.Info("Pressure.Sampled", "skidbladnir.duration.ms", time.Since(startedAt).Milliseconds(), "skidbladnir.pressure.level", snapshot.Current.Level, "skidbladnir.pressure.reasons", snapshot.Current.Reasons)
	writeJSON(writer, http.StatusOK, snapshot, nil)
}

// decodeJSON strictly decodes one application/json body within its route limit into T, answering
// 400 or 413 itself when it cannot.
func decodeJSON[T any](writer http.ResponseWriter, request *http.Request) (T, bool) {
	var zero T
	encoded, ok := readJSONBody(writer, request)
	if !ok {
		return zero, false
	}
	var decoded *T
	if strictjson.Decode(encoded, &decoded) != nil || decoded == nil {
		writeError(writer, errorInvalidRequest)
		return zero, false
	}
	return *decoded, true
}

func readJSONBody(writer http.ResponseWriter, request *http.Request) ([]byte, bool) {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || request.Header.Get("Content-Encoding") != "" {
		writeError(writer, errorInvalidRequest)
		return nil, false
	}
	// MaxBytesReader marks the connection for closure through an unexported
	// method of net/http's own writer, which the tracking wrapper would hide.
	tracked := writer.(*trackedResponseWriter)
	request.Body = http.MaxBytesReader(tracked.ResponseWriter, request.Body, tracked.requestLimit)
	encoded, err := io.ReadAll(request.Body)
	var maximum *http.MaxBytesError
	if errors.As(err, &maximum) {
		writeError(writer, errorRequestTooLarge)
		return nil, false
	}
	if err != nil {
		writeError(writer, errorInvalidRequest)
		return nil, false
	}
	return encoded, true
}

// valueOf reads an optional member; absent is empty.
func valueOf(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func sessionFailure(err error) apiError {
	if errors.Is(err, sessions.ErrBranchWriteRefused) {
		failure := errorInternal
		failure.Dispatch = "not_sent"
		return failure
	}
	var sessionError *sessions.Error
	if !errors.As(err, &sessionError) {
		return errorInternal
	}
	switch sessionError.Code {
	case sessions.ErrorTerminalCloseRequiresSinglePane, sessions.ErrorBranchChanged, sessions.ErrorBranchConfirmationRequired, sessions.ErrorBranchUnresolved:
		return apiError{api.Error{Code: string(sessionError.Code), Message: sessionError.Message}, http.StatusConflict}
	case sessions.ErrorTerminalServiceUnavailable:
		return apiError{api.Error{Code: string(sessionError.Code), Message: sessionError.Message}, http.StatusServiceUnavailable}
	case sessions.ErrorWorkingDirectoryInvalid:
		return errorWorkingDirectoryInvalid
	case sessions.ErrorWorkingDirectoryUnavailable:
		return errorWorkingDirectoryUnavailable
	case sessions.ErrorLaunchOptionsInvalid:
		return apiError{api.Error{Code: "InvalidRequest", Message: sessionError.Message}, http.StatusBadRequest}
	case sessions.ErrorProfileUnknown:
		return errorProfileUnknown
	case sessions.ErrorSessionNameInvalid:
		return errorSessionNameInvalid
	case sessions.ErrorSessionNameChanged:
		return errorSessionNameChanged
	case sessions.ErrorSessionNameConflict:
		return errorSessionNameConflict
	case sessions.ErrorObjectiveInvalid:
		return errorObjectiveInvalid
	case sessions.ErrorSessionNotFound:
		return errorSessionNotFound
	case sessions.ErrorSessionIdentityMismatch:
		return errorSessionIdentityMismatch
	default:
		return errorInternal
	}
}

// Routes with a size failure use the ordinary gateway response limit.
func writeJSON(writer http.ResponseWriter, status int, value any, tooLarge *apiError) {
	writeJSONWithin(writer, status, value, int(MaximumBodyBytes), tooLarge)
}

// A bounded response is private. Its limit includes the framing newline.
func writeJSONWithin(writer http.ResponseWriter, status int, value any, limit int, tooLarge *apiError) {
	payload, err := api.EncodeJSON(value)
	if err != nil {
		writeError(writer, errorInternal)
		return
	}
	if tooLarge != nil {
		if len(payload)+1 > limit {
			writeError(writer, *tooLarge)
			return
		}
		writer.Header().Set("Cache-Control", "no-store")
	}
	writeJSONBytes(writer, status, payload)
}

func writeJSONBytes(writer http.ResponseWriter, status int, payload []byte) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_, _ = writer.Write(append(payload, '\n')) // A client disconnect after headers cannot be repaired.
}

// writeError fills an absent dispatch from the request's default, records the code for the
// request log and writes the envelope.
func writeError(writer http.ResponseWriter, failure apiError) {
	tracked := writer.(*trackedResponseWriter)
	if failure.Dispatch == "" {
		failure.Dispatch = tracked.dispatch
	}
	tracked.errorCode = failure.Code
	writeJSON(writer, failure.Status, failure.Error, nil)
}

// trackedResponseWriter records what the request log and the error envelope need.
type trackedResponseWriter struct {
	requestLimit int64
	http.ResponseWriter
	status    int
	errorCode string // set with every status >= 400: the gateway's envelope code, else FleetError or NotificationsUnavailable
	dispatch  string // the envelope's default dispatch, decided from the matched route
}

func (writer *trackedResponseWriter) WriteHeader(status int) {
	if writer.status != 0 {
		return
	}
	writer.status = status
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *trackedResponseWriter) Write(contents []byte) (int, error) {
	if writer.status == 0 {
		writer.WriteHeader(http.StatusOK)
	}
	return writer.ResponseWriter.Write(contents)
}

func (writer *trackedResponseWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *trackedResponseWriter) Flush() {
	if writer.status == 0 {
		writer.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(writer.ResponseWriter).Flush() // The streaming write owns disconnect handling.
}

func (gateway *Gateway) logObservationFailure(tmuxID string, reason api.StatusReason, elapsed time.Duration) {
	gateway.logger.Info("Terminal.ObservationFailed", "skidbladnir.duration.ms", elapsed.Milliseconds(), "skidbladnir.observation.reason", string(reason), "skidbladnir.session.tmux_id", tmuxID)
}
