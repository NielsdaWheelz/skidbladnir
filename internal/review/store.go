// Package review owns outbound actions and their durable receipts.
package review

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/segmentio/encoding/json"
)

var (
	ErrInvalid  = errors.New("invalid review request")
	ErrMissing  = errors.New("review item no longer available")
	ErrStale    = errors.New("review changed")
	ErrOversize = errors.New("selection or request exceeds the review limit")
)

type Store struct {
	managedLibexec  string
	documentReaders chan struct{}
	mu              sync.Mutex
	path            string
	machine         string
	frozenInputs    []string
	frozenErr       error
	// A claim without a live dispatcher is reconciled only by observation.
	dispatching map[string]bool
	// Held result reads reuse the retirement index decoded during input admission.
	resultRetirements map[string]string
}

func New(dir, machine, managedLibexec string) *Store {
	frozen, err := readStoppedInputFence(dir)
	return &Store{managedLibexec: managedLibexec, documentReaders: make(chan struct{}, 2), path: filepath.Join(dir, "passage-actions.json"), machine: machine,
		dispatching: map[string]bool{}, frozenInputs: frozen, frozenErr: err}
}

type reservation struct {
	RequestDigest string
	Delivery      api.ReviewDelivery
}

type collection struct {
	Asides     map[string]*homeAside
	Session    api.SessionRef
	Revision   uint64
	Deliveries []reservation
}

type InputClaim struct {
	OrchestrationStop  string                      `json:"orchestrationStop,omitempty"`
	Orchestrated       bool                        `json:"orchestrated,omitempty"`
	GoalClear          bool                        `json:",omitempty"`
	QueueEditUpload    bool                        `json:"queueEditUpload,omitempty"`
	QueueEditAttempted bool                        `json:",omitempty"`
	PlanPath           string                      `json:",omitempty"`
	ThreadReferences   []api.ReviewThreadReference `json:",omitempty"`
	ContextHome        *api.SessionRef             `json:",omitempty"`
	Home               string                      `json:",omitempty"`
	ContextAside       string                      `json:",omitempty"`
	Socket             string                      `json:",omitempty"`
	WantResult         bool                        `json:",omitempty"`
	Mode               string
	Receipt            api.ReviewReceipt
}

type document struct {
	frozenInputs []string
	// Questions are keyed by the winning caller action, including dismissals.
	Questions      map[string]QuestionDecision         `json:",omitempty"`
	WorkflowStarts map[string]api.ReviewWorkflowSource `json:",omitempty"`
	AsideLaunches  map[string]api.ReviewAsideChild
	Revision       uint64
	Reviews        map[string]*collection
	Inputs         map[string]InputClaim
	// Key presence fences deleted home identities. Only aside-result/ keys retain an acknowledgement fingerprint.
	Retired map[string]string
}

func (s *Store) load() (document, error) {
	if s.frozenErr != nil {
		return document{}, s.frozenErr
	}
	file, err := privatefile.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return document{Reviews: map[string]*collection{}, Inputs: map[string]InputClaim{}, Retired: map[string]string{}, frozenInputs: s.frozenInputs}, nil
	}
	if err != nil {
		return document{}, err
	}
	d := document{frozenInputs: s.frozenInputs}
	err = errors.Join(json.NewDecoder(file).Decode(&d), file.Close())
	if err == nil && (d.Reviews == nil || d.Retired == nil || d.Inputs == nil) {
		err = errors.New("invalid private review document")
	}
	return d, err
}

func (s *Store) read(f func(*document) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.load()
	if err != nil {
		return err
	}
	return f(&d)
}

func (s *Store) update(f func(*document) error) error {
	return s.read(func(d *document) error {
		if err := f(d); err != nil {
			return err
		}
		return s.write(d)
	})
}

// Publish live ownership under the same lock as the successful durable claim.
func (s *Store) claim(id string, active map[string]bool, prepare func(*document) (bool, error)) (owned bool, err error) {
	err = s.read(func(d *document) error {
		if d.frozen(id) {
			return ErrStale
		}
		newOwner, err := prepare(d)
		if err != nil {
			return err
		}
		if err = s.write(d); err == nil && newOwner {
			active[id] = true
			owned = true
		}
		return err
	})
	return
}

func (s *Store) write(d *document) error {
	// Never rewrite a store that contains an input this wire schema cannot
	// reproduce. Its original bytes are needed for old-owner disposition.
	for _, review := range d.Reviews {
		for _, entry := range review.Deliveries {
			if entry.Delivery.Digest != digest(entry.Delivery.Input) {
				return errors.New("passage actions require disposition with their previous writer")
			}
		}
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(s.path, b)
}

func digest(v any) string {
	// All inputs are owned wire structs or scalars with total JSON encodings.
	b, _ := api.EncodeJSON(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (d *document) changed(c *collection) {
	d.Revision++
	c.Revision = d.Revision
}

func (d *document) collection(handle string) (*collection, error) {
	c := d.Reviews[handle]
	if c == nil {
		return nil, ErrMissing
	}
	return c, nil
}

// Every home edit advances the document revision when it changes its collection.
// An exact retry confirms the previous replacement, including its directory entry.
func (s *Store) editCollection(handle string, ref *api.SessionRef, edit func(*document, *collection) error) error {
	return s.read(func(d *document) error {
		c := d.Reviews[handle]
		if ref != nil {
			// The collection belongs to this exact session lifetime.
			if !sessions.ValidSessionRef(*ref) || ref.Handle() != handle {
				return ErrInvalid
			}
			if ref.Machine != s.machine || c != nil && c.Session != *ref {
				return ErrStale
			}
			if c == nil {
				c = &collection{Session: *ref}
				d.Reviews[handle] = c
			}
		} else if c == nil {
			return ErrMissing
		}
		revision := d.Revision
		if err := edit(d, c); err != nil {
			return err
		}
		if revision == d.Revision {
			return privatefile.Sync(s.path)
		}
		return s.write(d)
	})
}
