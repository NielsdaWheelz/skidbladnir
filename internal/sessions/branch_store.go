package sessions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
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
	RetirementID string `json:"retirementId,omitempty"`
	Root         string `json:"root,omitempty"`
	PanePID      int    `json:"panePid,omitempty"` // direct terminal root observed when confirmed
	ID           string `json:"id"`
	Mode         string `json:"mode"`
	PaneID       string `json:"paneId,omitempty"`
	Dispatching  bool   `json:"dispatching,omitempty"`
	PreCut       bool   `json:"preCut,omitempty"`
}

type managedCloseReceipt struct {
	WriterID string             `json:"writerId"`
	Expected api.PeerForeground `json:"expected"`
	Closed   bool               `json:"closed"`
}

type branchClaims struct {
	ManagedCloses map[string]managedCloseReceipt   `json:"managedCloses,omitempty"`
	Canceled      []string                         `json:"canceled,omitempty"`
	Children      []api.BranchRegistration         `json:"children,omitempty"`
	Retiring      []api.BranchRegistration         `json:"retiring,omitempty"`
	Reservations  map[string]api.BranchReservation `json:"reservations,omitempty"`
	Fence         *closeFence                      `json:"fence,omitempty"`
	Relationship  *api.Relationship                `json:"relationship,omitempty"`
	Edits         map[string]api.ParentEditReceipt `json:"edits,omitempty"`
	Unresolved    bool                             `json:"unresolved,omitempty"`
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

var errBranchUpgrade = errors.New("branch state needs conversion. run the signed skid v0.34.0 gateway with the original workspace and tmux sessions, then retry")

// A fresh store is safe only when none of the old sources carries a decision.
// A crash after the empty store publication repeats this same proof under the
// workspace lock. The marker is the commit.
func (manager *Manager) ensureBranchFormat(ctx context.Context) error {
	marker, err := privatefile.Read(manager.branchFormatFile(), 2)
	if err == nil {
		if string(marker) != "2\n" {
			return branchUnresolved()
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := manager.branchFile()
	for _, source := range []string{path + ".cutover", manager.recovery.path} {
		if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(errBranchUpgrade, err)
		}
	}
	const empty = `{"nodes":{}}`
	data, err := privatefile.Read(path, len(empty))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errBranchUpgrade, err)
	}
	if err == nil && string(data) != empty {
		return errBranchUpgrade
	}
	ctx, cancel := context.WithTimeout(ctx, RecoveryTimeout)
	defer cancel()
	live, err := manager.tmux.ReadCurrentInventory(ctx, tmux.ServerIdentity{})
	if err != nil {
		return err
	}
	for _, row := range live.Rows {
		if row.LocalSession.Family != "" {
			return errBranchUpgrade
		}
	}
	if live.Server != (tmux.ServerIdentity{}) {
		if err := manager.requireManaged(ctx, tmux.ServerObservation{Identity: live.Server, SessionCount: len(live.Rows)}, true); err != nil {
			return err
		}
	}
	manager.branchDirty = true
	if err := privatefile.WriteFile(path, []byte(empty)); err != nil {
		return err
	}
	return privatefile.WriteFile(manager.branchFormatFile(), []byte("2\n"))
}

// A failed replacement may already be visible. Confirm its file and directory
// before any later read uses that state as evidence.
func (manager *Manager) syncBranches() error {
	if manager.branchDirty {
		if err := privatefile.Sync(manager.branchFile()); err != nil {
			return err
		}
		manager.branchDirty = false
	}
	return nil
}

func (manager *Manager) readBranches() (branchStore, error) {
	marker, err := privatefile.Read(manager.branchFormatFile(), 2)
	if err != nil || string(marker) != "2\n" {
		return branchStore{}, branchUnresolved()
	}
	if err := manager.syncBranches(); err != nil {
		return branchStore{}, branchUnresolved()
	}
	return manager.readBranchStore()
}

func (manager *Manager) readBranchStore() (branchStore, error) {
	data, err := privatefile.ReadAll(manager.branchFile())
	if err != nil {
		return branchStore{}, errors.Join(branchUnresolved(), err)
	}
	return manager.decodeBranchStore(data)
}

func (manager *Manager) decodeBranchStore(data []byte) (branchStore, error) {
	var store branchStore
	digest := sha256.Sum256(data)
	if manager.branchDigest != nil && *manager.branchDigest == digest {
		// These bytes passed every check below. Each caller still owns fresh maps.
		if json.Unmarshal(data, &store) != nil {
			return branchStore{}, branchUnresolved()
		}
		return store, nil
	}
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
		for id, receipt := range node.ManagedCloses {
			if !api.ValidUUID(token) || !ValidBranchID(id) || !api.ValidUUID(receipt.WriterID) || !api.ValidPeerForeground(receipt.Expected) {
				return branchStore{}, branchUnresolved()
			}
		}
		if fence := node.Fence; fence != nil && (fence.RetirementID != "" && (!fence.Dispatching || fence.Mode != "managed" || !api.ValidUUID(fence.RetirementID)) || !ValidBranchID(fence.ID) || fence.Mode != "terminal" && fence.Mode != "interrupt" && fence.Mode != "managed") {
			return branchStore{}, branchUnresolved()
		}
	}
	for _, ref := range store.Restored {
		if !ValidSessionRef(ref) {
			return branchStore{}, branchUnresolved()
		}
	}
	manager.branchDigest = &digest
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
	observed, readErr := privatefile.ReadAll(path)
	if encodeErr == nil && readErr == nil {
		if bytes.Equal(expected, observed) {
			manager.branchDirty = false
			return nil
		}
		// The exclusive writer only replaces the file atomically. A different
		// valid snapshot proves that the previous state survived the attempt.
		if _, readErr = manager.decodeBranchStore(observed); readErr == nil {
			manager.branchDirty = false
			return fmt.Errorf("%w: %v", ErrBranchWriteRefused, err)
		}
	}
	return errors.Join(err, encodeErr, readErr)
}

func saveBranchStore(path string, store branchStore) error {
	for key, n := range store.Nodes {
		if len(n.Canceled) == 0 && n.Fence == nil && len(n.Reservations) == 0 && len(n.Children) == 0 && len(n.Retiring) == 0 &&
			n.Relationship == nil && len(n.ManagedCloses) == 0 && len(n.Edits) == 0 && !n.Unresolved {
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

func (store branchStore) checkBirthReservation(parent api.SessionRef, admission string) error {
	claims := store.claims(branchKey(parent))
	reservation := claims.Reservations[admission]
	if claims.Unresolved || claims.Fence != nil || reservation.Disposition != api.BranchReserved ||
		reservation.BirthRevision != "" || reservation.Grant != nil || reservation.Machine != parent.Machine || reservation.Parent != parent {
		return branchChanged()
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

// CheckPredecessorAdmissions checks the installed host's checkpoint and parent
// ledger. retainedNative is the observed inventory for a gateway-only cutover.
func (manager *Manager) CheckPredecessorAdmissions(retainedNative []RetirementEntry) error {
	recipe, failure := manager.readCheckpoint()
	if failure != nil || recipe != nil && recipe.Attempted {
		return errors.New("let the original gateway save a valid, settled workspace checkpoint")
	}
	if recipe != nil && len(recipe.Agents) != 0 {
		gone, failure := sourceGone(recipe.Source)
		if failure != nil || gone {
			return errors.New("settle the predecessor checkpoint with its original terminal server")
		}
		for pane, agent := range recipe.Agents {
			if !slices.ContainsFunc(retainedNative, func(row RetirementEntry) bool {
				if row.Server != recipe.Source.Server || row.PaneID != pane ||
					!row.Native || row.Managed || row.Detached || row.ForegroundUnknown ||
					row.NativeProcess.PID == 0 || row.Provider != agent.Provider.String() ||
					(agent.Resume != nil && row.Profile != string(agent.Resume.Profile)) {
					return false
				}
				observed, err := process.Observe(row.NativeProcess.PID)
				return err == nil && observed == row.NativeProcess
			}) {
				return fmt.Errorf("settle predecessor checkpoint pane %s on its original release", pane)
			}
		}
	}
	if _, err := os.Stat(manager.branchFormatFile()); errors.Is(err, os.ErrNotExist) && recipe == nil {
		// Before the first startup a new host can have neither file. Once
		// either part exists, only the old host can repair its publication.
		for _, path := range []string{manager.branchFile(), manager.branchFile() + ".cutover"} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return errors.New("original parent admission store is incomplete or unreadable")
			}
		}
		return nil
	}
	store, err := manager.readBranches()
	if err != nil {
		return fmt.Errorf("inspect original parent admissions: %w", err)
	}
	for _, node := range store.Nodes {
		for _, reservation := range node.Reservations {
			if reservation.Disposition == api.BranchReserved {
				return fmt.Errorf("settle parent reservation %s on its original host", reservation.ID)
			}
		}
		if node.Fence != nil {
			return fmt.Errorf("settle parent close %s on its original host", node.Fence.ID)
		}
		if node.Unresolved || len(node.Retiring) != 0 {
			return errors.New("settle unresolved parent relationships on their original host")
		}
	}
	return nil
}
