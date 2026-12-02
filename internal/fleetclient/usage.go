package fleetclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type ProfileUsagePeer struct {
	Machine                string
	Error                  *Failure
	ObservedAt, ReceivedAt time.Time
	Profiles               []api.ProfileUsage
	ClaudeAccounts         []api.ClaudeUsage
}

// ProfileUsage reads every peer's usage, independently of inventories.
func (client *Client) ProfileUsage(parent context.Context) []ProfileUsagePeer {
	return client.readUsage(parent, api.ProfileUsagePath)
}

// RunClaudeUsage keeps local history current while both displays are closed.
// It pulls every enrolled gateway at startup and once a minute until shutdown.
func (client *Client) RunClaudeUsage(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		client.readUsage(ctx, api.ClaudeUsagePath)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (client *Client) readUsage(parent context.Context, path string) []ProfileUsagePeer {
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	peers := client.peerSnapshot()
	rows := make([]ProfileUsagePeer, len(peers))
	var pending sync.WaitGroup
	route := wireRoute{method: http.MethodGet, path: path, status: http.StatusOK}
	for index, selected := range peers {
		pending.Go(func() {
			row := &rows[index]
			row.Machine = selected.Machine
			encoded, failure := client.exchange(ctx, selected, "usage", route, nil, MaximumInventoryBytes)
			if failure != nil {
				row.Error = failure
			} else if !row.accept(encoded, time.Now()) {
				row.Error = Failed("protocol_error", "not_sent").Error
			} else {
				client.rememberClaudePeer(ctx, *row)
			}
		})
	}
	pending.Wait()
	return rows
}

// accept publishes the receipt time and summary fields only for a report from this machine.
func (row *ProfileUsagePeer) accept(encoded []byte, receivedAt time.Time) bool {
	var value api.ProfileUsageReport
	if json.Unmarshal(encoded, &value) != nil || value.Machine.Handle != row.Machine || value.ObservedAt.IsZero() || value.Profiles == nil || value.ClaudeAccounts == nil {
		return false
	}
	for i := range value.Profiles {
		profile := &value.Profiles[i]
		switch profile.Provider {
		case "Codex":
			if !validCodexUsage(*profile, value.ObservedAt) {
				return false
			}
		case "Claude":
			if profile.ReadState != "ok" && profile.ReadState != "unavailable" && profile.ReadState != "no_login" {
				return false
			}
		default:
			return false
		}
		// Only a detail read can supply hydrated account identity.
		profile.AccountLabel, profile.WorkspaceLabel, profile.Plan = "", "", ""
	}
	row.ObservedAt, row.ReceivedAt = value.ObservedAt, receivedAt
	row.Profiles, row.ClaudeAccounts = value.Profiles, value.ClaudeAccounts
	return true
}

// UsageDetail observes exactly one configured profile on its requested machine.
func (client *Client) UsageDetail(parent context.Context, machine, key string) (api.UsageDetail, *Failure) {
	host, found := client.peerByMachine(machine)
	if !found {
		return api.UsageDetail{}, Failed("machine_unknown", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	result := client.call(ctx, host, "usage_detail", url.PathEscape(key), nil)
	if !result.OK {
		return api.UsageDetail{}, result.Error
	}
	detail := result.Value.(api.UsageDetail)
	if detail.Profile.Key != key {
		return api.UsageDetail{}, Failed("protocol_error", "not_sent").Error
	}
	return detail, nil
}

// Decode grant entries independently. A partial response can measure a count
// and describe individual grants without establishing the account's next expiry.
func decodeUsageDetail(encoded []byte, machine string) (api.UsageDetail, bool) {
	var wire struct {
		api.UsageDetail
		Profile struct {
			api.ProfileUsage
			Report *struct {
				api.QuotaReport
				Grants json.RawMessage `json:"grants"`
			} `json:"report"`
		} `json:"profile"`
	}
	if json.Unmarshal(encoded, &wire) != nil || wire.Machine.Handle != machine || wire.ObservedAt.IsZero() {
		return api.UsageDetail{}, false
	}
	profile := wire.Profile.ProfileUsage
	if report := wire.Profile.Report; report != nil {
		profile.Report = &report.QuotaReport
		var entries []json.RawMessage
		if json.Unmarshal(report.Grants, &entries) == nil && entries != nil {
			ids := make(map[string]int, len(entries))
			terms := make([]api.QuotaGrant, 0, len(entries))
			for _, entry := range entries {
				var identity struct{ ID string }
				if json.Unmarshal(entry, &identity) == nil {
					ids[identity.ID]++
				}
				var grant api.QuotaGrant
				if strictjson.Decode(entry, &grant) == nil && strings.TrimSpace(grant.ID) != "" &&
					grant.Type == "codexRateLimits" && !strings.ContainsFunc(grant.ID, displaytext.IsControl) &&
					!strings.ContainsFunc(grant.Title, displaytext.IsControl) && !strings.ContainsFunc(grant.Description, displaytext.IsControl) {
					terms = append(terms, grant)
				}
			}
			for _, grant := range terms {
				if ids[grant.ID] == 1 {
					profile.Report.Grants = append(profile.Report.Grants, grant)
				}
			}
		}
	}
	value := wire.UsageDetail
	value.Profile = profile
	switch profile.Provider {
	case "Codex":
		if value.ClaudeUsage != nil || !validCodexUsage(profile, value.ObservedAt) {
			return api.UsageDetail{}, false
		}
	case "Claude":
		if profile.Report != nil ||
			profile.ReadState != "ok" && profile.ReadState != "unavailable" && profile.ReadState != "no_login" ||
			(profile.ClaudeAccount != "") != (profile.ReadState == "ok") ||
			value.ClaudeUsage != nil && (profile.ClaudeAccount == "" || value.ClaudeUsage.Account != profile.ClaudeAccount) {
			return api.UsageDetail{}, false
		}
	default:
		return api.UsageDetail{}, false
	}
	return value, true
}

func validCodexUsage(profile api.ProfileUsage, observedAt time.Time) bool {
	if profile.ClaudeAccount != "" {
		return false
	}
	switch profile.ReadState {
	case "ok":
		return profile.Report != nil && !profile.Report.ReportedAt.IsZero() && !profile.Report.ReportedAt.After(observedAt)
	case "unavailable", "no_login":
		return profile.Report == nil
	default:
		return false
	}
}

// RedeemQuota sends one confirmed request to its pinned machine and profile.
func (client *Client) RedeemQuota(parent context.Context, machine, key string, input api.QuotaRedeem) (api.QuotaRedeemResult, *Failure) {
	host, found := client.peerByMachine(machine)
	if !found {
		return api.QuotaRedeemResult{}, Failed("machine_unknown", "not_sent").Error
	}
	body, err := json.Marshal(input)
	if err != nil || len(body) > MaximumInputBytes {
		return api.QuotaRedeemResult{}, Failed("invalid_input", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	result := client.call(ctx, host, "quota_redeem", url.PathEscape(key), body)
	if !result.OK {
		return api.QuotaRedeemResult{}, result.Error
	}
	return result.Value.(api.QuotaRedeemResult), nil
}
