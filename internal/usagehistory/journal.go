// Package usagehistory reads accounting facts from enrolled providers' local
// journals. Only these facts survive transcript deletion. See NOTICE.
package usagehistory

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

type Record struct {
	At                                              time.Time
	Account, Provider, Thread, Model                string
	Input, CacheRead, CacheWrite, Output, Reasoning int64
	CostUSD                                         *float64
	PremiumUSD                                      float64
	Reported                                        bool
}

// Key is a provider request identity, or a usage signature plus its ordinal
// within this file for legacy records. It contains no prompt content.
type event struct {
	Record
	Key, Speed string
	HourWrite  int64
}

func identity(parts ...string) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func readJournal(path, provider string, size int64, cutoff time.Time) (cachedFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return cachedFile{}, err
	}
	defer f.Close()
	// Finish one bounded file even if the HTTP request disconnects. The
	// caller checkpoints completed files, so a large journal is scanned once.
	snapshot := &io.LimitedReader{R: f, N: size}
	var stream io.Reader = snapshot
	if strings.HasSuffix(path, ".zst") {
		z, err := zstd.NewReader(stream, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return cachedFile{}, err
		}
		defer z.Close()
		stream = z
	}
	reader := bufio.NewReaderSize(stream, 64<<10)
	file := cachedFile{Since: &cutoff}
	var state codexState
	counts := make(map[string]int)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var rows []event
			var bad bool
			if provider == "Codex" {
				rows, bad = state.parse(line)
			} else if bytes.Contains(line, []byte(`"usage"`)) {
				rows, bad = readClaude(line)
			}
			// A writer may still be finishing the last JSON line. Its size or
			// mtime changes on completion and invalidates this scan.
			if bad && (err != io.EOF || json.Valid(line)) {
				var stamp struct{ Timestamp time.Time }
				if json.Unmarshal(line, &stamp) != nil || stamp.Timestamp.IsZero() {
					file.Partial = true
				} else if !stamp.Timestamp.Before(cutoff) {
					file.Gaps = append(file.Gaps, stamp.Timestamp)
				}
			}
			for _, r := range rows {
				if r.At.Before(cutoff) {
					continue
				}
				r.Provider = provider
				if r.Key == "" {
					// The same event repeated in a single journal can be real.
					// Its ordinal survives copies, archive moves and rescans.
					thread := r.Thread
					if thread == "" {
						thread = strings.TrimSuffix(filepath.Base(path), ".zst")
					}
					signature := identity(thread, r.At.UTC().Format(time.RFC3339Nano), r.Model,
						strconv.FormatInt(r.Input, 10), strconv.FormatInt(r.Output, 10), strconv.FormatInt(r.CacheRead, 10),
						strconv.FormatInt(r.CacheWrite, 10), strconv.FormatInt(r.Reasoning, 10))
					counts[signature]++
					r.Key = signature + "/" + strconv.Itoa(counts[signature])
				}
				file.Events = append(file.Events, r)
			}
		}
		if errors.Is(err, io.EOF) {
			if snapshot.N != 0 {
				return cachedFile{}, io.ErrUnexpectedEOF
			}
			return file, nil
		}
		if err != nil {
			return cachedFile{}, err
		}
	}
}

type claudeUsage struct {
	Input         int64 `json:"input_tokens"`
	Output        int64 `json:"output_tokens"`
	Read          int64 `json:"cache_read_input_tokens"`
	Write         int64 `json:"cache_creation_input_tokens"`
	CacheCreation struct {
		Hour int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func readClaude(line []byte) ([]event, bool) {
	var row struct {
		Type, SessionID, RequestID, RequestSessionID string
		Timestamp                                    time.Time
		CostUSD                                      json.RawMessage
		Message                                      struct {
			ID, Model string
			Usage     *struct {
				claudeUsage
				Speed      string
				Iterations []struct {
					Type, Model string
					claudeUsage
				}
			}
		}
	}
	if err := json.Unmarshal(line, &row); err != nil {
		return nil, true
	}
	u := row.Message.Usage
	if row.Type != "assistant" || u == nil {
		return nil, false
	}
	if row.Timestamp.IsZero() {
		return nil, true
	}
	// Forked transcripts restamp sessionId but preserve the session that made the request.
	thread := row.RequestSessionID
	if thread == "" {
		thread = row.SessionID
	}
	var reported *float64
	if err := json.Unmarshal(row.CostUSD, &reported); err != nil || (reported != nil && *reported < 0) {
		reported = nil
	}
	var records []event
	add := func(model string, usage claudeUsage, cost *float64, iteration string) {
		if model == "" || model == "<synthetic>" {
			return
		}
		key := ""
		if row.Message.ID != "" || row.RequestID != "" {
			key = identity(row.Message.ID, row.RequestID, iteration)
		}
		records = append(records, event{
			Record: Record{At: row.Timestamp, Thread: thread, Model: model, Input: max(0, usage.Input), Output: max(0, usage.Output),
				CacheRead: max(0, usage.Read), CacheWrite: max(0, usage.Write), CostUSD: cost},
			Key: key, Speed: u.Speed, HourWrite: max(0, usage.CacheCreation.Hour),
		})
	}
	add(row.Message.Model, u.claudeUsage, reported, "")
	for i, it := range u.Iterations {
		if it.Type == "advisor_message" {
			add(it.Model, it.claudeUsage, nil, strconv.Itoa(i))
		}
	}
	return records, false
}
