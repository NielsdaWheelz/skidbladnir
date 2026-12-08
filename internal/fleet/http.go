package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const maximumRequestBytes = 64 << 10

func (s *Service) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }
func (s *Service) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, invalidRequest())
		return
	}
	if r.Method == "GET" {
		if err := emptyBody(r); err != nil {
			writeError(w, err)
			return
		}
	}
	if code := auth.BindMachine(r, s.machine.String()); code != "" {
		status, message := code.Response()
		writeError(w, &Error{Code: string(code), Message: message, Status: status})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/local/") {
		s.serveLocal(w, r)
		return
	}
	// join presents a one-use invitation token, not a bearer: s.join checks it.
	if r.Method == "POST" && r.URL.Path == "/v1/fleet/join" {
		var request joinRequest
		if err := readBody(r, &request); err != nil {
			writeError(w, err)
			return
		}
		reply, err := s.join(request, time.Now())
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(reply) // the hub committed the join; a disconnected client cannot be answered
		return
	}
	member, err := s.Authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}
	switch {
	case r.URL.Path == restoreSweepPath && r.Method == http.MethodPost:
		if member.Kind != "computer" {
			writeError(w, errNotComputer)
			return
		}
		var request api.RestoreSweep
		if err := readBody(r, &request); err != nil {
			writeError(w, err)
			return
		}
		if s.options.SurveyRestore == nil {
			writeError(w, invalidRequest())
			return
		}
		p, err := s.options.SurveyRestore(r.Context(), member.DeviceID, request)
		if err != nil {
			writeError(w, &Error{Code: "RestoreBlocked", Message: err.Error(), Status: http.StatusConflict})
			return
		}
		local, _ := s.Watch()
		p.Roster = local.ComputerRoster()
		p.Membership = local.restoreMembership()
		writeJSON(w, http.StatusOK, p)
	case r.URL.Path == predecessorFamilyPath && r.Method == http.MethodGet:
		if member.Kind != "computer" {
			writeError(w, errNotComputer)
			return
		}
		if s.options.FrozenFamily == nil {
			http.Error(w, "no frozen predecessor", http.StatusConflict)
			return
		}
		p, e := s.options.FrozenFamily(r.Context())
		if e != nil {
			http.Error(w, "no frozen predecessor", http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, p)
	case r.URL.Path == parentEditPath || r.URL.Path == parentEditPath+"/settle":
		s.serveParentEdit(w, r, member)
	case r.Method == "GET" && r.URL.Path == "/v1/fleet":
		s.mu.Lock()
		current, _ := s.doc.Fleet.State.view(member.Kind)
		s.mu.Unlock()
		writeJSON(w, 200, current)
	case r.Method == "GET" && r.URL.Path == "/v1/fleet/events":
		s.events(w, r)
	case r.Method == "POST" && r.URL.Path == "/v1/fleet/apply":
		if member.Kind != "computer" {
			writeError(w, errNotComputer)
			return
		}
		if err := emptyBody(r); err != nil {
			writeError(w, err)
			return
		}
		status, err := s.apply()
		respond(w, status, err)
	case r.Method == "POST" && r.URL.Path == "/v1/fleet/invites":
		if member.Kind != "computer" {
			writeError(w, errNotComputer)
			return
		}
		if err := emptyBody(r); err != nil {
			writeError(w, err)
			return
		}
		invitation, err := s.invite(time.Now())
		respond(w, invitation, err)
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1/fleet/members/"):
		if member.Kind != "computer" {
			writeError(w, errNotComputer)
			return
		}
		if err := emptyBody(r); err != nil {
			writeError(w, err)
			return
		}
		device := strings.TrimPrefix(r.URL.Path, "/v1/fleet/members/")
		if !ValidDeviceID(device) {
			writeError(w, invalidRequest())
			return
		}
		status, err := s.remove(device)
		respond(w, status, err)
	case r.Method == "PUT" && r.URL.Path == "/v1/fleet/self":
		var report SelfReport
		if err := readBody(r, &report); err != nil {
			writeError(w, err)
			return
		}
		status, err := s.report(member, report)
		respond(w, status, err)
	default:
		http.NotFound(w, r)
	}
}

// serveLocal admits only the installed local credential: the cli on this host.
func (s *Service) serveLocal(w http.ResponseWriter, r *http.Request) {
	credential, ok := auth.Presented(r)
	if !ok || !s.local.Equal(credential) {
		writeError(w, &Error{Code: "Unauthenticated", Message: "installed local credential required", Status: 401})
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/v1/local/status":
		s.mu.Lock()
		status := s.status()
		s.mu.Unlock()
		writeJSON(w, 200, status)
	case r.Method == "PUT" && r.URL.Path == "/v1/local/network":
		var input struct {
			Origin string `json:"origin"`
		}
		if err := readBody(r, &input); err != nil {
			writeError(w, err)
			return
		}
		status, err := s.setOrigin(r.Context(), input.Origin)
		respond(w, status, err)
	case r.Method == "POST" && r.URL.Path == "/v1/local/join":
		var input struct {
			Invitation Invitation `json:"invitation"`
			Name       string     `json:"name"`
		}
		if err := readBody(r, &input); err != nil {
			writeError(w, err)
			return
		}
		status, err := s.enroll(r.Context(), input.Invitation, input.Name)
		respond(w, status, err)
	case r.Method == "POST" && r.URL.Path == "/v1/local/apply":
		if err := emptyBody(r); err != nil {
			writeError(w, err)
			return
		}
		status, err := s.localApply(r.Context())
		respond(w, status, err)
	case r.Method == "POST" && r.URL.Path == "/v1/local/recover":
		if err := emptyBody(r); err != nil {
			writeError(w, err)
			return
		}
		status, err := s.recover()
		respond(w, status, err)
	default:
		http.NotFound(w, r)
	}
}

// events streams revision hints, one per state revision. It authenticates again
// on every wake, so a removed caller's stream ends at the next commit.
func (s *Service) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, errors.New("streaming unavailable"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	var sent uint64 // revisions start at 1
	for {
		s.mu.Lock()
		_, err := s.authenticate(r)
		revision, changed := s.doc.Fleet.State.StateRevision, s.changed
		s.mu.Unlock()
		if err != nil {
			return
		}
		if revision != sent {
			if _, err := fmt.Fprintf(w, "event: revision\ndata: {\"stateRevision\":%d}\n\n", revision); err != nil {
				return
			}
			flusher.Flush()
			sent = revision
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
	}
}

func invalidRequest() error {
	return &Error{Code: "InvalidRequest", Message: "the request is not valid", Status: 400}
}

// readBody decodes one gateway request body strictly: it is network ingress.
func readBody(r *http.Request, target any) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.Header.Get("Content-Encoding") != "" {
		return invalidRequest()
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maximumRequestBytes+1))
	if err != nil {
		return invalidRequest()
	}
	if len(data) > maximumRequestBytes {
		return &Error{Code: "RequestTooLarge", Message: "the request is too large", Status: 413}
	}
	if strictjson.Decode(data, target) != nil {
		return invalidRequest()
	}
	return nil
}
func emptyBody(r *http.Request) error {
	if r.Header.Get("Content-Type") != "" || r.Header.Get("Content-Encoding") != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return invalidRequest()
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 1))
	if err != nil || len(data) != 0 {
		return invalidRequest()
	}
	return nil
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value) // a disconnected client cannot be answered
}
func respond(w http.ResponseWriter, value any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, value)
}

// writeError answers {code,message}; an untyped error is an internal failure.
func writeError(w http.ResponseWriter, err error) {
	var typed *Error
	if !errors.As(err, &typed) {
		typed = &Error{Code: "InternalError", Message: "skid could not complete the request", Status: 500}
	}
	writeJSON(w, typed.Status, typed)
}
