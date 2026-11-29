package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Only pre-marker checkpoint admission and the converter read this encoding.
func decodeLegacyFamily(encoded string) (sessionFamily, bool, error) {
	if encoded == "" {
		return sessionFamily{}, false, nil
	}
	var old struct {
		Parent    *api.SessionRef  `json:"parent,omitempty"`
		Admission string           `json:"admission,omitempty"`
		Previous  []api.SessionRef `json:"previous,omitempty"`
		Promoted  bool             `json:"promoted,omitempty"`
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || strictjson.Decode(raw, &old) != nil {
		return sessionFamily{}, false, branchUnresolved()
	}
	if old.Parent != nil {
		if old.Promoted || !ValidSessionRef(*old.Parent) || !ValidBranchID(old.Admission) {
			return sessionFamily{}, false, branchUnresolved()
		}
	} else if old.Admission != "" || !old.Promoted && len(old.Previous) == 0 {
		return sessionFamily{}, false, branchUnresolved()
	}
	for _, ref := range old.Previous {
		if !ValidSessionRef(ref) {
			return sessionFamily{}, false, branchUnresolved()
		}
	}
	return sessionFamily{Parent: old.Parent, Admission: old.Admission, Previous: old.Previous}, old.Promoted, nil
}

func (manager *Manager) cutoverRelationship(token string, family sessionFamily, promoted bool) api.Relationship {
	if promoted {
		digest := sha256.Sum256([]byte("skid legacy promotion " + manager.recovery.machine.String() + " " + token))
		return api.Relationship{Revision: hex.EncodeToString(digest[:16])}
	}
	return api.Relationship{Parent: family.Parent, Revision: api.BaseParentRevision}
}

func cutoverRef(local, token string) (api.SessionRef, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return api.SessionRef{}, branchUnresolved()
	}
	ref := api.SessionRef{Machine: local, TmuxID: "$" + parts[3], IdentityToken: token}
	if !ValidSessionRef(ref) {
		return api.SessionRef{}, branchUnresolved()
	}
	return ref, nil
}

func (manager *Manager) readLegacyBranches() (branchStore, error) {
	data, err := privatefile.Read(manager.branchFile(), 8<<20)
	store := branchStore{Nodes: make(map[string]*branchClaims)}
	if errors.Is(err, os.ErrNotExist) {
		// Old hosts created this file lazily on the first branch mutation.
		return store, nil
	}
	if err != nil {
		return branchStore{}, err
	}
	var old struct {
		Completed map[string]tmux.ServerIdentity `json:"completed,omitempty"`
		Restored  map[string]api.SessionRef      `json:"restored,omitempty"`
		Nodes     map[string]*struct {
			Canceled []string          `json:"canceled,omitempty"`
			Promoted bool              `json:"promoted,omitempty"`
			Children []api.SessionRef  `json:"children,omitempty"`
			Pending  map[string]string `json:"pending,omitempty"`
			Fence    *closeFence       `json:"fence,omitempty"`
		} `json:"nodes"`
	}
	if strictjson.Decode(data, &old) != nil || old.Nodes == nil {
		return branchStore{}, branchUnresolved()
	}
	local := manager.recovery.machine.String()
	store.Completed, store.Restored = old.Completed, old.Restored
	for token, server := range old.Completed {
		ref, err := cutoverRef(local, token)
		_, serverErr := tmux.ParseServerIdentity(server.Epoch, server.PID, server.StartTime)
		if err != nil || ref.TmuxID != "$0" || server.Epoch == "" || serverErr != nil {
			return branchStore{}, branchUnresolved()
		}
	}
	for token, current := range old.Restored {
		if _, err := cutoverRef(local, token); err != nil || current.Machine != local || !ValidSessionRef(current) {
			return branchStore{}, branchUnresolved()
		}
		store.claims(current.IdentityToken)
	}
	for token, n := range old.Nodes {
		parent, err := cutoverRef(local, token)
		if err != nil || n == nil {
			return branchStore{}, branchUnresolved()
		}
		claims := store.claims(token)
		claims.Canceled, claims.Fence = n.Canceled, n.Fence
		for _, id := range n.Canceled {
			if !ValidBranchID(id) {
				return branchStore{}, branchUnresolved()
			}
		}
		if n.Promoted {
			rel := manager.cutoverRelationship(token, sessionFamily{}, true)
			claims.Relationship = &rel
		}
		for _, child := range n.Children {
			if !ValidSessionRef(child) {
				return branchStore{}, branchUnresolved()
			}
			claims.Children = append(claims.Children, api.BranchRegistration{Child: child, Revision: api.BaseParentRevision})
			if child.Machine == local {
				store.claims(child.IdentityToken)
			}
		}
		if n.Fence != nil {
			if !ValidBranchID(n.Fence.ID) || n.Fence.Mode != "interrupt" && n.Fence.Mode != "terminal" {
				return branchStore{}, branchUnresolved()
			}
			claims.Fence.PreCut = true
		}
		if len(n.Pending) > 0 {
			claims.Reservations = make(map[string]api.BranchReservation, len(n.Pending))
			for id, childMachine := range n.Pending {
				reservation := api.BranchReservation{ID: id, Parent: parent, Machine: childMachine, Disposition: api.BranchReserved, BirthRevision: api.BaseParentRevision}
				if !ValidBranchReservation(reservation) {
					return branchStore{}, branchUnresolved()
				}
				claims.Reservations[id] = reservation
			}
		}
	}
	return store, nil
}

// StartRecovery owns the writer lock. Keep the staged decisions until the
// marker is durable: a guarded option change may land without a reply, and
// stripping the only promoted bit would otherwise make a rerun invent a root.
func (manager *Manager) initializeBranches(ctx context.Context) error {
	path := manager.branchFile()
	stage := path + ".cutover"
	marker, err := privatefile.Read(manager.branchFormatFile(), 2)
	if err == nil {
		if string(marker) != "2\n" {
			return branchUnresolved()
		}
		if _, err := readBranchStore(path); err != nil {
			return err
		}
		// A crash just after publishing may have left the completed stage.
		if _, err := os.Stat(stage); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return privatefile.Remove(stage)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	store, err := readBranchStore(stage)
	first := errors.Is(err, os.ErrNotExist)
	if first {
		store, err = manager.readLegacyBranches()
	}
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, RecoveryTimeout)
	defer cancel()
	recipe := manager.recovery.recipe
	if recipe != nil && recipe.Attempted {
		return branchUnresolved()
	}
	server, present, err := manager.tmux.InspectServer(ctx)
	if err != nil {
		return err
	}
	if recipe != nil {
		gone, failure := sourceGone(recipe.Source)
		if failure != nil || !gone && (!present || server.Identity != recipe.Source.Server) {
			return branchUnresolved()
		}
	}
	var live tmux.InventoryCapture
	if present {
		identity, err := manager.admitServer(ctx, server, true)
		if err != nil {
			return err
		}
		live, err = manager.tmux.ReadInventory(ctx, identity)
		if err != nil {
			return err
		}
	}
	// The admitted recipe can name a different server with the same $N.
	// Carry its own birth metadata into restore. Exact live membership takes
	// precedence over a stale recipe for the same lifetime.
	observed := make(map[string]cutoverMembership)
	var converted checkpoint
	recipeChanged := false
	if recipe != nil {
		converted = *recipe
		converted.Sessions = append([]tmux.WorkspaceSession(nil), recipe.Sessions...)
		for i, session := range recipe.Sessions {
			token := recipe.Source.Server.SessionToken(session.Key)
			family, promoted, err := decodeLegacyFamily(session.Family)
			if err != nil {
				return err
			}
			observed[token] = cutoverMembership{relation: manager.cutoverRelationship(token, family, promoted), admission: family.Admission}
			canonical := encodeFamily(family)
			converted.Sessions[i].Family = canonical
			recipeChanged = recipeChanged || canonical != session.Family
		}
	}
	type rewrite struct{ id, expected, value string }
	var rewrites []rewrite
	for _, row := range live.Rows {
		token := live.Server.SessionToken(row.ID)
		family, promoted, err := decodeLegacyFamily(row.LocalSession.Family)
		if err != nil {
			return err
		}
		rel := manager.cutoverRelationship(token, family, promoted)
		saved, inRecipe := observed[token]
		observed[token] = cutoverMembership{relation: rel, admission: family.Admission, supersedes: inRecipe && !saved.relation.Equal(rel)}
		if value := encodeFamily(family); value != row.LocalSession.Family {
			rewrites = append(rewrites, rewrite{row.ID, row.Format.Family, value})
		}
	}
	if first {
		store.planCutover(observed, manager.recovery.machine.String(), live.Server, recipe)
		if err := saveBranchStore(stage, store); err != nil {
			return err
		}
	} else if err := privatefile.Sync(stage); err != nil {
		// A previous attempt could have lost the stage's directory-sync reply.
		return err
	}
	for _, r := range rewrites {
		applied, err := manager.tmux.SetSessionFamily(ctx, r.id, live.Server, r.expected, r.value)
		if err != nil {
			return err
		}
		if !applied {
			return branchChanged()
		}
	}
	if recipeChanged {
		if failure := manager.writeCheckpoint(converted); failure != nil {
			return branchUnresolved()
		}
		manager.recovery.recipe = &converted
	}
	if err := saveBranchStore(path, store); err != nil {
		return err
	}
	if err := privatefile.WriteFile(manager.branchFormatFile(), []byte("2\n")); err != nil {
		return err
	}
	return privatefile.Remove(stage)
}

type cutoverMembership struct {
	relation   api.Relationship
	admission  string
	supersedes bool // an exact live root can supersede a saved edge, too
}

// Freeze decisions from the original source lifetimes before erasing any
// legacy bits. A retry can then finish from a partially rewritten workspace.
func (store branchStore) planCutover(observed map[string]cutoverMembership, local string, live tmux.ServerIdentity, recipe *checkpoint) {
	for token, evidence := range observed {
		rel := evidence.relation
		if !evidence.supersedes && rel.Parent == nil && rel.Revision == api.BaseParentRevision {
			continue
		}
		claims := store.claims(token)
		if claims.Relationship == nil {
			claims.Relationship = &rel
		}
	}
	for token, node := range store.Nodes {
		_, mapped := store.Restored[token]
		if _, proven := observed[token]; proven || mapped || node.Relationship != nil {
			continue
		}
		// On the exact running server (or its proven restore), a missing
		// row outside its checkpoint is already provably gone.
		sourceKey := token[:strings.LastIndexByte(token, '.')+1] + "0"
		provenGone := live.Epoch != "" && (recipe == nil || recipe.Source.Server == live) &&
			(sourceKey == live.SessionToken("$0") || store.Completed[sourceKey] == live)
		if !provenGone {
			node.Unresolved = true
		}
	}

	// A local child proves a missing parent-side admission is inconsistent.
	// Keep the parent closed to effects until its registrations are proved.
	for token, node := range store.Nodes {
		rel := node.Relationship
		if _, former := store.Restored[token]; former || rel == nil || rel.Parent == nil || rel.Parent.Machine != local {
			continue
		}
		parent := store.claims(store.current(*rel.Parent).IdentityToken)
		// Creation may have reached tmux just before the old client lost its
		// completion. The exact pending admission still owns this barrier.
		pending, ok := parent.Reservations[observed[token].admission]
		if ok && pending.Machine == local && pending.BirthRevision == api.BaseParentRevision {
			continue
		}
		if !slices.ContainsFunc(parent.Children, func(edge api.BranchRegistration) bool {
			return edge.Revision == rel.Revision && edge.Child.Machine == local && store.current(edge.Child).IdentityToken == token
		}) {
			parent.Unresolved = true
		}
	}
}
