package gateway

import (
	"errors"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
)

func (gateway *Gateway) readProfileUsage(writer http.ResponseWriter, request *http.Request) {
	observed, err := gateway.quota.Observe(request.Context(), request.URL.Path == api.ClaudeUsagePath)
	if err != nil {
		writeError(writer, errorInternal)
		return
	}
	if observed.HistoryUnavailable {
		gateway.logger.Warn("Quota.ClaudeHistoryUnavailable")
	}
	// The wire needs an empty array when the host declares no provider profiles.
	document := api.ProfileUsageReport{
		Machine: gateway.apiMachine(), ObservedAt: observed.ObservedAt,
		Profiles: make([]api.ProfileUsage, len(observed.Profiles)), ClaudeAccounts: observed.ClaudeAccounts,
	}
	for index, usage := range observed.Profiles {
		document.Profiles[index] = profileUsage(usage)
	}
	writeJSON(writer, http.StatusOK, document, &errorInternal)
}

func profileUsage(usage quota.Usage) api.ProfileUsage {
	readState := usage.Claude.ReadState
	switch {
	case usage.Report != nil:
		readState = "ok"
	case usage.CodexSignedOut:
		readState = "no_login"
	case readState == "":
		readState = "unavailable"
	}
	return api.ProfileUsage{Profile: apiProfile(usage.Profile), ReadState: readState, Report: usage.Report, ClaudeAccount: usage.Claude.Reading.Account}
}

func (g *Gateway) readUsageDetail(w http.ResponseWriter, r *http.Request) {
	observed, err := g.quota.Detail(r.Context(), agentruntime.ProfileKey(r.PathValue("key")))
	if err != nil {
		writeError(w, errorInternal)
		return
	}
	if len(observed.Profiles) == 0 {
		writeError(w, errorProfileUnknown)
		return
	}
	if observed.HistoryUnavailable {
		g.logger.Warn("Quota.ClaudeHistoryUnavailable")
	}
	usage := observed.Profiles[0]
	detail := api.UsageDetail{Machine: g.apiMachine(), ObservedAt: observed.ObservedAt, Profile: profileUsage(usage)}
	if len(observed.ClaudeAccounts) > 0 {
		detail.ClaudeUsage = &observed.ClaudeAccounts[0]
		detail.Profile.AccountLabel = usage.Claude.AccountLabel
		detail.Profile.WorkspaceLabel = usage.Claude.WorkspaceLabel
		detail.Profile.Plan = usage.Claude.Plan
	}
	writeJSON(w, http.StatusOK, detail, &errorInternal)
}

func (g *Gateway) redeemUsage(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.QuotaRedeem](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(input.RequestID) || input.Seat == "" || input.AccountScope == "" || input.Grant.ID == "" {
		writeError(w, errorInvalidRequest)
		return
	}
	result, err := g.quota.Redeem(r.Context(), agentruntime.ProfileKey(r.PathValue("key")), input)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result, nil)
	case errors.Is(err, quota.ErrResetTarget):
		writeError(w, apiError{api.Error{Code: "ResetTargetUnavailable", Message: "The account or grant is unavailable or has changed. Refresh usage details before confirming a reset."}, http.StatusConflict})
	case errors.Is(err, quota.ErrResetUnknown):
		writeError(w, apiError{api.Error{Code: "ResetOutcomeUnknown", Message: "The provider did not confirm the outcome. Refresh usage to check the selected account.", Dispatch: "unknown"}, http.StatusBadGateway})
	default:
		writeError(w, errorInternal)
	}
}
