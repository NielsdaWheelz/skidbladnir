package quota

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// NewOrder records the measurement's tie-break once, before fields merge.
func NewOrder(report *api.QuotaReport, detail bool, origin string) api.QuotaOrder {
	encoded, _ := json.Marshal(report) // Native observations consist of decoded quota fields.
	return api.QuotaOrder{At: report.ReportedAt, Detail: detail, Origin: origin, Digest: fmt.Sprintf("%x", sha256.Sum256(encoded))}
}

func codexAccountsPath(stateDir string) string {
	return filepath.Join(stateDir, "quota", "codex-accounts.json")
}

func LoadAccounts(stateDir string) (api.QuotaEvidence, error) {
	codex, err := loadAccountRecords[api.CodexEvidence](codexAccountsPath(stateDir))
	claude, claudeErr := claudeusage.Records(stateDir)
	agy, agyErr := loadAccountRecords[api.AntigravityUsage](filepath.Join(stateDir, "quota", "antigravity-accounts.json"))
	return api.QuotaEvidence{Codex: codex, Claude: claude, Antigravity: agy}, errors.Join(err, claudeErr, agyErr)
}

// RememberAccounts serializes each read-merge-replace, preserving usable
// evidence on an ordinary I/O failure for the caller to retry.
func RememberAccounts(ctx context.Context, stateDir string, incoming api.QuotaEvidence) (api.QuotaEvidence, error) {
	path := codexAccountsPath(stateDir)
	var lock *os.File
	var err error
	if len(incoming.Codex) != 0 {
		lock, err = privatefile.Lock(ctx, path+".lock")
	}
	savedCodex, loadErr := loadAccountRecords[api.CodexEvidence](path)
	result := api.QuotaEvidence{Codex: savedCodex}
	changed := result.MergeAccounts(api.QuotaEvidence{Codex: incoming.Codex})
	err = errors.Join(err, loadErr)
	if lock != nil {
		if loadErr == nil && changed {
			payload, encodeErr := json.Marshal(result.Codex)
			if encodeErr == nil {
				encodeErr = privatefile.WriteFile(path, payload)
			}
			err = errors.Join(err, encodeErr)
		}
		err = errors.Join(err, lock.Close())
	}
	for _, sample := range incoming.Claude {
		_, saveErr := claudeusage.Remember(ctx, stateDir, sample)
		err = errors.Join(err, saveErr)
	}
	claude, loadErr := claudeusage.Records(stateDir)
	result.Claude = claude
	result.MergeAccounts(api.QuotaEvidence{Claude: incoming.Claude})
	path = filepath.Join(stateDir, "quota", "antigravity-accounts.json")
	lock = nil
	var lockErr error
	if len(incoming.Antigravity) > 0 {
		lock, lockErr = privatefile.Lock(ctx, path+".lock")
	}
	saved, readErr := loadAccountRecords[api.AntigravityUsage](path)
	result.Antigravity = saved
	changed = result.MergeAccounts(api.QuotaEvidence{Antigravity: incoming.Antigravity})
	if lock != nil {
		if changed && readErr == nil {
			b, marshalErr := json.Marshal(result.Antigravity)
			if marshalErr == nil {
				marshalErr = privatefile.WriteFile(path, b)
			}
			err = errors.Join(err, marshalErr)
		}
		err = errors.Join(err, lock.Close())
	}
	return result, errors.Join(err, loadErr, lockErr, readErr)
}

func loadAccountRecords[T any](path string) (map[string]T, error) {
	data, err := privatefile.ReadAll(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records map[string]T
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	return records, nil
}
