package agentruntime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type ConversationSource string

const ConversationWorkerThread ConversationSource = "worker_thread"

type ConversationReason string

const (
	ConversationProfileUnavailable  ConversationReason = "profile_unavailable"
	ConversationMetadataUnavailable ConversationReason = "metadata_unavailable"
	ConversationObservationChanged  ConversationReason = "observation_changed"
)

// NativeProcessThread consults only a process-bound native registry entry.
// The caller brackets the process and repeats this observation before allowing
// a different writer. A missing or changing entry leaves the account in doubt.
func NativeProcessThread(ctx context.Context, provider Provider, environment map[string]string, pid processinfo.PID) string {
	if ctx.Err() != nil || provider != ProviderClaude || pid <= 0 {
		return ""
	}
	home := environmentHome(provider, environment)
	if home == "" {
		return ""
	}
	path := filepath.Join(home, "sessions", strconv.Itoa(int(pid))+".json")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > 64<<10 {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil || int64(len(data)) != before.Size() {
		return ""
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return ""
	}
	var record struct {
		PID processinfo.PID `json:"pid"`
		ID  string          `json:"sessionId"`
	}
	if json.Unmarshal(data, &record) != nil || record.PID != pid {
		return ""
	}
	id := strings.ToLower(record.ID)
	if !api.ValidUUID(id) {
		return ""
	}
	return id
}

var claudeProjectPunctuation = regexp.MustCompile("[^a-zA-Z0-9]")

// Claude writes titles to the exact thread's journal independently of its terminal
// status line. Match the SDK's bounded head/tail metadata read on inventory.
func ClaudeProcessTitle(ctx context.Context, environment map[string]string, pid processinfo.PID, cwd string) string {
	thread := NativeProcessThread(ctx, ProviderClaude, environment, pid)
	if thread == "" || !filepath.IsAbs(cwd) {
		return ""
	}
	projects := filepath.Join(environmentHome(ProviderClaude, environment), "projects")
	project := claudeProjectPunctuation.ReplaceAllString(cwd, "-")
	path := project + "/" + thread + ".jsonl"
	if len(project) > 200 {
		// The native CLI adds its own hash to long project names.
		matches, _ := fs.Glob(os.DirFS(projects), project[:200]+"-*/"+thread+".jsonl")
		if len(matches) != 1 {
			return ""
		}
		path = matches[0]
	}
	file, err := os.Open(filepath.Join(projects, path))
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	const window = 64 << 10
	custom, generated := "", ""
	offsets := []int64{0}
	if info.Size() > window {
		offsets = append(offsets, info.Size()-window)
	}
	for _, offset := range offsets {
		start := max(0, offset-1)
		data, err := io.ReadAll(io.NewSectionReader(file, start, min(info.Size(), offset+window)-start))
		if err != nil {
			return ""
		}
		if offset != 0 {
			_, data, _ = bytes.Cut(data, []byte{'\n'}) // The offset can be inside another JSON record.
		}
		for len(data) != 0 {
			var line []byte
			var complete bool
			line, data, complete = bytes.Cut(data, []byte{'\n'})
			if !complete {
				break
			}
			if !bytes.Contains(line, []byte(`"aiTitle"`)) && !bytes.Contains(line, []byte(`"customTitle"`)) {
				continue
			}
			var row struct{ Type, SessionID, CustomTitle, AITitle string }
			if json.Unmarshal(line, &row) == nil && row.SessionID == thread {
				switch row.Type {
				case "ai-title":
					generated = row.AITitle
				case "custom-title":
					custom = row.CustomTitle
				}
			}
		}
	}
	return cmp.Or(custom, generated)
}
