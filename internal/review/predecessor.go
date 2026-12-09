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
	return s.checkPredecessorAdmissions(false)
}

// /3 retained a zero-length fence after a verified acknowledgement, unlike
// v0.37. Its terminal receipt shapes also include typed action outcomes.
func (s *Store) CheckManagedThreeAdmissions() error {
	return s.checkPredecessorAdmissions(true)
}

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

func (s *Store) checkPredecessorAdmissions(three bool) error {
	return s.read(func(d *document) error {
		settled := func(id, mode, planPath string, receipt *api.ReviewReceipt) error {
			if !three {
				return settledPredecessorInput(id, mode, receipt)
			}
			if !api.ValidUUID(id) || receipt == nil || receipt.ActionID != id ||
				!api.ValidSHA256(receipt.Digest) || !validTarget(receipt.Target) ||
				!validReceipt(mode, *receipt, planPath) {
				return fmt.Errorf("verify predecessor input %s", id)
			}
			switch receipt.State {
			case "accepted", "steered", "inserted", "refused", "invalid", "conflict", "failed", "interrupted":
				return nil
			case "applied":
				if ManagedThreeActionSettled(*receipt) {
					return nil
				}
			}
			return fmt.Errorf("settle passage input %s on its original host", id)
		}
		needsSeal := func(r api.ReviewReceipt, want bool) bool {
			if !want {
				return false
			}
			if !three {
				return r.State != "refused"
			}
			return r.State != "refused" && r.State != "invalid" && r.State != "conflict"
		}
		for id, claim := range d.Inputs {
			if err := settled(id, claim.Mode, claim.PlanPath, &claim.Receipt); err != nil {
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
		for _, collection := range d.Reviews {
			if collection == nil {
				return errors.New("invalid predecessor passage collection")
			}
			for _, entry := range collection.Deliveries {
				delivery := entry.Delivery
				mode := delivery.Input.Mode
				if three {
					mode = receiptMode(delivery.Input)
				}
				if err := settled(delivery.ID, mode, planSavePath(delivery.Input), delivery.Receipt); err != nil {
					return err
				}
				if delivery.Receipt.Target != delivery.Input.Target || delivery.Digest != delivery.Receipt.Digest || delivery.Digest != digest(delivery.Input) {
					return fmt.Errorf("disposition of passage %s does not match its reserved input", delivery.ID)
				}
				if three {
					if delivery.Receipt.Epoch != delivery.Input.Epoch {
						return fmt.Errorf("passage %s changed its reserved epoch", delivery.ID)
					}
					if claim, found := d.Inputs[delivery.ID]; found && (claim.Receipt.Target != delivery.Input.Target ||
						claim.Receipt.Epoch != delivery.Input.Epoch || claim.Receipt.Digest != delivery.Digest ||
						claim.Mode != receiptMode(delivery.Input) || claim.WantResult != delivery.Input.WantResult) {
						return fmt.Errorf("passage %s execution claim does not match its reservation", delivery.ID)
					}
				}
				if three && needsSeal(*delivery.Receipt, delivery.Input.WantResult) && !api.ValidSHA256(d.Retired[resultRetirementPrefix+delivery.ID]) {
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
					if err := settled(turn.ID, "direct", "", turn.Receipt); err != nil {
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
		// v0.37 unlinks the seal only after durable acknowledgement. An orphan
		// or an interrupted unlink needs the old host even if no worker remains.
		entries, err := os.ReadDir(managedworker.ResultDirectory(filepath.Dir(s.path)))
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
				if found && claim.WantResult && info.Mode().IsRegular() && info.Size() == 0 && api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
					continue
				}
			}
			return fmt.Errorf("passage result seal %s remains; verify the original receipt and complete its acknowledgement", id)
		}
		return nil
	})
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
