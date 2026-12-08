package api

// RestoreSurvey comes from the authenticated durable authority of one enrolled computer.
type RestoreSurvey struct {
	Membership   string            `json:"membership"`
	Epoch        int64             `json:"epoch,omitempty"`
	Recovery     StoreIncarnation  `json:"recovery,omitempty"`
	Held         bool              `json:"held,omitempty"`
	Capabilities HostCapabilities  `json:"capabilities"`
	Family       string            `json:"family"`
	Blocker      string            `json:"blocker,omitempty"`
	Roster       map[string]string `json:"roster,omitempty"`
}

type RestoreSweep struct {
	Epoch    int64            `json:"epoch,omitempty"`
	Family   string           `json:"family,omitempty"`
	Action   string           `json:"action"`
	Peer     StoreIncarnation `json:"peer,omitempty"`
	Recovery StoreIncarnation `json:"recovery,omitempty"`
}
