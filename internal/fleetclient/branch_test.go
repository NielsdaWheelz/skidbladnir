package fleetclient

import "testing"

func TestBranchSessionRetainsOwnedPaneGeneration(t *testing.T) {
	ref := Reference{Machine: "host", TmuxID: "$1", IdentityToken: "lifetime", PaneID: "%1"}
	current := ref
	current.Generation = "48b817ce-4333-4a43-81a7-b546e5905118"
	inventory := Peer{OK: true, Sessions: []Session{{Ref: Ref{current}}}}

	for _, requested := range []Reference{ref, current} {
		row, failure := inventory.branchSession(requested)
		if failure != nil || row.Ref.Reference != current {
			t.Fatalf("preview must retain the pane generation: got %+v, %v", row.Ref.Reference, failure)
		}
	}
	inventory.Sessions[0].Ref.Generation = "41c2b317-cd63-4770-adcb-32898115c545"
	if _, failure := inventory.branchSession(current); failure == nil {
		t.Fatal("matched a replacement shell in the same pane")
	}
	inventory.Sessions[0].Ref.PaneID = "%2"
	if _, failure := inventory.branchSession(ref); failure == nil {
		t.Fatal("matched a different pane to a branch node")
	}
}
