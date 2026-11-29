package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const parentEditPath = "/v1/fleet/parent-edit"

var errParentJournal = &Error{Code: "ParentJournalUnresolved", Message: "parent edit journal unavailable. restore its continuous history before assigning a parent.", Status: 503}

// The witness is written before fleet.json. Its predecessor digest distinguishes
// an interrupted publish from a discontinuous restore. Either missing copy
// after initialization freezes assignments; neither copy can rewind the other.
type parentJournal struct {
	FleetID  string         `json:"fleetId"`
	Slot     api.ParentSlot `json:"slot"`
	Previous string         `json:"previous,omitempty"`
}

func slotDigest(slot api.ParentSlot) string {
	data, _ := json.Marshal(slot) // only fixed JSON fields
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Publish the installation marker last, before the gateway can serve. It
// survives fleet recover and loss of either journal copy. A recovered hub
// with no proven slot must never take the first-install path.
func (s *Service) initializeParentJournal() error {
	marker := filepath.Join(s.options.Directory, "parent-edit.format")
	format, err := privatefile.Read(marker, 2)
	first := errors.Is(err, os.ErrNotExist)
	if !first && (err != nil || string(format) != "2\n") {
		return nil // parent operations stay frozen; other routes remain usable
	}
	if s.doc.Authority != nil {
		fleetID := s.doc.Fleet.State.FleetID
		path := filepath.Join(s.options.Directory, "parent-edit.json")
		data, err := privatefile.Read(path, maximumRequestBytes)
		var witness parentJournal
		valid := err == nil && json.Unmarshal(data, &witness) == nil
		slot := s.doc.Authority.ParentSlot
		switch {
		case slot != nil:
			// Same-hub recovery transfers the exact slot to the new fleet
			// identity. Only that equality authorizes rebinding the witness.
			if valid && witness.FleetID != fleetID && slotDigest(witness.Slot) == slotDigest(*slot) {
				witness.FleetID = fleetID
				if err := s.writeParentJournal(witness); err != nil {
					return err
				}
			}
		case first:
			if errors.Is(err, os.ErrNotExist) {
				witness = parentJournal{FleetID: fleetID, Slot: api.ParentSlot{Epoch: randomID(""), Generation: 1}}
				if err := s.writeParentJournal(witness); err != nil {
					return err
				}
				valid = true
			}
			if valid && witness.FleetID == fleetID && witness.Previous == "" &&
				witness.Slot.Generation == 1 && witness.Slot.Grant == nil && sessions.ValidBranchID(witness.Slot.Epoch) {
				if err := s.publishParentSlot(witness.Slot); err != nil {
					return err
				}
			}
		}
	}
	if first {
		return privatefile.WriteFile(marker, []byte("2\n"))
	}
	return nil
}

func (s *Service) writeParentJournal(journal parentJournal) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(filepath.Join(s.options.Directory, "parent-edit.json"), data)
}

func (s *Service) publishParentSlot(slot api.ParentSlot) error {
	next := s.draft()
	next.Authority.ParentSlot = &slot
	return s.commit(next)
}

// The caller holds mu. Sync before certifying a receipt: a previous replacement
// may have renamed the file and then failed its directory sync.
func (s *Service) readParentJournal() (parentJournal, error) {
	if s.doc.Authority == nil {
		return parentJournal{}, errNotHub
	}
	format, err := privatefile.Read(filepath.Join(s.options.Directory, "parent-edit.format"), 2)
	if err != nil || string(format) != "2\n" {
		return parentJournal{}, errParentJournal
	}
	committed := s.doc.Authority.ParentSlot
	path := filepath.Join(s.options.Directory, "parent-edit.json")
	data, err := privatefile.Read(path, maximumRequestBytes)
	var journal parentJournal
	if committed == nil || err != nil || json.Unmarshal(data, &journal) != nil || journal.FleetID != s.doc.Fleet.State.FleetID {
		return parentJournal{}, errParentJournal
	}
	slot := journal.Slot
	if slot.Generation == 0 || !sessions.ValidBranchID(slot.Epoch) || slot.Grant != nil &&
		(slot.Grant.Epoch != slot.Epoch || slot.Grant.Generation != slot.Generation || !sessions.ValidParentGrant(*slot.Grant)) {
		return parentJournal{}, errParentJournal
	}
	if err := privatefile.Sync(path); err != nil {
		return parentJournal{}, errParentJournal
	}
	known := slotDigest(*committed)
	if slotDigest(slot) != known {
		if journal.Previous != known {
			return parentJournal{}, errParentJournal
		}
		if err := s.publishParentSlot(slot); err != nil {
			return parentJournal{}, errParentJournal
		}
	}
	return journal, nil
}

// VerifyParentGrant checks the active hub. False proves that the grant is
// stale; an unavailable journal or hub leaves the answer unknown.
func (s *Service) VerifyParentGrant(ctx context.Context, grant api.ParentGrant) (bool, error) {
	var slot api.ParentSlot
	if s.isHub() {
		s.mu.Lock()
		journal, err := s.readParentJournal()
		s.mu.Unlock()
		if err != nil {
			return false, err
		}
		slot = journal.Slot
	} else {
		target, err := s.hubTarget()
		if err != nil {
			return false, err
		}
		if err := hubCall(ctx, target, http.MethodGet, parentEditPath, nil, &slot); err != nil {
			return false, err
		}
	}
	return slot.Grant != nil && slot.Grant.Equal(grant), nil
}

func (s *Service) serveParentEdit(w http.ResponseWriter, r *http.Request, member Member) {
	if member.Kind != "computer" {
		writeError(w, errNotComputer)
		return
	}
	var acquire api.ParentGrant
	var settle api.ParentSettlement
	switch {
	case r.Method == http.MethodGet && r.URL.Path == parentEditPath:
	case r.Method == http.MethodPut && r.URL.Path == parentEditPath:
		if err := readBody(r, &acquire); err != nil {
			writeError(w, err)
			return
		}
		if !sessions.ValidParentGrant(acquire) {
			writeError(w, invalidRequest())
			return
		}
	case r.Method == http.MethodPost && r.URL.Path == parentEditPath+"/settle":
		if err := readBody(r, &settle); err != nil {
			writeError(w, err)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	slot, err := s.parentSlot(r.Method, acquire, settle)
	respond(w, slot, err)
}

func (s *Service) parentSlot(method string, acquire api.ParentGrant, settle api.ParentSettlement) (api.ParentSlot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	journal, err := s.readParentJournal()
	if err != nil {
		return api.ParentSlot{}, err
	}
	slot := journal.Slot
	switch method {
	case http.MethodGet:
		return slot, nil
	case http.MethodPut:
		if slot.Grant != nil && slot.Grant.Equal(acquire) {
			return slot, nil
		}
		if slot.Grant != nil || slot.Epoch != acquire.Epoch || slot.Generation != acquire.Generation {
			return api.ParentSlot{}, conflict("parent edit slot changed. review its current operation.")
		}
		for _, participant := range []string{acquire.Edit.Child.Machine, acquire.Edit.Parent.Machine} {
			if !slices.ContainsFunc(s.doc.Fleet.State.Machines, func(m Machine) bool { return participant == m.Machine }) {
				return api.ParentSlot{}, conflict("parent edit participant is outside this fleet.")
			}
		}
		slot.Grant = &acquire
	case http.MethodPost:
		if !terminalParentReceipts(settle) {
			return api.ParentSlot{}, conflict("matching child and destination decisions are required to settle this grant.")
		}
		// Both participants carry terminal receipts. A later generation in
		// this epoch already acknowledges their grant, even after reply loss.
		if slot.Epoch == settle.Grant.Epoch && slot.Generation > settle.Grant.Generation {
			return slot, nil
		}
		if slot.Grant == nil || !slot.Grant.Equal(settle.Grant) {
			return api.ParentSlot{}, conflict("parent edit slot changed. review its current operation.")
		}
		slot.Grant = nil
		slot.Generation++
	}
	journal.Previous = slotDigest(journal.Slot)
	journal.Slot = slot
	if err := s.writeParentJournal(journal); err != nil {
		return api.ParentSlot{}, errParentJournal
	}
	if err := s.publishParentSlot(slot); err != nil {
		return api.ParentSlot{}, errParentJournal
	}
	return slot, nil
}

func terminalParentReceipts(settle api.ParentSettlement) bool {
	g, child, dest := settle.Grant, settle.Child, settle.Destination
	if !sessions.ValidParentEditReceipt(child) || !sessions.ValidBranchReservation(dest) ||
		child.Grant == nil || !child.Grant.Equal(g) || dest.Grant == nil || !dest.Grant.Equal(g) {
		return false
	}
	return child.Disposition == api.ParentEditCommitted && dest.Disposition == api.BranchCompleted ||
		child.Disposition == api.ParentEditAborted && dest.Disposition == api.BranchCanceled
}
