package sessionui

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// A reference names a session. Its binding names the incarnation whose
// checkout and controls the frame may show.
type shownKey struct {
	ref        fleetclient.Reference
	native     bool
	generation string
	live       api.LiveTarget
	writer     api.ReviewTarget
}

// A window can show a chat, a compositor visit, or the unoccupied table.
type tenant interface{ tenantKey() shownKey }

func (m *model) chat() *passageView {
	p, _ := m.tenant.(*passageView)
	return p
}

func (m *model) nativeVisit() *visit {
	v, _ := m.tenant.(*visit)
	return v
}

func (m *model) shown() shownKey {
	if m.tenant != nil {
		return m.tenant.tenantKey()
	}
	return shownKey{}
}

func (p *passageView) tenantKey() shownKey {
	key := shownKey{ref: p.ref}
	if p.live != nil {
		key.live = *p.live
	}
	if p.latest.Target != nil {
		key.writer = *p.latest.Target
	}
	return key
}

func (v *visit) tenantKey() shownKey {
	key := shownKey{ref: v.ref, native: true, generation: v.generation}
	if v.live != nil {
		key.live = *v.live
	}
	return key
}

type keysOwner uint8

const (
	keysList keysOwner = iota
	keysTenant
	keysNavigation
)

func (m *model) keysOwner() keysOwner {
	if m.tenant == nil {
		return keysList
	}
	if p := m.chat(); p != nil && (p.paneModal() || m.fold.branch != nil && m.fold.branch.reader == p) {
		return keysTenant
	}
	if m.nav != nil {
		return keysNavigation
	}
	switch m.tenant.(type) {
	case *passageView:
		if !m.listKeys {
			return keysTenant
		}
	case *visit:
		if m.rail.state.StageKeys {
			return keysTenant
		}
	}
	return keysList
}

func (m *model) hasStage() bool {
	return m.tenant != nil && (m.chat() != nil || m.rail.state.Live)
}

func (m *model) inStage(x, y int) bool {
	left, top, width, height := m.stage()
	return x >= left && x < left+width && y >= top && y < top+height
}
