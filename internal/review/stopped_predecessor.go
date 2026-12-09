package review

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

const stoppedInputFence = "passage-predecessor-3-frozen.json"

// FrozenPredecessorWork names the old operations and their unchanged, state-relative source files.
type FrozenPredecessorWork struct {
	IDs, Files []string
}

// OperationIDs combines the passage IDs and the installer-qualified worker journal IDs.
func (work FrozenPredecessorWork) OperationIDs(workerIDs []string) ([]string, error) {
	ids := append(slices.Clone(work.IDs), workerIDs...)
	for _, id := range ids {
		if !api.ValidUUID(id) {
			return nil, errors.New("invalid stopped predecessor operation ID")
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// CheckStoppedManagedThreeWork validates the read-only side of a /3 conversion.
// The installer separately proves stopped writers and preserves all named bytes.
func (s *Store) CheckStoppedManagedThreeWork() (FrozenPredecessorWork, error) {
	return s.checkPredecessorAdmissions(stoppedManagedThreePassage)
}

// FreezeStoppedManagedThreeWork requires the predecessor gateway stopped and its
// installation handle fenced. The original inputs and results remain readable.
func (s *Store) FreezeStoppedManagedThreeWork(work FrozenPredecessorWork, workerIDs []string) error {
	actual, err := s.CheckStoppedManagedThreeWork()
	if err != nil {
		return err
	}
	if !slices.Equal(actual.IDs, work.IDs) || !slices.Equal(actual.Files, work.Files) {
		return errors.New("stopped predecessor passage work changed before publication")
	}
	ids, err := actual.OperationIDs(workerIDs)
	if err != nil {
		return err
	}
	root := filepath.Dir(s.path)
	path := filepath.Join(root, stoppedInputFence)
	s.mu.Lock()
	defer s.mu.Unlock()
	prior, err := readStoppedInputFence(root)
	if err != nil {
		return err
	}
	switch {
	case prior != nil && !slices.Equal(prior, ids):
		return errors.New("staged predecessor input fence does not match the original work")
	case prior != nil:
		err = privatefile.SealAuthority(path)
	case len(ids) > 0:
		data, _ := json.Marshal(ids)
		err = privatefile.WriteAuthority(path, data)
	}
	if err == nil {
		s.frozenInputs = ids
	}
	return err
}

// VerifyStoppedManagedThreeFence checks the published archive's exact operations without writing state.
func (s *Store) VerifyStoppedManagedThreeFence(ids []string) error {
	actual, err := readStoppedInputFence(filepath.Dir(s.path))
	if err == nil && !slices.Equal(actual, ids) {
		return errors.New("published predecessor input fence does not match its archive")
	}
	return err
}

func readStoppedInputFence(root string) ([]string, error) {
	data, err := privatefile.ReadAll(filepath.Join(root, stoppedInputFence))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil || len(ids) == 0 {
		return nil, errors.Join(err, errors.New("invalid predecessor input fence"))
	}
	for i, id := range ids {
		if !api.ValidUUID(id) || i > 0 && ids[i-1] >= id {
			return nil, errors.New("invalid predecessor input fence")
		}
	}
	return ids, nil
}

func (d *document) frozen(id string) bool {
	_, found := slices.BinarySearch(d.frozenInputs, id)
	return found
}

func (d *document) stoppedInputIDs() ([]string, error) {
	ids := make(map[string]bool)
	for id := range d.Inputs {
		ids[id] = true
	}
	for id := range d.Retired {
		if id = strings.TrimPrefix(id, resultRetirementPrefix); api.ValidUUID(id) {
			ids[id] = true
		}
	}
	for id, q := range d.Questions {
		if !api.ValidUUID(id) || q.ActionID != id || q.Decision != "dismiss" &&
			(q.Decision != "answer" || d.Inputs[id].Receipt.State == "") {
			return nil, fmt.Errorf("settle predecessor question %s on its original host", id)
		}
		ids[id] = true
	}
	for id := range d.WorkflowStarts {
		switch d.Inputs[id].Receipt.State {
		case "accepted", "steered", "refused", "invalid", "conflict", "failed", "interrupted":
		default:
			return nil, fmt.Errorf("settle predecessor workflow input %s on its original host", id)
		}
	}
	for id, launch := range d.AsideLaunches {
		ids[id] = true
		if launch.ContextAction != "" {
			ids[launch.ContextAction] = true
		}
	}
	for _, collection := range d.Reviews {
		if collection == nil {
			return nil, errors.New("invalid predecessor passage collection")
		}
		for _, entry := range collection.Deliveries {
			ids[entry.Delivery.ID] = true
		}
		for id, aside := range collection.Asides {
			if aside == nil {
				return nil, errors.New("invalid predecessor aside")
			}
			ids[id] = true
			for _, turn := range aside.Turns {
				ids[turn.ID] = true
			}
		}
	}
	for id := range ids {
		if !api.ValidUUID(id) {
			return nil, errors.New("invalid predecessor input identity")
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}

func verifyStoppedResult(path string, receipt api.ReviewReceipt) error {
	if receipt.State != "accepted" && receipt.State != "steered" {
		return errors.New("result has no accepting receipt")
	}
	seal, err := openResultSeal(path, receipt)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, io.NewSectionReader(seal.file, seal.start, int64(seal.manifest.Length)))
	if hex.EncodeToString(hash.Sum(nil)) != seal.manifest.SHA256 {
		err = errors.Join(err, errors.New("saved result digest did not match its seal"))
	}
	return errors.Join(err, seal.file.Close())
}
