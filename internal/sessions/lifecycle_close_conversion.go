package sessions

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// The converter calls this read-only decoder under the offline predecessor
// locks. Bytes retain original edit/close receipts and aliases exactly even
// where no successor action can safely be derived from them.
type PredecessorFamily struct {
	Bytes     []byte
	SHA256    string
	Nodes     []PredecessorFamilyNode
	Restored  map[string]api.SessionRef
	Completed map[string]tmux.ServerIdentity
	Blockers  []string
}

type PredecessorFamilyNode struct {
	Owner              api.SessionRef
	Relationship       *api.Relationship
	Children, Retiring []api.BranchRegistration
	Reservations       map[string]api.BranchReservation
	Canceled           []string // mixed old prepare/child namespace, never a destination non-birth proof
	Edits              map[string]api.ParentEditReceipt
	ManagedCloses      map[string]managedCloseReceipt
}

func ReadPredecessorFamily(directory string, host machine.Handle) (out PredecessorFamily, err error) {
	if !filepath.IsAbs(directory) || host.String() == "" {
		return out, errors.New("invalid predecessor family source")
	}
	m := Manager{recovery: workspaceRecovery{machine: host, path: filepath.Join(directory, "checkpoint")}}
	format, err := privatefile.Read(m.branchFormatFile(), 2)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Absence of both files is distinct from an empty committed ledger.
			for _, path := range []string{m.branchFile(), m.branchFile() + ".cutover"} {
				if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
					return out, errors.New("predecessor family format missing beside existing or unreadable ledger")
				}
			}
		}
		return out, err
	}
	if !bytes.Equal(format, []byte("2\n")) {
		return out, errors.New("unsupported predecessor family format")
	}
	raw, err := privatefile.ReadAll(m.branchFile())
	if err != nil {
		return out, fmt.Errorf("committed predecessor family ledger missing or unreadable: %v", err)
	}
	ledger, err := m.decodeBranchStore(raw)
	if err != nil {
		return out, err
	}
	out = PredecessorFamily{Bytes: raw, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Restored: ledger.Restored, Completed: ledger.Completed}
	for _, key := range slices.Sorted(maps.Keys(ledger.Nodes)) {
		n := ledger.Nodes[key]
		ref := api.SessionRef{Machine: host.String()}
		if api.ValidUUID(key) {
			ref.ConversationID = key
		} else {
			parts := strings.Split(key, ".")
			if len(parts) != 4 {
				return out, fmt.Errorf("invalid predecessor node %q", key)
			}
			index, err := strconv.ParseUint(parts[3], 10, 64)
			if err != nil || strconv.FormatUint(index, 10) != parts[3] {
				return out, fmt.Errorf("invalid predecessor node %q", key)
			}
			ref.TmuxID, ref.IdentityToken = "$"+parts[3], key
		}
		if !ValidSessionRef(ref) {
			return out, fmt.Errorf("invalid predecessor node %q", key)
		}
		seen := map[string]bool{}
		for _, id := range n.Canceled {
			if !ValidBranchID(id) || seen[id] {
				return out, fmt.Errorf("invalid predecessor tombstone on %s", key)
			}
			seen[id] = true
		}
		for _, r := range n.Reservations {
			if ledger.current(r.Parent) != ref {
				return out, fmt.Errorf("reservation %s belongs to a different parent", r.ID)
			}
			if r.Disposition == api.BranchReserved {
				out.Blockers = append(out.Blockers, fmt.Sprintf("parent %s admission %s needs destination %s birth disposition", key, r.ID, r.Machine))
			}
		}
		if n.Unresolved || len(n.Retiring) > 0 {
			out.Blockers = append(out.Blockers, "parent "+key+" has unresolved relationships")
		}
		if n.Fence != nil {
			out.Blockers = append(out.Blockers, fmt.Sprintf("parent %s retains close %s (dispatching=%t)", key, n.Fence.ID, n.Fence.Dispatching))
		}
		out.Nodes = append(out.Nodes, PredecessorFamilyNode{Owner: ref, Relationship: n.Relationship, Children: n.Children, Retiring: n.Retiring, Reservations: n.Reservations, Canceled: n.Canceled, Edits: n.Edits, ManagedCloses: n.ManagedCloses})
	}
	slices.Sort(out.Blockers)
	return out, nil
}
