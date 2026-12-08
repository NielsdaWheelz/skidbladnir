package fleetclient

import "testing"

func TestBranchSessionRetainsOwnedPaneGeneration(t *testing.T) {
	ref := Reference{Machine: "host", TmuxID: "$1", IdentityToken: "lifetime", PaneID: "%1"}
	current := ref
	current.Generation = "48b817ce-4333-4a43-81a7-b546e5905118"
	row := Session{Ref: Ref{current}}

	for _, requested := range []Reference{ref, current} {
		if !row.matchesBranchReference(requested) {
			t.Fatalf("scoped row rejected an exact branch pane: %+v", requested)
		}
	}
	row.Ref.Generation = "41c2b317-cd63-4770-adcb-32898115c545"
	if row.matchesBranchReference(current) {
		t.Fatal("matched a replacement shell in the same pane")
	}
	row.Ref.PaneID = "%2"
	if row.matchesBranchReference(ref) {
		t.Fatal("matched a different pane to a branch node")
	}
}
