// Package review owns retained passages, frozen outbound requests and their receipts.
package review

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

// RevisionConflict carries the current revision so the editor can preserve both versions.
type RevisionConflict struct{ Current int }

func (e RevisionConflict) Error() string { return ErrStale.Error() }

func (e RevisionConflict) Unwrap() error { return ErrStale }

type Store struct {
	mu      sync.Mutex
	path    string
	machine string
	// A claim without a live dispatcher is reconciled only by observation.
	dispatching map[string]bool
	launching   map[string]bool
	// Held result reads reuse the retirement index decoded during input admission.
	resultRetirements map[string]string
}

func New(dir, machine string) *Store {
	return &Store{path: filepath.Join(dir, "reviews.json"), machine: machine, dispatching: map[string]bool{}, launching: map[string]bool{}}
}

type keptMark struct {
	Mark    api.ReviewMark
	Created string
}

type reservation struct {
	RequestDigest string
	DraftKey      string
	Delivery      api.ReviewDelivery
}

type collection struct {
	Asides     map[string]*homeAside
	Session    api.SessionRef
	Revision   uint64
	NextNumber int
	Marks      []keptMark
	Deliveries []reservation
}

type InputClaim struct {
	Socket     string `json:",omitempty"`
	WantResult bool   `json:",omitempty"`
	Mode       string
	Receipt    api.ReviewReceipt
}

type document struct {
	AsideOrigins  map[string]AsideOrigin
	AsideLaunches map[string]api.ReviewAsideChild
	Revision      uint64
	Reviews       map[string]*collection
	Inputs        map[string]InputClaim
	// Key presence fences deleted home identities. Only aside-result/ keys retain an acknowledgement fingerprint.
	Retired map[string]string
}

func (s *Store) load() (document, error) {
	file, err := privatefile.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return document{Reviews: map[string]*collection{}, Inputs: map[string]InputClaim{}, Retired: map[string]string{}}, nil
	}
	if err != nil {
		return document{}, err
	}
	var d document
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
			// A mark's source may be remote. Its collection belongs to this host.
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

func (c *collection) summary(handle string) api.ReviewSummary {
	return api.ReviewSummary{Handle: handle, Session: c.Session, Revision: c.Revision, MarkCount: len(c.Marks)}
}

// A cursor addresses an index in one revision of the ordered collection.
func page(cursor string, revision uint64, total, limit int) (start, end int, next string, err error) {
	if cursor != "" {
		head, tail, ok := strings.Cut(cursor, ".")
		r, e := strconv.ParseUint(head, 10, 64)
		index, ierr := strconv.Atoi(tail)
		if !ok || e != nil || ierr != nil || index <= 0 || head != strconv.FormatUint(r, 10) || tail != strconv.Itoa(index) {
			err = ErrInvalid
			return
		}
		if r != revision || index >= total {
			err = ErrStale
			return
		}
		start = index
	}
	end = min(start+limit, total)
	if end < total {
		next = strconv.FormatUint(revision, 10) + "." + strconv.Itoa(end)
	}
	return
}

func (s *Store) List(cursor string) (out api.ReviewList, err error) {
	err = s.read(func(d *document) error {
		handles := slices.Sorted(maps.Keys(d.Reviews))
		start, end, next, err := page(cursor, d.Revision, len(handles), api.ReviewPageEntries)
		if err != nil {
			return err
		}
		out = api.ReviewList{Reviews: []api.ReviewSummary{}, Next: next}
		for _, h := range handles[start:end] {
			out.Reviews = append(out.Reviews, d.Reviews[h].summary(h))
		}
		return nil
	})
	return
}

func (s *Store) Detail(handle, cursor string, known map[string]int) (out api.ReviewDetail, err error) {
	err = s.read(func(d *document) error {
		c, err := d.collection(handle)
		if err != nil {
			return err
		}
		asides := c.asideRefs()
		total := len(c.Marks) + len(c.Deliveries) + len(asides)
		for limit := api.ReviewPageEntries; ; {
			start, end, next, err := page(cursor, c.Revision, total, limit)
			if err != nil {
				return err
			}
			out = api.ReviewDetail{Review: c.summary(handle), Marks: []api.ReviewMarkEntry{}, Deliveries: []api.ReviewDeliverySummary{}, Asides: []api.ReviewAsideTurnRef{}, Next: next}
			for i := start; i < end; i++ {
				if i < len(c.Marks) {
					m := c.Marks[i].Mark
					ref := api.ReviewMarkRef{ID: m.ID, Revision: m.Revision}
					entry := api.ReviewMarkEntry{State: c.markState(ref)}
					if revision, offered := known[m.ID]; offered && revision == m.Revision {
						entry.Retained = &ref
					} else {
						entry.Mark = &m
					}
					out.Marks = append(out.Marks, entry)
				} else if i < len(c.Marks)+len(c.Deliveries) {
					a := c.Deliveries[i-len(c.Marks)].Delivery
					out.Deliveries = append(out.Deliveries, api.ReviewDeliverySummary{ID: a.ID, Receipt: a.Receipt})
				} else {
					out.Asides = append(out.Asides, asides[i-len(c.Marks)-len(c.Deliveries)])
				}
			}
			// A single item is indivisible. The gateway owns the size refusal for it.
			if end-start <= 1 {
				return nil
			}
			body, err := api.EncodeJSON(out)
			if err != nil || len(body)+1 <= api.ReviewResponseLimit {
				return err
			}
			limit = (end - start) / 2
		}
	})
	return
}

func (s *Store) Delete(handle string) error {
	return s.read(func(d *document) error {
		c, err := d.collection(handle)
		if errors.Is(err, ErrMissing) {
			// A previous delete may have committed before answer cleanup.
			if cleanup := s.removeAsideResults(handle); cleanup != nil {
				return cleanup
			}
		}
		if err != nil {
			return err
		}
		if err := c.retireAsides(d.Retired); err != nil {
			return err
		}
		for _, r := range c.Deliveries {
			a := r.Delivery
			if a.Receipt == nil || a.Receipt.State == "claimed" || a.Receipt.State == "queued" {
				return ErrStale
			}
			d.Retired[a.ID] = ""
			if r.DraftKey != "" && a.Receipt.State == "unknown" {
				d.Retired[r.DraftKey] = ""
			}
		}
		for _, m := range c.Marks {
			d.Retired[handle+"/"+m.Mark.ID] = ""
		}
		d.changed(c)
		delete(d.Reviews, handle)
		if err := s.write(d); err != nil {
			return err
		}
		return s.removeAsideResults(handle)
	})
}

func (c *collection) markIndex(id string) int {
	return slices.IndexFunc(c.Marks, func(m keptMark) bool { return m.Mark.ID == id })
}

func (s *Store) Mark(handle, id string) (out api.ReviewMark, err error) {
	err = s.read(func(d *document) error {
		c, err := d.collection(handle)
		if err != nil {
			return err
		}
		index := c.markIndex(id)
		if index < 0 {
			return ErrMissing
		}
		out = c.Marks[index].Mark
		return nil
	})
	return
}

func (s *Store) Keep(handle, id string, edit api.ReviewMarkEdit) (out api.ReviewMark, err error) {
	if !api.ValidUUID(id) || edit.ExpectedRevision < 0 || (edit.ExpectedRevision == 0) != (edit.Snapshot != nil) {
		return out, ErrInvalid
	}
	note := ""
	if edit.Note != nil {
		note = *edit.Note
	} else if edit.ExpectedRevision > 0 {
		return out, ErrInvalid
	}
	if edit.Snapshot != nil {
		if err := ValidateSnapshot(*edit.Snapshot); err != nil {
			return out, err
		}
	}
	err = s.editCollection(handle, edit.Session, func(d *document, c *collection) error {
		index := c.markIndex(id)
		if _, deleted := d.Retired[handle+"/"+id]; deleted {
			return ErrStale
		}
		if edit.ExpectedRevision == 0 {
			// Session identifies the home collection; it is independent of mark content.
			created := digest(struct {
				Snapshot *api.ReviewSnapshot
				Note     string
			}{edit.Snapshot, note})
			if index >= 0 {
				out = c.Marks[index].Mark
				if c.Marks[index].Created != created {
					return RevisionConflict{out.Revision}
				}
				return nil
			}
			c.NextNumber++
			out = api.ReviewMark{ID: id, Number: c.NextNumber, Revision: 1, Snapshot: *edit.Snapshot, Note: note}
			c.Marks = append(c.Marks, keptMark{Mark: out, Created: created})
		} else {
			if index < 0 {
				return ErrMissing
			}
			out = c.Marks[index].Mark
			if out.Revision != edit.ExpectedRevision {
				return RevisionConflict{out.Revision}
			}
			out.Revision++
			out.Note = note
			c.Marks[index].Mark = out
		}
		d.changed(c)
		return nil
	})
	return
}

func (s *Store) DeleteMark(handle, id string, expected int) error {
	if expected <= 0 {
		return ErrInvalid
	}
	return s.editCollection(handle, nil, func(d *document, c *collection) error {
		index := c.markIndex(id)
		if index < 0 {
			return ErrMissing
		}
		if current := c.Marks[index].Mark.Revision; current != expected {
			return RevisionConflict{current}
		}
		d.Retired[handle+"/"+id] = ""
		c.Marks = slices.Delete(c.Marks, index, index+1)
		d.changed(c)
		return nil
	})
}
