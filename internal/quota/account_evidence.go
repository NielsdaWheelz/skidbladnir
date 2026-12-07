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
	codex, codexErr := updateAccountRecords(ctx, codexAccountsPath(stateDir), len(incoming.Codex) != 0, func(saved map[string]api.CodexEvidence) (map[string]api.CodexEvidence, bool) {
		records := api.QuotaEvidence{Codex: saved}
		changed := records.MergeAccounts(api.QuotaEvidence{Codex: incoming.Codex})
		return records.Codex, changed
	})
	agy, agyErr := updateAccountRecords(ctx, filepath.Join(stateDir, "quota", "antigravity-accounts.json"), len(incoming.Antigravity) != 0, func(saved map[string]api.AntigravityUsage) (map[string]api.AntigravityUsage, bool) {
		records := api.QuotaEvidence{Antigravity: saved}
		changed := records.MergeAccounts(api.QuotaEvidence{Antigravity: incoming.Antigravity})
		return records.Antigravity, changed
	})
	var err error
	for _, sample := range incoming.Claude {
		_, saveErr := claudeusage.Remember(ctx, stateDir, sample)
		err = errors.Join(err, saveErr)
	}
	claude, loadErr := claudeusage.Records(stateDir)
	result := api.QuotaEvidence{Codex: codex, Claude: claude, Antigravity: agy}
	result.MergeAccounts(api.QuotaEvidence{Claude: incoming.Claude})
	return result, errors.Join(codexErr, agyErr, err, loadErr)
}

// Return the merged observations even if persistence fails; the gateway retains
// custody and retries. A failed read must never replace an existing account file.
func updateAccountRecords[T any](ctx context.Context, path string, hasUpdates bool, merge func(map[string]T) (map[string]T, bool)) (records map[string]T, err error) {
	var lock *os.File
	if hasUpdates {
		lock, err = privatefile.Lock(ctx, path+".lock")
		if lock != nil {
			defer func() { err = errors.Join(err, lock.Close()) }()
		}
	}
	saved, readErr := loadAccountRecords[T](path)
	records, changed := merge(saved)
	err = errors.Join(err, readErr)
	if err != nil || !changed || lock == nil {
		return records, err
	}
	data, err := json.Marshal(records)
	if err == nil {
		err = privatefile.WriteFile(path, data)
	}
	return records, err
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
