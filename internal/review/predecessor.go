package review

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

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
	return s.read(func(d *document) error {
		for id, claim := range d.Inputs {
			if err := settledPredecessorInput(id, claim.Mode, &claim.Receipt); err != nil {
				return err
			}
			if claim.WantResult && claim.Receipt.State != "refused" && !api.ValidSHA256(d.Retired[resultRetirementPrefix+id]) {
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
				if err := settledPredecessorInput(delivery.ID, delivery.Input.Mode, delivery.Receipt); err != nil {
					return err
				}
				if delivery.Receipt.Target != delivery.Input.Target || delivery.Digest != delivery.Receipt.Digest || delivery.Digest != digest(delivery.Input) {
					return fmt.Errorf("disposition of passage %s does not match its reserved input", delivery.ID)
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
					if err := settledPredecessorInput(turn.ID, "direct", turn.Receipt); err != nil {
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
