package managedworker

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// The worker answers from its active provider attachment. This read does not
// open a thread, fetch a review page or wait for provider controls.
type BirthWitness struct {
	Protocol     string `json:"session_protocol"`
	Provider     string `json:"provider"`
	Generation   string `json:"generation"`
	NativeThread string `json:"native_thread"`
	Thread       string `json:"thread"`
	Account      string `json:"account"`
	Epoch        string `json:"epoch"`
	Ready        bool   `json:"ready"`
}

func ObserveBirth(ctx context.Context, socket string, pid process.PID, start process.StartIdentity) (BirthWitness, error) {
	if pid <= 0 || start == "" {
		return BirthWitness{}, process.ErrForegroundMismatch
	}
	peer := process.Observation{PID: pid, StartIdentity: start}
	var witness BirthWitness
	err := exchange(ctx, socket, Request{Op: "lifecycle-birth"}, &witness, 2048, &peer)
	return witness, err
}

// v0.39's ordinary session handshake is sufficient during a gated adoption
// when its account and generation journal also match this kernel peer.
func LegacyBirthHandshake(ctx context.Context, socket string, pid process.PID, start process.StartIdentity) (ReviewComposition, error) {
	if pid <= 0 || start == "" {
		return ReviewComposition{}, process.ErrForegroundMismatch
	}
	peer := process.Observation{PID: pid, StartIdentity: start}
	var result ReviewComposition
	err := exchange(ctx, socket, Request{Op: "session-protocol"}, &result, 32<<10, &peer)
	return result, err
}
