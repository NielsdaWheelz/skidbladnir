package api

// PredecessorSnapshot names one frozen predecessor and the exact live
// successors the converter will register. Nodes are ordered by instance id.
type PredecessorSnapshot struct {
	Fleet        string            `json:"fleet"`
	Capabilities HostCapabilities  `json:"host"`
	Generation   string            `json:"generation"`
	Ledger       string            `json:"ledger"`
	Roster       map[string]string `json:"roster"`
	Nodes        []PredecessorNode `json:"nodes"`
}

type PredecessorNode struct {
	Live      LiveTarget        `json:"live"`
	Node      BranchNode        `json:"node"`
	SessionID RecoverySessionID `json:"sessionId,omitempty"`
}

// Decision is the durable digest of the fleet-wide set of frozen snapshots.
type PredecessorPublication struct {
	SnapshotDigest string              `json:"snapshotSha256"`
	Snapshot       PredecessorSnapshot `json:"snapshot"`
	Decision       string              `json:"decision,omitempty"`
}
