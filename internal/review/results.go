package review

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

var (
	ErrResultPending      = errors.New("review result pending")
	ErrResultAcknowledged = errors.New("review result acknowledged")
	errRetiredResultSeal  = errors.New("review result seal retired")
)

type resultSeal struct {
	State        api.ReviewResultState `json:"state"`
	Reason       string                `json:"reason"`
	Length       int                   `json:"length"`
	SHA256       string                `json:"sha256"`
	ActionID     string                `json:"action_id"`
	Digest       string                `json:"digest"`
	Thread       string                `json:"thread"`
	Epoch        string                `json:"epoch"`
	ActualRoot   string                `json:"actual_root"`
	AcceptedItem string                `json:"accepted_item"`
}

type workerResult struct {
	file     *os.File // nil when an exited worker left no seal
	start    int64
	manifest api.ReviewAsideResult
}

func openResultSeal(path string, receipt api.ReviewReceipt) (workerResult, error) {
	file, err := privatefile.Open(path)
	if err != nil {
		return workerResult{}, err
	}
	fail := func(err error) (workerResult, error) {
		return workerResult{}, errors.Join(err, file.Close())
	}
	header, err := bufio.NewReaderSize(file, 6144).ReadSlice('\n')
	if err != nil {
		if len(header) == 0 && errors.Is(err, io.EOF) {
			err = errRetiredResultSeal
		}
		return fail(err)
	}
	var seal resultSeal
	if err := json.Unmarshal(header, &seal); err != nil {
		return fail(err)
	}
	info, err := file.Stat()
	if err != nil {
		return fail(err)
	}
	if !seal.State.Terminal() || seal.Length < 0 || seal.Length > api.ReviewResultLimit ||
		info.Size() != int64(len(header)+seal.Length) || !api.ValidSHA256(seal.SHA256) {
		return fail(errors.New("invalid review result seal"))
	}
	if seal.ActionID != receipt.ActionID || seal.Digest != receipt.Digest ||
		seal.Thread != receipt.Target.Thread || seal.Epoch != receipt.WriterEpoch() ||
		seal.ActualRoot != receipt.ActualRoot || seal.AcceptedItem != receipt.AcceptedItem {
		return fail(ErrStale)
	}
	manifest := api.ReviewAsideResult{ActualRoot: receipt.ActualRoot, State: seal.State, Reason: seal.Reason, Length: seal.Length, SHA256: seal.SHA256}
	return workerResult{file: file, start: int64(len(header)), manifest: manifest}, nil
}

func resultPage(file *os.File, start int64, action string, m api.ReviewAsideResult, offset int) (api.ReviewAsidePage, error) {
	if offset < 0 || offset > m.Length || offset%api.ReviewPageSize != 0 {
		return api.ReviewAsidePage{}, ErrInvalid
	}
	data := make([]byte, min(api.ReviewPageSize, m.Length-offset))
	if len(data) != 0 {
		if _, err := file.ReadAt(data, start+int64(offset)); err != nil {
			return api.ReviewAsidePage{}, err
		}
	}
	return api.ReviewAsidePage{
		ActionID: action, ActualRoot: m.ActualRoot, State: m.State, Reason: m.Reason,
		Length: m.Length, SHA256: m.SHA256, Offset: offset, Page: base64.StdEncoding.EncodeToString(data),
	}, nil
}

func openWorkerResult(path string, receipt api.ReviewReceipt) (workerResult, error) {
	if !api.ValidUUID(receipt.ActionID) || !api.ValidUUID(receipt.Epoch) || !api.ValidSHA256(receipt.Digest) ||
		receipt.Target.Thread == "" {
		return workerResult{}, ErrInvalid
	}
	if receipt.CancelledByArchive() {
		sum := sha256.Sum256(nil)
		return workerResult{manifest: api.ReviewAsideResult{State: api.ReviewResultInterrupted, Reason: receipt.Reason, SHA256: hex.EncodeToString(sum[:])}}, nil
	}
	if receipt.ActualRoot == "" || receipt.AcceptedItem == "" ||
		receipt.State != "accepted" && receipt.State != "steered" {
		return workerResult{}, ErrInvalid
	}
	result, err := openResultSeal(path, receipt)
	if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if receipt.DispatchEpoch != "" && receipt.DispatchEpoch != receipt.Epoch {
		// The reservation's process cannot prove the replacement writer exited.
		return workerResult{}, ErrResultPending
	}
	// The accepting process may still publish. A changed pane or a lost
	// socket says nothing about that process's lifetime.
	f := receipt.Target.Foreground
	owner, err := process.Observe(process.PID(f.PID))
	if !errors.Is(err, process.ErrProcessAbsent) && (err != nil || string(owner.StartIdentity) == f.StartIdentity) {
		return workerResult{}, ErrResultPending
	}
	// The worker could have published immediately before exit.
	result, err = openResultSeal(path, receipt)
	if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	sum := sha256.Sum256(nil)
	return workerResult{manifest: api.ReviewAsideResult{
		ActualRoot: receipt.ActualRoot, State: api.ReviewResultUnknown,
		Reason: "worker_exited_before_result", SHA256: hex.EncodeToString(sum[:]),
	}}, nil
}

const resultRetirementPrefix = "aside-result/"
const disposedResult = "disposed"

// A result belongs to the accepting action even when two actions share a root.
func (s *Store) workerResultPath(action string) string {
	return filepath.Join(managedworker.ResultDirectory(filepath.Dir(s.path)), "review-"+action+".result")
}

func (s *Store) OrchestratedResults(threads []string) (receipts []api.ReviewReceipt, err error) {
	err = s.read(func(d *document) error {
		for _, claim := range d.Inputs {
			if claim.Orchestrated && claim.WantResult && slices.Contains(threads, claim.Receipt.Target.Thread) {
				receipts = append(receipts, claim.Receipt)
			}
		}
		return nil
	})
	return
}

func (s *Store) DisposeOrchestratedResults(receipts []api.ReviewReceipt) error {
	if len(receipts) == 0 {
		return nil
	}
	return s.read(func(d *document) error {
		for _, r := range receipts {
			claim, found := d.Inputs[r.ActionID]
			if !found || !claim.Orchestrated || !claim.WantResult || claim.Receipt != r || !api.ValidUUID(r.ActionID) {
				return ErrStale
			}
			d.Retired[resultRetirementPrefix+r.ActionID] = disposedResult
		}
		s.resultRetirements = nil
		if err := s.write(d); err != nil {
			return err
		}
		for _, r := range receipts {
			// The worker only publishes where this path is absent.
			if err := privatefile.WriteFile(s.workerResultPath(r.ActionID), nil); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) InputResult(receipt api.ReviewReceipt, offset int) (api.ReviewAsidePage, error) {
	// Sample the file first. A concurrent acknowledgement takes precedence over
	// both a stale page and a retired seal.
	result, err := openWorkerResult(s.workerResultPath(receipt.ActionID), receipt)
	var page api.ReviewAsidePage
	if err == nil {
		page, err = resultPage(result.file, result.start, receipt.ActionID, result.manifest, offset)
		if result.file != nil {
			binding := receipt.ResultBinding()
			page.Binding = &binding
			err = errors.Join(err, result.file.Close())
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resultRetirements == nil {
		d, err := s.load()
		if err != nil {
			return api.ReviewAsidePage{}, err
		}
		s.resultRetirements = d.Retired
	}
	if s.resultRetirements[resultRetirementPrefix+receipt.ActionID] != "" {
		return api.ReviewAsidePage{}, ErrResultAcknowledged
	}
	return page, err
}

// Confirm a matching acknowledgement's durability before cleanup: an earlier
// rename may be visible even if syncing the review document directory failed.
func (s *Store) AckInputResult(receipt api.ReviewReceipt, m api.ReviewAsideResult) error {
	action := receipt.ActionID
	path := s.workerResultPath(action)
	return s.read(func(d *document) error {
		claim, ok := d.Inputs[action]
		if !ok || !claim.WantResult || claim.Receipt != receipt || (receipt.ActualRoot == "" && !receipt.CancelledByArchive()) {
			return ErrStale
		}
		if claim.Orchestrated {
			collection, err := d.collection(claim.Home)
			if err != nil {
				return err
			}
			entry := collection.reservation(action)
			if entry == nil || entry.Delivery.Input.Orchestration == nil {
				return ErrStale
			}
			if entry.Delivery.Input.Orchestration.Return && !entry.Delivery.ReturnSettled && entry.Delivery.Task == nil {
				return ErrReturnPending
			}
		}
		result, resultErr := openWorkerResult(path, receipt)
		sealed := result.file != nil
		if sealed {
			resultErr = result.file.Close()
		}
		key := resultRetirementPrefix + action
		fingerprint := digest(m)
		matches := m == result.manifest
		if prior := d.Retired[key]; prior != "" {
			if prior != fingerprint || sealed && !matches {
				return ErrStale
			}
			if resultErr != nil && !errors.Is(resultErr, ErrResultPending) && !errors.Is(resultErr, errRetiredResultSeal) {
				return resultErr
			}
			if err := privatefile.Sync(s.path); err != nil {
				return err
			}
		} else {
			if resultErr != nil {
				return resultErr
			}
			if !matches {
				return ErrStale
			}
			// A departed worker's synthetic unknown can still become a real seal.
			if !sealed && !receipt.CancelledByArchive() {
				return ErrResultPending
			}
			s.resultRetirements = nil // a failed sync can leave the rename visible
			d.Retired[key] = fingerprint
			if err := s.write(d); err != nil {
				return err
			}
		}
		if receipt.CancelledByArchive() {
			return nil
		}
		if errors.Is(resultErr, errRetiredResultSeal) {
			return privatefile.Sync(path)
		}
		// Worker observation only publishes where the result path is absent.
		return privatefile.WriteFile(path, nil)
	})
}
