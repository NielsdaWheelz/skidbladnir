package sessionui

import (
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type composerVersion struct {
	local, observed, pending, delivery string
	localRev, seenRev, waiting         int64
}

func (p *passageView) composerVersion() composerVersion {
	version := composerVersion{local: p.local.ID, localRev: p.local.Revision, delivery: p.local.DeliveryID, waiting: p.local.WaitRevision}
	if editor := p.latest.Editor; editor != nil {
		version.observed, version.seenRev, version.pending = editor.ID, editor.Revision, editor.Pending
	}
	return version
}

// A prepared addition belongs to one observed writer and one unchanged
// composer, not whichever draft occupies the reader when the reply arrives.
type composerPin struct {
	target                   api.ReviewTarget
	epoch, root, environment string
	owner                    *[]api.ReviewSegment
	draft                    []api.ReviewSegment
	caret                    int
	version                  composerVersion
}

func (p *passageView) pinComposer() composerPin {
	draft, caret := p.editorText()
	return composerPin{target: *p.latest.Target, epoch: p.latest.Epoch,
		root: p.latest.WorkspaceCWD, environment: p.latest.EnvironmentID,
		owner: draft, draft: slices.Clone(*draft), caret: *caret, version: p.composerVersion()}
}

func (pin composerPin) current(p *passageView) bool {
	if !p.visible() || p.localUnavailable || p.child != nil || !p.workScope(pin.target, pin.epoch) ||
		p.latest.WorkspaceCWD != pin.root || p.latest.EnvironmentID != pin.environment || p.composerVersion() != pin.version {
		return false
	}
	draft, caret := p.editorText()
	return draft == pin.owner && *caret == pin.caret && slices.EqualFunc(*draft, pin.draft, textedit.SameSegment)
}
