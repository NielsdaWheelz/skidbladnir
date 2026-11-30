package fleetclient

import (
	"context"
	"encoding/json"
	"net/url"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type ProfileUsage struct {
	api.Profile
	ReadState     string           `json:"readState"`
	Report        *api.QuotaReport `json:"report,omitempty"`
	ClaudeAccount string           `json:"claudeAccount,omitempty"`
	Claude        *api.ClaudeUsage `json:"-"` // Resolved desktop reading.
}

type ProfileUsagePeer struct {
	Label          string
	Machine        string
	OK             bool
	Error          *Failure
	ObservedAt     time.Time
	ReceivedAt     time.Time
	Profiles       []ProfileUsage
	ClaudeAccounts []api.ClaudeUsage
}

// ProfileUsage reads every peer's usage, independently of inventories.
func (client *Client) ProfileUsage(parent context.Context) []ProfileUsagePeer {
	return client.readUsage(parent, "profile_usage")
}

// RunClaudeUsage keeps local history current while both displays are closed.
// It pulls every enrolled gateway at startup and once a minute until shutdown.
func (client *Client) RunClaudeUsage(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		client.readUsage(ctx, "claude_usage")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (client *Client) readUsage(parent context.Context, operation string) []ProfileUsagePeer {
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	peers := client.peerSnapshot()
	rows := make([]ProfileUsagePeer, len(peers))
	var pending sync.WaitGroup
	for index, selected := range peers {
		pending.Go(func() {
			result := client.call(ctx, selected, operation, "", nil)
			row := ProfileUsagePeer{Label: selected.Label, Machine: selected.Machine, OK: result.OK, Error: result.Error}
			if result.OK {
				row = result.Value.(ProfileUsagePeer)
			}
			rows[index] = row
		})
	}
	pending.Wait()
	return rows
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
