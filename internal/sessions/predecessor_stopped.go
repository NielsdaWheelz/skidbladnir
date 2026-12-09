package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The caller has already proved the recorded kernel process is gone. The
// matching free lease protects the native owner as well, and a socket which
// still accepts peers cannot be archived regardless of its recorded pid.
func (m *Manager) stoppedLegacyWriter(ctx context.Context, w agentWriter) LegacyLaunchProof {
	if w.NativeGeneration != "" || w.Target == nil || *w.Target != (api.Target{ConversationID: w.Conversation.Thread}) {
		return LegacyLaunchProof{}
	}
	birth, err := m.readBirth(w.birthID())
	if err != nil || birth.Receipt.State != "created" || birth.Receipt.Interface != api.LaunchManaged ||
		birth.Receipt.Target == nil || *birth.Receipt.Target != *w.Target || !birth.matchesConversation(w.Conversation) {
		return LegacyLaunchProof{}
	}
	native, err := m.legacyWorkerNativeThread(w)
	if err != nil {
		return LegacyLaunchProof{}
	}
	dialer := net.Dialer{Timeout: 250 * time.Millisecond}
	peer, err := dialer.DialContext(ctx, "unix", w.Socket)
	if err == nil {
		peer.Close()
		return LegacyLaunchProof{}
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return LegacyLaunchProof{}
	}
	if generation, err := m.releasedWorkerGeneration(w.Socket); err != nil || generation != w.LaunchID {
		return LegacyLaunchProof{}
	}
	return LegacyLaunchProof{Phase: LegacyLaunchStopped, Generation: w.LaunchID, Boot: w.Boot,
		PID: w.PID, Start: w.Start, Socket: w.Socket, Conversation: w.Conversation, NativeThread: native,
		Evidence: "original detached writer stopped; prior work preserved without a provider retirement claim"}
}

type stoppedPredecessorWriter struct {
	Conversation api.AgentConversation `json:"conversation"`
	Socket       string                `json:"socket"`
}

// MarkStoppedPredecessorWriters permanently prevents reuse of the stopped
// generation's journal. Persist under the predecessor publication fence.
func (m *Manager) MarkStoppedPredecessorWriters(q LegacyLaunchQualification) error {
	if len(q.Blockers) != 0 {
		return errors.New("cannot mark unresolved predecessor writers")
	}
	stopped := map[string]stoppedPredecessorWriter{}
	for gen, w := range q.Writers {
		if w.Phase == LegacyLaunchStopped {
			if w.Generation != gen || w.Binding != nil {
				return errors.New("invalid stopped predecessor writer proof")
			}
			stopped[gen] = stoppedPredecessorWriter{Conversation: w.Conversation, Socket: w.Socket}
		}
	}
	path := filepath.Join(filepath.Dir(m.recovery.path), "stopped-predecessor-writers.json")
	previous, err := readStoppedPredecessorWriters(path)
	if err == nil {
		if !maps.Equal(previous, stopped) {
			return errors.New("stopped predecessor writer disposition changed")
		}
		return privatefile.SealAuthority(path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(stopped) == 0 {
		return nil
	}
	b, err := json.Marshal(stopped)
	if err != nil {
		return err
	}
	return privatefile.WriteAuthority(path, b)
}

func readStoppedPredecessorWriters(path string) (map[string]stoppedPredecessorWriter, error) {
	b, err := privatefile.Read(path, 1<<20)
	if err != nil {
		return nil, err
	}
	var stopped map[string]stoppedPredecessorWriter
	if strictjson.Decode(b, &stopped) != nil || stopped == nil {
		return nil, errors.New("invalid stopped predecessor writer dispositions")
	}
	for gen, w := range stopped {
		_, socketErr := managedworker.SocketKey(filepath.Dir(path), w.Socket)
		c := w.Conversation
		if !api.ValidUUID(gen) || socketErr != nil || c.Provider == "" || !api.ValidSHA256(c.Account) || !api.ValidUUID(c.Thread) {
			return nil, errors.New("invalid stopped predecessor writer identity")
		}
	}
	return stopped, nil
}

func (m *Manager) stoppedPredecessorJournal(w agentWriter) (string, error) {
	journal := w.retainedJournal()
	if journal == nil {
		return "", nil
	}
	path := filepath.Join(filepath.Dir(m.recovery.path), "stopped-predecessor-writers.json")
	stopped, err := readStoppedPredecessorWriters(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, old := range stopped {
		if old.Socket == journal.Socket {
			if old.Conversation != w.Conversation {
				return "", errors.New("stopped predecessor journal names a different conversation")
			}
			return old.Socket, nil
		}
	}
	return "", nil
}
