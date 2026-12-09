package review

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

// The old host owns these effects and result seals until it records disposition.
func (s *Store) CheckManagedOrchestrationCutover() error {
	return s.read(func(d *document) error {
		unsettled := map[string]bool{}
		for id, claim := range d.Inputs {
			r := claim.Receipt
			switch r.State {
			case "claimed", "queued", "unknown":
				unsettled[id] = true
			case "accepted", "steered", "interrupted":
				if claim.WantResult && !api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
					unsettled[id] = true
				}
			}
		}
		for _, collection := range d.Reviews {
			if collection == nil {
				return errors.New("invalid predecessor passage collection")
			}
			for _, entry := range collection.Deliveries {
				delivery := entry.Delivery
				if _, claimed := d.Inputs[delivery.ID]; !claimed && delivery.Receipt == nil {
					unsettled[delivery.ID] = true
				}
			}
		}
		entries, err := os.ReadDir(managedworker.ResultDirectory(filepath.Dir(s.path)))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, entry := range entries {
			id, result := strings.CutSuffix(entry.Name(), ".result")
			id, review := strings.CutPrefix(id, "review-")
			if !result || !review {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() != 0 || !api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
				unsettled[id] = true
			}
		}
		if len(unsettled) == 0 {
			return nil
		}
		ids := make([]string, 0, len(unsettled))
		for id := range unsettled {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		return fmt.Errorf("settle or acknowledge these managed operations with their original release: %s", strings.Join(ids, ", "))
	})
}

// CheckLifecycleAsideBirths runs with the predecessor gateway stopped. The
// launch claim precedes the child ledger, so the latter alone cannot qualify it.
func (s *Store) CheckLifecycleAsideBirths() error {
	return s.read(func(d *document) error {
		for id, launch := range d.AsideLaunches {
			if launch.AsideID != id || launch.State != "refused" && (launch.State != "created" || launch.Child == nil) {
				return fmt.Errorf("settle predecessor aside birth %s on its original host", id)
			}
		}
		for _, collection := range d.Reviews {
			if collection == nil {
				return errors.New("invalid predecessor passage collection")
			}
			for id, a := range collection.Asides {
				if a == nil || a.Receipt == nil || a.Receipt.AsideID != id || a.AdmissionPending ||
					a.Receipt.State != "refused" && (a.Receipt.State != "created" || a.Target == nil) {
					return fmt.Errorf("settle predecessor aside admission %s on its original host", id)
				}
			}
		}
		return nil
	})
}

// CheckPredecessorAdmissions observes the v0.37 passage ledger before replacement.
// Its receipts had no epoch or mandatory accepted item. Only the original host
// can finish those actions or acknowledge its differently bound result seals.
func (s *Store) CheckPredecessorAdmissions() error {
	_, err := s.checkPredecessorAdmissions(legacyPassage)
	return err
}

// /3 retained a zero-length fence after a verified acknowledgement, unlike
// v0.37. Its terminal receipt shapes also include typed action outcomes.
func (s *Store) CheckManagedThreeAdmissions() error {
	_, err := s.checkPredecessorAdmissions(managedThreePassage)
	return err
}

type predecessorPassage uint8

const (
	legacyPassage predecessorPassage = iota
	managedThreePassage
	stoppedManagedThreePassage
)

// ManagedThreeActionSettled recognizes successful /3 action dispositions.
// The original gateway can apply the native stop while child stop is unconfirmed.
func ManagedThreeActionSettled(r api.ReviewReceipt) bool {
	if r.State != "applied" {
		return false
	}
	switch r.Reason {
	case "", "no_goal_set", "local agent stopped", "Your next message restarts the agent in this conversation.",
		"The next turn opens the added writable root.":
		return true
	default:
		return false
	}
}

func (s *Store) checkPredecessorAdmissions(policy predecessorPassage) (work FrozenPredecessorWork, err error) {
	three, stopped := policy != legacyPassage, policy == stoppedManagedThreePassage
	err = s.read(func(d *document) error {
		readInput := func(id, mode, planPath string, receipt *api.ReviewReceipt, allowStopped bool) error {
			if !three {
				return settledPredecessorInput(id, mode, receipt)
			}
			if !api.ValidUUID(id) || receipt == nil || receipt.ActionID != id ||
				!api.ValidSHA256(receipt.Digest) || !validTarget(receipt.Target) ||
				!validReceipt(mode, *receipt, planPath) {
				return fmt.Errorf("verify predecessor input %s", id)
			}
			return settledManagedThree(id, mode, *receipt, stopped && allowStopped)
		}
		needsSeal := func(r api.ReviewReceipt, want bool) bool {
			if stopped || !want {
				return false
			}
			if !three {
				return r.State != "refused"
			}
			return r.State != "refused" && r.State != "invalid" && r.State != "conflict"
		}
		if stopped {
			ids, err := d.stoppedInputIDs()
			if err != nil {
				return err
			}
			work.IDs = ids
			if _, err := os.Stat(s.path); err == nil {
				work.Files = append(work.Files, filepath.Base(s.path))
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		historicalClaims := make(map[string]api.ReviewReceipt)
		for id, claim := range d.Inputs {
			r := &claim.Receipt
			// A /3 host can still hold a completed pre-protocol reservation.
			// Keep it only with its matching terminal home receipt, for no replay.
			if stopped && !claim.WantResult && claim.Mode == "direct" && r.State == "accepted" && r.Epoch == "" &&
				r.DispatchEpoch == "" && r.AcceptedItem == "" && r.NativeID == "" && r.SavedForkRoot == "" &&
				len(r.ActualRoot) <= 256 && len(r.Reason) <= 256 && settledPredecessorInput(id, claim.Mode, r) == nil {
				historicalClaims[id] = *r
				continue
			}
			if err := readInput(id, claim.Mode, claim.PlanPath, &claim.Receipt, true); err != nil {
				return err
			}
			if needsSeal(claim.Receipt, claim.WantResult) && !api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
				return fmt.Errorf("acknowledge passage result %s on its original host", id)
			}
		}
		for id, launch := range d.AsideLaunches {
			if err := settledPredecessorAside(id, &launch); err != nil {
				return err
			}
		}
		seenReservations := make(map[string]bool)
		for handle, collection := range d.Reviews {
			if collection == nil {
				return errors.New("invalid predecessor passage collection")
			}
			for _, entry := range collection.Deliveries {
				delivery := entry.Delivery
				input := delivery.Input
				mode := input.Mode
				if three {
					mode = receiptMode(input)
				}
				if stopped {
					if seenReservations[delivery.ID] {
						return fmt.Errorf("predecessor input %s has two reservations", delivery.ID)
					}
					seenReservations[delivery.ID] = true
				}
				prior, historical := historicalClaims[delivery.ID]
				if historical {
					if delivery.Receipt == nil || *delivery.Receipt != prior || input.WantResult ||
						input.SessionProtocol != "" || !api.ValidUUID(input.Epoch) || !api.ValidSHA256(entry.RequestDigest) ||
						input.Target.Session != collection.Session || input.Home != handle || input.Home != input.Target.Session.Handle() {
						return fmt.Errorf("verify completed historical reservation for predecessor input %s", delivery.ID)
					}
					delete(historicalClaims, delivery.ID)
				} else if stopped && delivery.Receipt == nil {
					// The original claim, if any, still has to match this reservation.
					if !api.ValidUUID(delivery.ID) || !api.ValidSHA256(entry.RequestDigest) || !validTarget(input.Target) ||
						input.SessionProtocol != "managed-session/3" || !api.ValidUUID(input.Epoch) ||
						input.Target.Session != collection.Session || input.Home != handle || input.Home != input.Target.Session.Handle() ||
						input.MessageQuestionID != "" || entry.Delivery.WorkflowSource != (api.ReviewWorkflowSource{}) {
						return fmt.Errorf("verify reserved predecessor input %s on its original host", delivery.ID)
					}
				} else if err := readInput(delivery.ID, mode, planSavePath(input), delivery.Receipt, true); err != nil {
					return err
				}
				if delivery.Digest != digest(input) || delivery.Receipt != nil &&
					(delivery.Receipt.Target != input.Target || delivery.Digest != delivery.Receipt.Digest) {
					return fmt.Errorf("disposition of passage %s does not match its reserved input", delivery.ID)
				}
				if three {
					if !historical && delivery.Receipt != nil && delivery.Receipt.Epoch != input.Epoch {
						return fmt.Errorf("passage %s changed its reserved epoch", delivery.ID)
					}
					if claim, found := d.Inputs[delivery.ID]; found && (claim.Receipt.Target != input.Target ||
						!historical && claim.Receipt.Epoch != input.Epoch || claim.Receipt.Digest != delivery.Digest ||
						claim.Mode != mode || claim.WantResult != input.WantResult) {
						return fmt.Errorf("passage %s execution claim does not match its reservation", delivery.ID)
					}
				}
				if three && delivery.Receipt != nil && needsSeal(*delivery.Receipt, input.WantResult) && !api.ValidSHA256(d.Retired[resultRetirementPrefix+delivery.ID]) {
					return fmt.Errorf("acknowledge passage result %s on its original host", delivery.ID)
				}
			}
			for id, aside := range collection.Asides {
				if aside == nil || len(aside.Turns) == 0 {
					return errors.New("invalid predecessor aside")
				}
				if err := settledPredecessorAside(id, aside.Receipt); err != nil {
					return err
				}
				if aside.AdmissionPending {
					return fmt.Errorf("settle the parent admission for aside %s on its original host", id)
				}
				for _, turn := range aside.Turns {
					if aside.Receipt.State == "refused" && turn.Receipt == nil {
						continue // The original host refused the launch before any input.
					}
					if err := readInput(turn.ID, "direct", "", turn.Receipt, false); err != nil {
						return err
					}
					if turn.Receipt.State != "refused" && (!turn.Acknowledged || !turn.Sealed || turn.Transfer == nil ||
						!turn.Transfer.State.Terminal() || turn.Transfer.ActualRoot != turn.Receipt.ActualRoot ||
						turn.NextOffset != turn.Transfer.Length || !api.ValidSHA256(turn.Transfer.SHA256)) {
						return fmt.Errorf("finish receiving and acknowledging aside result %s on its original host", turn.ID)
					}
				}
			}
		}
		for id := range historicalClaims {
			return fmt.Errorf("historical predecessor input %s has no matching completed reservation", id)
		}
		// v0.37 unlinks its acknowledged seal. /3 retains an empty fence.
		results := managedworker.ResultDirectory(filepath.Dir(s.path))
		entries, err := os.ReadDir(results)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, entry := range entries {
			id, ok := strings.CutPrefix(entry.Name(), "review-")
			if !ok || !strings.HasSuffix(id, ".result") {
				continue
			}
			id = strings.TrimSuffix(id, ".result")
			if !api.ValidUUID(id) {
				return errors.New("unidentified predecessor passage result seal")
			}
			if three {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				claim, found := d.Inputs[id]
				if found && claim.WantResult && info.Mode().IsRegular() {
					if stopped {
						if info.Size() != 0 {
							if err := verifyStoppedResult(filepath.Join(results, entry.Name()), claim.Receipt); err != nil {
								return fmt.Errorf("verify stopped passage result %s: %w", id, err)
							}
						} else if !api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
							return fmt.Errorf("empty predecessor result %s has no prior acknowledgement", id)
						}
						work.Files = append(work.Files, filepath.Join(filepath.Base(results), entry.Name()))
						continue
					}
					if info.Size() == 0 && api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
						continue
					}
				}
			}
			return fmt.Errorf("passage result seal %s remains; verify the original receipt and complete its acknowledgement", id)
		}
		slices.Sort(work.Files)
		return nil
	})
	if err != nil {
		return FrozenPredecessorWork{}, err
	}
	return work, nil
}

func settledManagedThree(id, mode string, receipt api.ReviewReceipt, stopped bool) error {
	switch receipt.State {
	case "accepted", "steered", "inserted", "refused", "invalid", "conflict", "failed", "interrupted":
		return nil
	case "applied":
		if ManagedThreeActionSettled(receipt) {
			return nil
		}
	case "claimed", "queued", "unknown":
		if stopped && api.ValidUUID(receipt.Epoch) && (mode == "direct" || canQueue(mode)) {
			return nil // Keep the exact stopped input without deciding whether it ran.
		}
	}
	return fmt.Errorf("settle passage input %s on its original host", id)
}

func settledPredecessorAside(id string, launch *api.ReviewAsideChild) error {
	if !api.ValidUUID(id) {
		return errors.New("invalid predecessor aside id")
	}
	if launch != nil && launch.AsideID == id && api.ValidSHA256(launch.Digest) &&
		(launch.State == "refused" || launch.State == "created" && launch.Child != nil && launch.Ready != nil) {
		return nil
	}
	return fmt.Errorf("settle aside launch %s on its original host", id)
}

func settledPredecessorInput(id, mode string, r *api.ReviewReceipt) error {
	if !api.ValidUUID(id) {
		return errors.New("invalid predecessor passage input id")
	}
	if r != nil && r.ActionID == id && api.ValidSHA256(r.Digest) && validTarget(r.Target) {
		switch r.State {
		case "accepted":
			if (mode == "direct" || mode == "queue") && r.ActualRoot != "" {
				return nil
			}
		case "steered":
			if mode == "direct" && r.ActualRoot != "" {
				return nil
			}
		case "inserted":
			if mode == "insert" && r.ActualRoot == "" {
				return nil
			}
		case "refused":
			if r.ActualRoot == "" {
				return nil
			}
		}
	}
	return fmt.Errorf("settle passage input %s on its original host", id)
}
