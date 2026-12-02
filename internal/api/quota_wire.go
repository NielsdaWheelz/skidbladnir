package api

const (
	QuotaProtocol        = 2
	QuotaProfilesPath    = "/v1/quota/v2/profiles"
	QuotaObservationPath = "/v1/quota/v2/host/observe"
	QuotaEvidencePath    = "/v1/quota/v2/host/evidence"
)

type QuotaProfiles struct {
	Version        int                `json:"version"`
	FleetID        string             `json:"fleetId"`
	ConfigRevision uint64             `json:"configRevision"`
	Profiles       []QuotaProfileView `json:"profiles"`
}

type QuotaPreparation struct {
	Version        int              `json:"version"`
	FleetID        string           `json:"fleetId"`
	ConfigRevision uint64           `json:"configRevision"`
	View           QuotaProfileView `json:"view"`
	Route          *QuotaResetRoute `json:"route,omitempty"`
}

// QuotaResetRoute is an action credential for the confirming client. It never enters a profile view.
type QuotaResetRoute struct {
	Machine      string       `json:"machine"`
	AccountScope string       `json:"accountScope"`
	Seat         string       `json:"seat"`
	Count        int          `json:"count"`
	Order        QuotaOrder   `json:"order"`
	Grants       []QuotaGrant `json:"grants"`
}

type HostQuota struct {
	Version  int              `json:"version"`
	Evidence QuotaEvidence    `json:"evidence"`
	Route    *QuotaResetRoute `json:"route,omitempty"`
}
