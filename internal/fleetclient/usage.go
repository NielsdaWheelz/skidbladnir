package fleetclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
)

func (client *Client) ReadProfileUsage(parent context.Context, detailKeys []string) ([]api.QuotaProfileView, *Failure) {
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	query := make(url.Values)
	for _, key := range detailKeys {
		query.Add("detail", key)
	}
	path := api.QuotaProfilesPath
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	local := client.quotaConfiguration()
	target := local.Target(local.Machine)
	data, failure := client.exchange(ctx, peer{Target: target}, "quota_profiles", wireRoute{http.MethodGet, path, false, http.StatusOK}, nil, MaximumInventoryBytes)
	if failure != nil {
		return nil, failure
	}
	var result api.QuotaProfiles
	local = client.quotaConfiguration()
	if json.Unmarshal(data, &result) != nil || result.Version != api.QuotaProtocol || result.FleetID != local.FleetID || result.ConfigRevision != local.ConfigRevision || result.Profiles == nil {
		return nil, Failed("protocol_error", "not_sent").Error
	}
	return result.Profiles, nil
}

func (client *Client) PrepareQuotaReset(parent context.Context, key string) (api.QuotaPreparation, *Failure) {
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	local := client.quotaConfiguration()
	target := local.Target(local.Machine)
	path := api.QuotaProfilesPath + "/" + url.PathEscape(key) + "/prepare"
	data, failure := client.exchange(ctx, peer{Target: target}, "quota_prepare", wireRoute{http.MethodGet, path, false, http.StatusOK}, nil, MaximumInventoryBytes)
	if failure != nil {
		return api.QuotaPreparation{}, failure
	}
	var result api.QuotaPreparation
	local = client.quotaConfiguration()
	if json.Unmarshal(data, &result) != nil || result.Version != api.QuotaProtocol || result.FleetID != local.FleetID || result.ConfigRevision != local.ConfigRevision || result.View.Key != key {
		return api.QuotaPreparation{}, Failed("protocol_error", "not_sent").Error
	}
	return result, nil
}

func (client *Client) quotaConfiguration() fleet.Local {
	client.mu.RLock()
	defer client.mu.RUnlock()
	return client.quotaLocal
}

// ReadHostQuota reads one gateway, with no recursion into its fleet projection.
func (client *Client) ReadHostQuota(ctx context.Context, target fleet.Target, active bool, key string) (api.HostQuota, bool) {
	path := api.QuotaEvidencePath
	if active {
		path = api.QuotaObservationPath
		if key != "" {
			path += "/" + url.PathEscape(key)
		}
	}
	data, failure := client.exchange(ctx, peer{Target: target}, "host_quota", wireRoute{http.MethodGet, path, false, http.StatusOK}, nil, MaximumInventoryBytes)
	var result api.HostQuota
	if failure != nil || json.Unmarshal(data, &result) != nil || result.Version != api.QuotaProtocol || result.Evidence.Binding.Machine != target.Machine {
		return api.HostQuota{}, false
	}
	return result, true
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

// RetainedProfileUsage projects the last adopted configuration and local evidence without network access.
func (client *Client) RetainedProfileUsage() []api.QuotaProfileView {
	local := client.quotaConfiguration()
	if local.FleetID == "" {
		return nil
	}
	bindings, _ := quota.LoadBindings(client.directory)
	accounts, _ := quota.LoadAccounts(client.directory)
	return quota.Project(local.QuotaProfiles, quota.CurrentBindings(local, bindings), accounts, time.Now())
}

// QuotaConfigRevision identifies the fleet's adopted quota declarations.
func (client *Client) QuotaConfigRevision() (fleetID string, revision uint64) {
	local := client.quotaConfiguration()
	return local.FleetID, local.ConfigRevision
}
