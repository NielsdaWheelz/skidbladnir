package sessions

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type sessionFamily struct {
	Parent    *api.SessionRef  `json:"parent,omitempty"`
	Admission string           `json:"admission,omitempty"`
	Previous  []api.SessionRef `json:"previous,omitempty"`
}

func encodeFamily(family sessionFamily) string {
	if family.Parent == nil && len(family.Previous) == 0 {
		return ""
	}
	data, _ := json.Marshal(family)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeFamily(encoded string) (sessionFamily, error) {
	var family sessionFamily
	if encoded == "" {
		return family, nil
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || !json.Valid(data) {
		return family, branchUnresolved()
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&family) != nil {
		return sessionFamily{}, branchUnresolved()
	}
	if family.Parent != nil {
		if !ValidSessionRef(*family.Parent) || !ValidBranchID(family.Admission) {
			return sessionFamily{}, branchUnresolved()
		}
	} else if family.Admission != "" || len(family.Previous) == 0 {
		return sessionFamily{}, branchUnresolved()
	}
	for _, previous := range family.Previous {
		if !ValidSessionRef(previous) {
			return sessionFamily{}, branchUnresolved()
		}
	}
	return family, nil
}

type closeFence struct {
	ID          string `json:"id"`
	Mode        string `json:"mode"`
	PaneID      string `json:"paneId,omitempty"`
	Dispatching bool   `json:"dispatching,omitempty"`
	PreCut      bool   `json:"preCut,omitempty"`
}

type branchClaims struct {
	Canceled     []string                         `json:"canceled,omitempty"`
	Children     []api.BranchRegistration         `json:"children,omitempty"`
	Retiring     []api.BranchRegistration         `json:"retiring,omitempty"`
	Reservations map[string]api.BranchReservation `json:"reservations,omitempty"`
	Fence        *closeFence                      `json:"fence,omitempty"`
	Relationship *api.Relationship                `json:"relationship,omitempty"`
	Edits        map[string]api.ParentEditReceipt `json:"edits,omitempty"`
	Unresolved   bool                             `json:"unresolved,omitempty"`
}

func (node *branchClaims) pending() bool {
	for _, reservation := range node.Reservations {
		if reservation.Disposition == api.BranchReserved {
			return true
		}
	}
	return false
}

// A parent owns its admissions even if a remote child is offline. Keep them
// independent of the periodically captured workspace recipe. Recovery moves
// these records only across its verified session mapping.
type branchStore struct {
	Completed  map[string]tmux.ServerIdentity `json:"completed,omitempty"`
	Nodes      map[string]*branchClaims       `json:"nodes"`
	Restored   map[string]api.SessionRef      `json:"restored,omitempty"`
	GrantFence *branchGrantFence              `json:"grantFence,omitempty"`
}

type branchGrantFence struct {
	Epoch      string          `json:"epoch"`
	Generation uint64          `json:"generation"`
	ID         string          `json:"id,omitempty"`
	Edit       *api.ParentEdit `json:"edit,omitempty"`
}

func (manager *Manager) branchFile() string {
	return filepath.Join(filepath.Dir(manager.recovery.path), "session-branches-"+manager.recovery.machine.String()+".json")
}

func (manager *Manager) branchFormatFile() string {
	return manager.branchFile() + ".format"
}

func (manager *Manager) readBranches() (branchStore, error) {
	marker, err := privatefile.Read(manager.branchFormatFile(), 2)
	if err != nil || string(marker) != "2\n" {
		return branchStore{}, branchUnresolved()
	}
	path := manager.branchFile()
	if manager.branchDirty {
		if privatefile.Sync(path) != nil {
			return branchStore{}, branchUnresolved()
		}
		manager.branchDirty = false
	}
	return readBranchStore(path)
}

func readBranchStore(path string) (branchStore, error) {
	data, err := branchStoreBytes(path)
	if err != nil {
		return branchStore{}, errors.Join(branchUnresolved(), err)
	}
	return decodeBranchStore(data)
}

func branchStoreBytes(path string) ([]byte, error) {
	file, err := privatefile.Open(path)
	if err != nil {
		return nil, err
	}
	// Exact dispositions cannot be expired. The protected local document grows
	// with them, while the network requests that add them remain bounded.
	data, err := io.ReadAll(file)
	return data, errors.Join(err, file.Close())
}

func decodeBranchStore(data []byte) (branchStore, error) {
	var store branchStore
	if strictjson.Decode(data, &store) != nil || store.Nodes == nil {
		return branchStore{}, branchUnresolved()
	}
	if fence := store.GrantFence; fence != nil {
		if !ValidBranchID(fence.Epoch) || fence.Generation == 0 && (fence.ID != "" || fence.Edit != nil) ||
			fence.Generation > 0 && (fence.Edit == nil || fence.ID != fence.Edit.ID ||
				!ValidParentGrant(api.ParentGrant{Epoch: fence.Epoch, Generation: fence.Generation, Edit: *fence.Edit})) {
			return branchStore{}, branchUnresolved()
		}
	}
	for token, node := range store.Nodes {
		if token == "" || node == nil {
			return branchStore{}, branchUnresolved()
		}
		for _, edges := range [][]api.BranchRegistration{node.Children, node.Retiring} {
			for _, edge := range edges {
				if !ValidBranchRegistration(edge) {
					return branchStore{}, branchUnresolved()
				}
			}
		}
		for id, reservation := range node.Reservations {
			if id != reservation.ID || !ValidBranchReservation(reservation) {
				return branchStore{}, branchUnresolved()
			}
		}
		for id, receipt := range node.Edits {
			if !ValidParentEditReceipt(receipt) || id != receipt.Edit.ID {
				return branchStore{}, branchUnresolved()
			}
		}
		if node.Relationship != nil && !ValidBranchRelationship(*node.Relationship) {
			return branchStore{}, branchUnresolved()
		}
		if fence := node.Fence; fence != nil && (!ValidBranchID(fence.ID) || fence.Mode != "terminal" && fence.Mode != "interrupt") {
			return branchStore{}, branchUnresolved()
		}
	}
	for _, ref := range store.Restored {
		if !ValidSessionRef(ref) {
			return branchStore{}, branchUnresolved()
		}
	}
	return store, nil
}

func (manager *Manager) saveBranches(store branchStore) error {
	path := manager.branchFile()
	err := saveBranchStore(path, store)
	if !errors.Is(err, ErrBranchWriteUnknown) {
		return err
	}
	manager.branchDirty = true
	if syncErr := privatefile.Sync(path); syncErr != nil {
		return errors.Join(err, syncErr)
	}
	expected, encodeErr := json.Marshal(store)
	observed, readErr := branchStoreBytes(path)
	if encodeErr == nil && readErr == nil {
		if bytes.Equal(expected, observed) {
			manager.branchDirty = false
			return nil
		}
		// The exclusive writer only replaces the file atomically. A different
		// valid snapshot proves that the previous state survived the attempt.
		if _, readErr = decodeBranchStore(observed); readErr == nil {
			manager.branchDirty = false
			return fmt.Errorf("%w: %v", ErrBranchWriteRefused, err)
		}
	}
	return errors.Join(err, encodeErr, readErr)
}

func saveBranchStore(path string, store branchStore) error {
	for key, n := range store.Nodes {
		if len(n.Canceled) == 0 && n.Fence == nil && len(n.Reservations) == 0 && len(n.Children) == 0 && len(n.Retiring) == 0 &&
			n.Relationship == nil && len(n.Edits) == 0 && !n.Unresolved {
			delete(store.Nodes, key)
		}
	}
	data, err := json.Marshal(store)
	if err != nil {
		return err
	}
	if err = privatefile.WriteFile(path, data); err != nil {
		return errors.Join(ErrBranchWriteUnknown, err)
	}
	return nil
}

func (store branchStore) project(token, encoded string) (api.Relationship, sessionFamily, error) {
	family, err := decodeFamily(encoded)
	if err != nil {
		return api.Relationship{}, sessionFamily{}, err
	}
	if claims := store.Nodes[token]; claims != nil {
		if claims.Unresolved {
			return api.Relationship{}, family, branchUnresolved()
		}
		if claims.Relationship != nil {
			return *claims.Relationship, family, nil
		}
	}
	revision := api.BaseParentRevision
	if family.Parent != nil {
		revision = family.Admission
	}
	return api.Relationship{Parent: family.Parent, Revision: revision}, family, nil
}

var (
	ErrBranchWriteUnknown = errors.New("branch mutation completion is unknown")
	ErrBranchWriteRefused = errors.New("branch mutation did not reach storage")
)

func (store branchStore) claims(token string) *branchClaims {
	n := store.Nodes[token]
	if n == nil {
		n = &branchClaims{}
		store.Nodes[token] = n
	}
	return n
}

// RestoreWorkspace proved the native id map with a fresh capture. A recovery
// never carries an old close confirmation into a replacement lifetime.
func (manager *Manager) restoreBranches(ctx context.Context, source checkpoint, destination tmux.ServerIdentity, ids map[string]string) error {
	store, err := manager.readBranches()
	if err != nil {
		return err
	}
	if store.Restored == nil {
		store.Restored = map[string]api.SessionRef{}
	}
	if store.Completed == nil {
		store.Completed = map[string]tmux.ServerIdentity{}
	}
	local := manager.recovery.machine.String()
	for oldID, newID := range ids {
		oldToken := source.Source.Server.SessionToken(oldID)
		current := api.SessionRef{Machine: local, TmuxID: newID, IdentityToken: destination.SessionToken(newID)}
		store.Restored[oldToken] = current
		if claims := store.Nodes[oldToken]; claims != nil {
			if claims.Fence == nil || !claims.Fence.PreCut {
				claims.Fence = nil
			}
			claims.Canceled = nil
			store.Nodes[current.IdentityToken] = claims
			delete(store.Nodes, oldToken)
		}
	}
	for token, ref := range store.Restored {
		if current, found := store.Restored[ref.IdentityToken]; found {
			store.Restored[token] = current
		}
	}
	for _, claims := range store.Nodes {
		for _, edges := range [][]api.BranchRegistration{claims.Children, claims.Retiring} {
			for index, edge := range edges {
				edges[index].Child = store.current(edge.Child)
			}
		}
		if relation := claims.Relationship; relation != nil && relation.Parent != nil && relation.Parent.Machine == local {
			if current, found := store.Restored[relation.Parent.IdentityToken]; found {
				relation.Parent = &current
			}
		}
	}
	for old, previous := range store.Completed {
		if previous == source.Source.Server {
			store.Completed[old] = destination
		}
	}
	store.Completed[source.Source.Server.SessionToken("$0")] = destination
	for _, s := range source.Sessions {
		previous := api.SessionRef{Machine: local, TmuxID: s.Key, IdentityToken: source.Source.Server.SessionToken(s.Key)}
		current := store.Restored[previous.IdentityToken]
		family, err := decodeFamily(s.Family)
		if err != nil {
			return err
		}
		family.Previous = append(family.Previous, previous)
		if p := family.Parent; p != nil && p.Machine == local {
			if mapped, ok := store.Restored[p.IdentityToken]; ok {
				family.Parent = &mapped
			}
		}
		applied, err := manager.tmux.SetSessionFamily(ctx, current.TmuxID, destination, s.Family, encodeFamily(family))
		if err != nil {
			return err
		}
		if !applied {
			return branchChanged()
		}
	}
	return manager.saveBranches(store)
}
