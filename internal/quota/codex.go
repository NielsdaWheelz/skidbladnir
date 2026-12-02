package quota

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/coder/websocket"
)

// One initialized connection pins the native socket for the entire exchange.
func openCodex(ctx context.Context, profile agentruntime.Profile) *websocket.Conn {
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", agentruntime.CodexEndpoint(profile))
	}}
	c, _, err := websocket.Dial(ctx, "ws://localhost/", &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		return nil
	}
	c.SetReadLimit(4 << 20)
	const initialize = `{"id":1,"method":"initialize","params":{"capabilities":{"experimentalApi":false},"clientInfo":{"name":"skidbladnir","title":"skidbladnir","version":"1"}}}`
	if c.Write(ctx, websocket.MessageText, []byte(initialize)) != nil || reply(ctx, c, "1") == nil ||
		c.Write(ctx, websocket.MessageText, []byte(`{"method":"initialized"}`)) != nil {
		c.CloseNow()
		return nil
	}
	return c
}

func reply(ctx context.Context, c *websocket.Conn, id string) json.RawMessage {
	for {
		kind, frame, err := c.Read(ctx)
		var message map[string]json.RawMessage
		if err != nil || kind != websocket.MessageText || strictjson.Decode(frame, &message) != nil {
			return nil
		}
		if _, fromServer := message["method"]; fromServer {
			continue
		}
		if message["error"] != nil || string(message["id"]) != id {
			return nil
		}
		return message["result"]
	}
}

type codexLogin struct {
	signedOut                          bool
	kind, user, email, workspace, plan string
}

func (login codexLogin) principal() string {
	if strings.TrimSpace(login.user) == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("codex-user\x00"+login.user)))
}

func readLogin(ctx context.Context, c *websocket.Conn, id string) codexLogin {
	req := []byte(`{"id":` + id + `,"method":"account/read","params":{"refreshToken":false}}`)
	if c.Write(ctx, websocket.MessageText, req) != nil {
		return codexLogin{}
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(reply(ctx, c, id), &result) != nil {
		return codexLogin{}
	}
	if string(result["account"]) == "null" {
		return codexLogin{signedOut: true}
	}
	var account map[string]json.RawMessage
	if json.Unmarshal(result["account"], &account) != nil {
		return codexLogin{}
	}
	kind, _ := displayText(account["type"])
	if kind != "chatgpt" {
		return codexLogin{kind: kind}
	}
	user, _ := displayText(result["userId"])
	email, _ := displayText(account["email"])
	workspace, _ := displayText(account["workspaceName"])
	plan, _ := displayText(account["planType"])
	return codexLogin{kind: kind, user: user, email: email, workspace: workspace, plan: plan}
}

type codexObservation struct {
	report    *api.QuotaReport
	state     BindingState
	bindingAt time.Time
	principal string
}

func observeCodex(ctx context.Context, profile agentruntime.Profile, details bool) codexObservation {
	connection := openCodex(ctx, profile)
	if connection == nil {
		return codexObservation{state: BindingInconclusive, bindingAt: time.Now().UTC()}
	}
	defer connection.CloseNow()
	return readCodex(ctx, connection, details)
}

func readCodex(ctx context.Context, c *websocket.Conn, details bool) codexObservation {
	before := readLogin(ctx, c, "2")
	observed := codexObservation{state: BindingInconclusive, bindingAt: time.Now().UTC(), principal: before.principal()}
	if before.signedOut {
		observed.state = BindingSignedOut
		return observed
	}
	if before.kind != "" && before.kind != "chatgpt" {
		observed.state = BindingChanged
		return observed
	}
	request := []byte(`{"id":3,"method":"account/rateLimits/read","params":{"excludeResetCreditDetails":` + strconv.FormatBool(!details) + `}}`)
	var raw json.RawMessage
	if c.Write(ctx, websocket.MessageText, request) == nil {
		raw = reply(ctx, c, "3")
	}
	measuredAt := time.Now().UTC()
	at := measuredAt.Truncate(time.Microsecond)
	after := readLogin(ctx, c, "4")
	afterAt := time.Now().UTC()
	principal := after.principal()
	if after.signedOut {
		observed.bindingAt, observed.principal, observed.state = afterAt, "", BindingSignedOut
		return observed
	}
	if after.kind != "" && after.kind != "chatgpt" ||
		principal != "" && observed.principal != "" && principal != observed.principal {
		observed.bindingAt, observed.principal, observed.state = afterAt, principal, BindingChanged
		return observed
	}
	if principal != "" {
		observed.bindingAt, observed.principal = afterAt, principal
	}
	var fields map[string]json.RawMessage
	if before.kind != "chatgpt" || before != after || observed.principal == "" || json.Unmarshal(raw, &fields) != nil {
		return observed
	}
	workspace, _ := displayText(fields["accountId"])
	if strings.TrimSpace(workspace) == "" {
		return observed
	}
	report := &api.QuotaReport{
		ReportedAt: at, Seat: fmt.Sprintf("%x", sha256.Sum256([]byte("codex-seat\x00"+before.user+"\x00"+workspace))),
		AccountLabel: before.email, WorkspaceLabel: before.workspace,
	}
	readMeters(fields, report)
	if before.plan != "" {
		report.Plan = before.plan
	}
	var summary map[string]json.RawMessage
	if json.Unmarshal(fields["rateLimitResetCredits"], &summary) == nil {
		count, err := strconv.Atoi(string(summary["availableCount"]))
		if err == nil && count >= 0 {
			report.BankedCount = &count
			if details {
				report.Grants = selectableGrants(summary["credits"], count, at)
			}
		}
	}
	// The rate-limit reply supplied the workspace id. The later login reply
	// verifies attribution without making the earlier binding newer.
	observed.report, observed.state, observed.bindingAt = report, BindingVerified, measuredAt
	return observed
}

// The default bucket owns the compact 5h/7d projection. Each named bucket
// keeps its own windows even when its durations match another bucket.
func readMeters(fields map[string]json.RawMessage, report *api.QuotaReport) {
	fallback := decodeMeter("", fields["rateLimits"], report)
	var named map[string]json.RawMessage
	if json.Unmarshal(fields["rateLimitsByLimitId"], &named) == nil {
		for id, raw := range named {
			if strings.TrimSpace(id) == "" || !cleanText(id) {
				continue
			}
			if meter := decodeMeter(id, raw, nil); len(meter.Windows) > 0 {
				report.Meters = append(report.Meters, meter)
			}
		}
	}
	if len(report.Meters) == 0 && len(fallback.Windows) > 0 {
		report.Meters = []api.QuotaMeter{fallback}
	}
	slices.SortFunc(report.Meters, func(a, b api.QuotaMeter) int { return strings.Compare(a.ID, b.ID) })
}

func decodeMeter(id string, raw json.RawMessage, compact *api.QuotaReport) api.QuotaMeter {
	var snapshot map[string]json.RawMessage
	if json.Unmarshal(raw, &snapshot) != nil || snapshot == nil {
		return api.QuotaMeter{}
	}
	var fiveHour, sevenDay *api.QuotaWindow
	if compact != nil {
		id, _ = displayText(snapshot["limitId"])
		if strings.TrimSpace(id) == "" {
			id = "codex"
		}
	}
	label, _ := displayText(snapshot["limitName"])
	m := api.QuotaMeter{ID: id, Label: label, Windows: []api.QuotaMeterWindow{}}
	for _, position := range []string{"primary", "secondary"} {
		window, valid := decodeWindow(snapshot[position])
		if compact != nil {
			var slot **api.QuotaWindow
			switch window.DurationMinutes {
			case 300:
				slot = &fiveHour
			case 10080:
				slot = &sevenDay
			}
			// A malformed duration cannot be assigned to a slot. Malformed data in
			// an unrelated duration never invalidates the compact projection.
			if !valid && (window.DurationMinutes == 0 || slot != nil) {
				return api.QuotaMeter{}
			}
			if slot != nil {
				if *slot != nil {
					return api.QuotaMeter{}
				}
				*slot = &api.QuotaWindow{UsedPercent: window.UsedPercent, ResetsAt: window.ResetsAt}
			}
		}
		if valid && window.DurationMinutes > 0 {
			m.Windows = append(m.Windows, window)
		}
	}
	if compact != nil {
		compact.FiveHour, compact.SevenDay = fiveHour, sevenDay
		compact.Plan, _ = displayText(snapshot["planType"])
	}
	return m
}

// A missing window or duration is a valid omission. A known duration is
// returned even when its amount is malformed so the compact reader can decide
// whether its own meter was affected.
func decodeWindow(raw json.RawMessage) (api.QuotaMeterWindow, bool) {
	var window api.QuotaMeterWindow
	if absent(raw) {
		return window, true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return window, false
	}
	if absent(fields["windowDurationMins"]) {
		return window, true
	}
	duration, err := strconv.Atoi(string(fields["windowDurationMins"]))
	if err != nil {
		return window, false
	}
	window.DurationMinutes = duration
	if duration <= 0 {
		return window, true
	}
	used, err := strconv.ParseInt(string(fields["usedPercent"]), 10, 64)
	if err != nil || used < 0 {
		return window, false
	}
	reset, ok := nativeTime(fields["resetsAt"])
	window.UsedPercent, window.ResetsAt = float64(used), reset
	return window, ok
}

func absent(raw json.RawMessage) bool { return raw == nil || string(raw) == "null" }

// The provider timestamps are Unix seconds. Only an explicit null is a
// non-expiring grant; a window, independently, may omit its deadline.
func nativeTime(raw json.RawMessage) (*time.Time, bool) {
	if absent(raw) {
		return nil, true
	}
	s, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || s <= -62135596800 || s > 253402300799 {
		return nil, false
	}
	t := time.Unix(s, 0).UTC()
	return &t, true
}

func cleanText(s string) bool {
	return !strings.ContainsFunc(s, displaytext.IsControl)
}

func displayText(raw json.RawMessage) (string, bool) {
	var s string
	if absent(raw) {
		return "", true
	}
	if json.Unmarshal(raw, &s) != nil || !cleanText(s) {
		return "", false
	}
	return s, true
}

func selectableGrants(raw json.RawMessage, count int, now time.Time) []api.QuotaGrant {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return nil
	}
	grants := []api.QuotaGrant{}
	if count == 0 {
		return grants
	}
	rows := make([]map[string]json.RawMessage, 0, len(entries))
	ids := make(map[string]int, len(entries))
	for _, entry := range entries {
		var row map[string]json.RawMessage
		if json.Unmarshal(entry, &row) == nil && row != nil {
			rows = append(rows, row)
			id, _ := displayText(row["id"])
			ids[id]++
		}
	}
	for _, row := range rows {
		id, _ := displayText(row["id"])
		kind, _ := displayText(row["resetType"])
		status, _ := displayText(row["status"])
		if strings.TrimSpace(id) == "" || ids[id] != 1 || kind != "codexRateLimits" || status != "available" || row["expiresAt"] == nil {
			continue
		}
		expiry, valid := nativeTime(row["expiresAt"])
		title, titleOK := displayText(row["title"])
		description, descOK := displayText(row["description"])
		if !valid || expiry != nil && !expiry.After(now) || !titleOK || !descOK {
			continue
		}
		grants = append(grants, api.QuotaGrant{ID: id, Type: "codexRateLimits", Title: title, Description: description, ExpiresAt: expiry})
	}
	if len(grants) > count {
		return nil
	}
	slices.SortFunc(grants, func(a, b api.QuotaGrant) int { return strings.Compare(a.ID, b.ID) })
	return grants
}

var (
	ErrResetTarget  = errors.New("reset target or terms are unavailable or changed")
	ErrResetUnknown = errors.New("provider reset outcome unknown")
)

// Redeem dispatches once on the socket that supplied the fresh account and
// selected terms. The native RPC accepts a credit ID but no expected seat.
func (o *Observer) Redeem(parent context.Context, key agentruntime.ProfileKey, req api.QuotaRedeem, authorize func(Usage, bool) (release func(), allowed bool)) (api.QuotaRedeemResult, error) {
	var empty api.QuotaRedeemResult
	ctx, done := context.WithTimeout(parent, 13*time.Second)
	defer done()
	rev := o.manager.SettingsRevision()
	profile, ok := o.manager.Profile(key)
	if !ok || profile.Provider != agentruntime.ProviderCodex || req.Count == nil || *req.Count < 1 {
		return empty, ErrResetTarget
	}
	scope, err := agentruntime.AccountScope(profile)
	if err != nil || req.AccountScope != scope {
		return empty, ErrResetTarget
	}
	// Leave time for the upstream mutation within the 15 s client deadline.
	preflight, cancel := context.WithTimeout(ctx, readTimeout)
	c := openCodex(preflight, profile)
	usage := Usage{Profile: profile, Scope: scope, BindingState: BindingInconclusive, BindingAt: time.Now().UTC()}
	if c != nil {
		defer c.CloseNow()
		usage.applyCodex(readCodex(preflight, c, true))
	}
	cancel()
	report := usage.Report
	currentScope, scopeErr := agentruntime.AccountScope(profile)
	expires := req.Grant.ExpiresAt
	match := report != nil && report.Seat == req.Seat && report.BankedCount != nil && *report.BankedCount == *req.Count &&
		slices.ContainsFunc(report.Grants, req.Grant.Equal) &&
		scopeErr == nil && currentScope == scope && o.manager.SettingsRevision() == rev && ctx.Err() == nil &&
		(expires == nil || expires.After(time.Now()))
	payload, err := json.Marshal(struct {
		ID     int               `json:"id"`
		Method string            `json:"method"`
		Params map[string]string `json:"params"`
	}{5, "account/rateLimitResetCredit/consume", map[string]string{"idempotencyKey": req.RequestID, "creditId": req.Grant.ID}})
	if err != nil {
		return empty, err
	}
	release, allowed := authorize(usage, match)
	if !allowed {
		return empty, ErrResetTarget
	}
	if !match || o.manager.SettingsRevision() != rev || ctx.Err() != nil || expires != nil && !expires.After(time.Now()) {
		release()
		return empty, ErrResetTarget
	}
	writeErr := c.Write(ctx, websocket.MessageText, payload)
	release()
	if writeErr != nil {
		return empty, ErrResetUnknown
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(reply(ctx, c, "5"), &result) != nil {
		return empty, ErrResetUnknown
	}
	outcome, ok := displayText(result["outcome"])
	if !ok {
		return empty, ErrResetUnknown
	}
	switch outcome {
	case "reset", "alreadyRedeemed", "noCredit", "nothingToReset":
		return api.QuotaRedeemResult{Outcome: outcome}, nil
	default:
		return empty, ErrResetUnknown
	}
}
