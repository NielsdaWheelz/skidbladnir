package sessions

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// File identifies the preserved predecessor document; SHA256 covers its exact
// bytes. These are read under the installer's legacy gateway/writer gate.
type LegacyLaunchFile struct {
	File   string
	SHA256 string
}

type LegacyLaunchBirth struct {
	NativeAssignment bool
	LegacyLaunchFile
	ID, Fingerprint, Owner string
	Profile, Workspace     string
	Provider, Account      string
	Conversation           *api.AgentConversation
	NativeThread           string
	Receipt                api.AgentLaunchReceipt
}

// Generation identifies this executor; BirthID can identify the separate
// original launch whose retained journal a checkpoint child recovered.
type LegacyLaunchWriter struct {
	LegacyLaunchFile
	Generation, BirthID, Boot  string
	PID                        process.PID
	Start                      process.StartIdentity
	Socket, NativeGeneration   string
	Conversation               api.AgentConversation
	NativeThread               string
	JournalSocket, JournalID   string
	RecordedTarget             *api.Target
	FencedRecovery, NotStarted bool
}

type LegacyLaunchManifest struct {
	Births  []LegacyLaunchBirth
	Writers []LegacyLaunchWriter
}

// ReadLegacyLaunchManifest reads committed predecessor documents without
// creating directories, probing runtimes or changing a receipt. An unknown
// birth remains ambiguous. Archived completed receipts and recorded process
// identities alone cannot establish current custody. Old executors lack the
// new revocable permit. Their ids must remain observe-only across conversion.
func ReadLegacyLaunchManifest(checkpointPath string) (LegacyLaunchManifest, error) {
	var manifest LegacyLaunchManifest
	if !filepath.IsAbs(checkpointPath) || filepath.Clean(checkpointPath) != checkpointPath {
		return manifest, errors.New("invalid checkpoint path")
	}
	manager := Manager{recovery: workspaceRecovery{path: checkpointPath}}
	for _, kind := range []string{"agent-launches", "agent-writers"} {
		dir := filepath.Join(filepath.Dir(checkpointPath), kind)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return LegacyLaunchManifest{}, err
		}
		for _, entry := range entries {
			id, ok := strings.CutSuffix(entry.Name(), ".json")
			if !ok {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			data, err := privatefile.Read(path, 1<<16)
			if err != nil {
				return LegacyLaunchManifest{}, err
			}
			file := LegacyLaunchFile{File: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
			if kind == "agent-launches" {
				if !api.ValidUUID(id) {
					return LegacyLaunchManifest{}, fmt.Errorf("invalid launch record name %s", path)
				}
				birth, err := decodeBirth(id, data)
				if err != nil {
					return LegacyLaunchManifest{}, fmt.Errorf("%s: %w", path, err)
				}
				b := LegacyLaunchBirth{LegacyLaunchFile: file, ID: id, Fingerprint: birth.Digest,
					Provider: birth.Provider, Account: birth.Account, Conversation: birth.Conversation,
					NativeThread: birth.ResumeThread, Receipt: birth.Receipt}
				if birth.Settings != nil {
					b.Profile, b.Workspace = birth.Settings.Profile, birth.Settings.CWD
				}
				if a := birth.Assignment; a != nil {
					b.NativeAssignment = true
					b.Owner, b.Profile, b.Workspace = a.Caller, a.Profile, a.CWD
				}
				manifest.Births = append(manifest.Births, b)
				continue
			}
			held, err := manager.decodeWriter(path, data)
			if err != nil {
				return LegacyLaunchManifest{}, fmt.Errorf("%s: %w", path, err)
			}
			w := LegacyLaunchWriter{LegacyLaunchFile: file, Generation: held.LaunchID, BirthID: held.BirthID,
				Boot: held.Boot, PID: held.PID, Start: held.Start, Socket: held.Socket,
				NativeGeneration: held.NativeGeneration, Conversation: held.Conversation, NativeThread: held.NativeThread,
				RecordedTarget: held.Target, FencedRecovery: held.FencedRecovery, NotStarted: held.NotStarted}
			if j := held.retainedJournal(); j != nil {
				w.JournalSocket, w.JournalID = j.Socket, j.LaunchID
			}
			manifest.Writers = append(manifest.Writers, w)
		}
	}
	return manifest, nil
}
