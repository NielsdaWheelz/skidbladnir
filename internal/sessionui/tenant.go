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

func (m *model) shown() shownKey {
	if p := m.managed; p != nil {
		key := shownKey{ref: p.ref}
		if p.live != nil {
			key.live = *p.live
		}
		if p.latest.Target != nil {
			key.writer = *p.latest.Target
		}
		return key
	}
	if v := m.rail.visit; v != nil {
		return shownKey{ref: v.ref, native: true, generation: v.generation}
	}
	return shownKey{}
}

type keysOwner uint8

const (
	keysList keysOwner = iota
	keysTenant
	keysNavigation
)

func (m *model) keysOwner() keysOwner {
	if m.nav != nil {
		return keysNavigation
	}
	if m.managed != nil {
		if !m.listKeys {
			return keysTenant
		}
	} else if m.rail.visit != nil && m.rail.state.StageKeys {
		return keysTenant
	}
	return keysList
}

func (m *model) hasStage() bool {
	return m.managed != nil || m.rail.visit != nil && m.rail.state.Live
}

func (m *model) inStage(x, y int) bool {
	left, top, width, height := m.stage()
	return x >= left && x < left+width && y >= top && y < top+height
}
