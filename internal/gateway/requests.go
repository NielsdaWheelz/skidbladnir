package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (g *Gateway) requestAnswer(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeRequest[api.RequestAnswer](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	actor, ok := g.requestActor(ctx, w, in.Origin)
	if !ok {
		return
	}
	thread := r.PathValue("session")
	session, target, err := g.conversationActor(ctx, thread)
	if errors.Is(err, managedworker.ErrSessionProtocol) {
		requestUnsupported(w)
		return
	}
	if err != nil {
		requestUnavailable(w, "could not resolve the session writer · check again")
		return
	}
	if in.Origin.Kind == api.OriginCLI && !in.Origin.CLI.SelectedLogin && g.activeAntigravityTarget(target) {
		requestFailure(w, http.StatusConflict, api.RequestSelectedLogin, "this antigravity session uses your own login · answer it in the reader or on the phone")
		return
	}
	call := api.RequestAnswerCall{Op: api.RequestAnswerOp, Answer: in.Answer, Actor: actor}
	if !relayRequest(ctx, w, session.Agent, thread, in.Answer.Handle, in.Answer.Action, call, 10*time.Second) {
		requestUnavailable(w, "could not reach the session writer · check again")
	}
}

func (g *Gateway) requestObserve(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeRequest[api.RequestObserve](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	actor, ok := g.requestActor(ctx, w, in.Origin)
	if !ok {
		return
	}
	thread := r.PathValue("session")
	session, _, err := g.conversationActor(ctx, thread)
	if errors.Is(err, managedworker.ErrSessionProtocol) {
		requestUnsupported(w)
		return
	}
	call := api.RequestObserveCall{Op: api.RequestObserveOp, Handle: in.Handle, Action: in.Action, Actor: actor}
	if err == nil && relayRequest(ctx, w, session.Agent, thread, in.Handle, in.Action, call, 2*time.Second) {
		return
	}
	g.observeRequestJournal(w, thread, call)
}

func decodeRequest[T interface {
	api.RequestAnswer | api.RequestObserve
	Valid() bool
}](w http.ResponseWriter, r *http.Request) (T, bool) {
	var in T
	data, ok := readJSONBody(w, r)
	if !ok {
		return in, false
	}
	if strictjson.Decode(data, &in) == nil && in.Valid() {
		thread := r.PathValue("session")
		if api.ValidUUID(thread) {
			return in, true
		}
		if tmux.ValidID(thread, '$') {
			requestUnsupported(w)
			return in, false
		}
	}
	requestFailure(w, http.StatusBadRequest, api.RequestInvalid, "skid rejected the call · update skid here and on the host")
	return in, false
}

func (g *Gateway) requestActor(ctx context.Context, w http.ResponseWriter, origin api.AnswerOrigin) (api.ReviewActor, bool) {
	member, _ := ctx.Value(deviceMemberContextKey{}).(fleet.Member)
	switch {
	case origin.Kind == api.OriginDevice && member.Kind == "computer":
		return api.ReviewActor{Kind: api.ReviewOwner, Device: "desktop", Name: api.RequestName(g.requestMachineName(member.Machine))}, true
	case origin.Kind == api.OriginDevice && member.Kind == "phone":
		return api.ReviewActor{Kind: api.ReviewOwner, Device: "phone"}, true
	case origin.Kind == api.OriginCLI && member.Kind == "computer":
		if origin.CLI.Peer == nil {
			return api.ReviewActor{Kind: api.ReviewAuthor, Device: "computer", Name: api.RequestName("cli on " + g.requestMachineName(member.Machine))}, true
		}
		verify, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		actor, err := g.peerActor(verify, *origin.CLI.Peer)
		if err == nil {
			actor.Name = api.RequestName("session " + actor.Name + " on " + g.requestMachineName(member.Machine))
			return *actor, true
		}
		if verify.Err() != nil {
			requestUnavailable(w, "session verification did not finish · check again")
			return api.ReviewActor{}, false
		}
	}
	requestFailure(w, http.StatusForbidden, api.RequestOriginRefused, "skid can't verify the session running this command")
	return api.ReviewActor{}, false
}

func (g *Gateway) requestMachineName(machine string) string {
	local, _ := g.fleet.Watch()
	for _, row := range local.Machines {
		if row.Machine == machine && row.Name != "" {
			return row.Name
		}
	}
	return machine
}

// relayRequest reports whether the HTTP response has been written. A call
// that might have reached the worker always gets a response here.
func relayRequest(ctx context.Context, w http.ResponseWriter, worker *agentruntime.Agent, thread, handle, action string, call managedworker.RequestCall, replyTimeout time.Duration) bool {
	if worker == nil {
		return false
	}
	probe, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	composition, err := managedworker.BoundSessionHandshake(probe, worker.WorkerSocket, worker.PID, worker.StartIdentity)
	cancel()
	if err != nil {
		return false
	}
	if composition.Requests != api.RequestsCapability {
		requestUnsupported(w)
		return true
	}
	if !composition.ServesRequests(thread) {
		return false
	}
	replyCtx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	reply, written, err := managedworker.CallRequest(replyCtx, worker.WorkerSocket, worker.PID, worker.StartIdentity, call)
	if err != nil && !written {
		if errors.Is(err, io.ErrShortBuffer) {
			requestFailure(w, http.StatusBadRequest, api.RequestInvalid, "the worker call exceeds its size limit")
			return true
		}
		return false
	}
	if err == nil {
		switch reply.Kind {
		case api.ReplyReceipt:
			if reply.Receipt.Handle == handle && reply.Receipt.Action == action {
				writeJSON(w, http.StatusOK, *reply.Receipt, nil)
				return true
			}
		case api.ReplyError:
			switch reply.Error.State {
			case api.CallInvalid:
				requestFailure(w, http.StatusBadRequest, api.RequestInvalid, "the worker rejected the call · update skid on the host")
				return true
			case api.CallReused:
				requestFailure(w, http.StatusConflict, api.RequestReused, "this key already belongs to another request or answer")
				return true
			}
		}
	}
	requestFailure(w, http.StatusBadGateway, api.RequestReplyLost, "reply lost · check again")
	return true
}

func (g *Gateway) observeRequestJournal(w http.ResponseWriter, thread string, call api.RequestObserveCall) {
	dir := managedworker.ResultDirectory(g.stateDir)
	journal, lock := api.RequestJournalFiles(thread)
	path := filepath.Join(dir, journal)
	entries, err := readRequestJournal(path, filepath.Join(dir, lock))
	if errors.Is(err, syscall.EWOULDBLOCK) {
		requestUnavailable(w, "the writer holds the request journal · check again")
		return
	}
	if err != nil {
		g.logger.Warn("RequestJournal.Unreadable", "skidbladnir.session.thread", thread, "skidbladnir.request.journal_path", path)
		requestUnavailable(w, "the session's request journal is unreadable · see the gateway log")
		return
	}
	entry, found := entries[call.Action]
	if !found {
		writeJSON(w, http.StatusOK, api.Receipt{Handle: call.Handle, Action: call.Action, Actor: call.Actor, State: api.ReceiptVoid}, nil)
		return
	}
	receipt := entry.Receipt
	if receipt.Handle != call.Handle {
		requestFailure(w, http.StatusConflict, api.RequestReused, "this key belongs to another request")
		return
	}
	switch receipt.State {
	case api.ReceiptRecorded:
		receipt.State, receipt.Reason = api.ReceiptClosed, api.ReasonEnded
	case api.ReceiptWriting:
		receipt.State = api.ReceiptUnknown
	case api.ReceiptClosed, api.ReceiptUnknown, api.ReceiptResponded, api.ReceiptRefused, api.ReceiptVoid:
		// Final receipts are unchanged.
	}
	writeJSON(w, http.StatusOK, receipt, nil)
}

func readRequestJournal(path, lockPath string) (map[string]api.RequestJournalEntry, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	// The journal is retained for the conversation's lifetime and has no size cap.
	data, err := privatefile.ReadAll(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return api.ReadRequestJournal(data)
}

func requestUnavailable(w http.ResponseWriter, message string) {
	requestFailure(w, http.StatusServiceUnavailable, api.RequestWriterUnavailable, message)
}

func requestUnsupported(w http.ResponseWriter) {
	requestFailure(w, http.StatusConflict, api.RequestsUnsupported, "this session predates approvals · restart it to answer")
}

func requestFailure(w http.ResponseWriter, status int, code, message string) {
	dispatch := "not_sent"
	if code == api.RequestReplyLost {
		dispatch = "unknown"
	}
	writeError(w, apiError{api.Error{Code: code, Message: message, Dispatch: dispatch}, status})
}
