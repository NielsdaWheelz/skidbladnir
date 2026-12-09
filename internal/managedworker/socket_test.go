package managedworker

import "testing"

func TestAttentionAcceptsFullReviewControls(t *testing.T) {
	attention := responseLimit(Request{Op: "orchestration-attention"})
	controls := responseLimit(Request{Op: "review-controls"})
	if attention != controls {
		t.Fatalf("same worker view has conflicting response limits: attention %d, controls %d", attention, controls)
	}
}
