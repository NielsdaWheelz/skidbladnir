package sessionui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

type passageChildProfile struct {
	Machine string      `json:"machine"`
	Host    string      `json:"host"`
	Profile api.Profile `json:"profile"`
}

func (p passageChildProfile) same(other passageChildProfile) bool {
	return p.Machine == other.Machine && p.Profile.Key == other.Profile.Key && p.Profile.Provider == other.Profile.Provider && p.Profile.AccountScope == other.Profile.AccountScope
}

type passageChildDraft struct {
	AsideID          string                     `json:"asideId"`
	ActionID         string                     `json:"actionId"`
	Segments         []api.ReviewSegment        `json:"segments"`
	Caret            int                        `json:"caret"`
	Profile          passageChildProfile        `json:"profile"`
	Model            string                     `json:"model"`
	CWD              string                     `json:"cwd"`
	Include          bool                       `json:"include"`
	Start            *api.ReviewSource          `json:"start,omitempty"`
	Manifest         *api.ReviewContextManifest `json:"manifest,omitempty"`
	Confirmed        bool                       `json:"confirmed,omitempty"`
	RetryDestination *api.ReviewAsideSetup      `json:"retryDestination,omitempty"`
	Trust            *workspaceApproval         `json:"trust,omitempty"`
}

const (
	childMachine = iota
	childLaunch
	childModel
	childDirectory
	childInclude
	childQuestion
	childOpen
)

type passageChild struct {
	modelNotice string
	modelRead   int
	resumeReady bool
	knownChild  bool
	trustOffset int
	*passageChildDraft
	modelInput     field
	directoryInput field
	profiles       []passageChildProfile
	models         []string
	field          int
	page           api.ReviewContextPage
	pageText       string
	previewTop     int
	preview        bool
	pending        bool
}

type passageChildResponse struct {
	modelRead    int
	view         *passageView
	child        *passageChild
	profiles     []passageChildProfile
	models       []string
	modelProfile passageChildProfile
	manifest     *api.ReviewContextManifest
	page         *api.ReviewContextPage
	pageText     string
	turn         *api.ReviewAsideTurn
	observed     bool
	trust        *workspaceApproval
	trustProblem string
	err          error
}

type passageOpened struct {
	from         *passageView
	forkID       string
	forkNotSent  bool
	err          error
	conversation *api.ReviewConversation
	live         *api.LiveTarget
	profile      string
	ref          fleetclient.Reference
	name         string
	cwd          string
}

func (p *passageView) ask() tea.Cmd {
	if p.local.Child == nil {
		if p.local.LastChild != nil {
			p.local.Child, p.local.LastChild = p.local.LastChild, nil
			p.persist()
		} else {
			p.local.Child = &passageChildDraft{AsideID: newUUID(), CWD: p.cwd}
		}
	}
	if p.child == nil {
		p.child = &passageChild{passageChildDraft: p.local.Child, field: childQuestion}
	}
	child := p.child
	p.focus = passageEditor
	if child.Confirmed {
		return p.inspectChild()
	}
	if child.Manifest != nil {
		return p.childPage(0)
	}
	if len(child.profiles) != 0 {
		return nil
	}
	client, ctx := p.client, p.ctx
	return func() tea.Msg {
		inventory := client.Execute(ctx, fleetclient.Request{Operation: "list"})
		var profiles []passageChildProfile
		if inventory.OK {
			for _, peer := range inventory.Value.(fleetclient.Inventory).Peers {
				for _, profile := range peer.Profiles {
					if peer.OK && profile.Supports(api.LaunchManaged) && profile.AccountScope != "" {
						profiles = append(profiles, passageChildProfile{peer.Machine, peer.Label, profile})
					}
				}
			}
		}
		return passageChildResponse{view: p, child: child, profiles: profiles}
	}
}

func (p *passageView) childRange(child *passageChild) *api.ReviewContextRange {
	if p.latest.Target == nil || !child.Include {
		return nil
	}
	target := *p.latest.Target
	var items []api.ReviewSource
	seen := make(map[api.ReviewSource]bool)
	for _, segment := range child.Segments {
		if segment.Citation == nil {
			continue
		}
		for _, part := range segment.Citation.Parts {
			source := part.Source
			if source.Kind == "item" && source.Thread == target.Thread && source.Account == target.Account &&
				source.Cutoff != "" && !seen[source] {
				items = append(items, source)
				seen[source] = true
			}
		}
	}
	if len(items) == 0 {
		return nil
	}
	return &api.ReviewContextRange{Target: target, Start: child.Start, Candidates: items}
}

func (p *passageView) submitChild() tea.Cmd {
	child := p.child
	if child == nil || child.pending {
		return nil
	}
	if child.Confirmed && (!child.resumeReady || child.Manifest == nil) {
		return p.inspectChild()
	}
	if child.Profile.Machine == "" || len(child.Segments) == 0 || child.CWD == "" {
		p.fail("choose a profile and enter a question")
		return nil
	}
	if _, err := review.RenderSegments(child.Segments); err != nil {
		p.fail("edit the question before opening")
		return nil
	}
	cp := child.Profile
	destination := api.ReviewAsideSetup{Machine: cp.Machine, Profile: cp.Profile.Key, Provider: cp.Profile.Provider, Account: cp.Profile.AccountScope,
		CWD: child.CWD, Supervisor: p.ref.SessionRef(), Model: child.Model}
	if child.Manifest != nil {
		destination.Placement = child.Manifest.Destination.Placement
	}
	if child.RetryDestination != nil && *child.RetryDestination != destination && child.Manifest == nil {
		child.AsideID, child.RetryDestination, child.Trust = newUUID(), nil, nil
	}
	reusingChild := child.knownChild || child.RetryDestination != nil && *child.RetryDestination == destination
	if cp.Profile.Provider == "Claude" && !reusingChild {
		if child.Trust == nil {
			return p.readChildTrust(child, false)
		}
		if !child.Trust.ready() || !child.Trust.matches(destination.Profile, destination.Account, child.CWD, child.AsideID) {
			return nil
		}
		destination.CWD = child.Trust.Target.CWD
		if child.Manifest != nil && child.Manifest.Destination != destination {
			p.fail("preview destination changed · prepare the question again")
			return nil
		}
	}
	if child.Manifest != nil {
		p.askPreparedChild(child)
		return nil
	}
	selectedRange := p.childRange(child)
	if child.Include && selectedRange == nil {
		p.fail("choose a finished reply for history")
		return nil
	}
	if p.live == nil {
		p.fail("conversation changed · reopen before preparing a child")
		return nil
	}
	parent, aside := *p.live, child.AsideID
	request := api.ReviewContextPrepare{Source: p.ref.SessionRef(), Range: selectedRange, Question: slices.Clone(child.Segments),
		Destination: destination}
	child.ActionID = newUUID()
	if !p.persist() {
		return nil
	}
	child.pending = true
	action := child.ActionID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(p.ctx, 40*time.Second)
		defer cancel()
		caps, err := p.client.HostIdentity(ctx, request.Destination.Machine)
		if err != nil {
			return passageChildResponse{view: p, child: child, err: err}
		}
		key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: aside}
		request.Destination.Placement, err = p.client.ChildAdmission(ctx, parent, caps, key, api.WorkflowID("review aside admission", key.String()))
		if err != nil {
			return passageChildResponse{view: p, child: child, err: err}
		}
		manifest, err := p.client.PrepareAsideContext(ctx, request, action)
		if err != nil {
			return passageChildResponse{view: p, child: child, err: err}
		}
		page, text, err := p.contextPreviewPage(ctx, manifest, 0)
		return passageChildResponse{view: p, child: child, manifest: &manifest, page: &page, pageText: text, err: err}
	}
}

func (p *passageView) askPreparedChild(child *passageChild) {
	manifest := child.Manifest
	if manifest == nil {
		return
	}
	verb := "ask"
	if child.Confirmed {
		verb = "resume"
	}
	q := &question{verb: verb}
	q.check = func(*model) barFacts {
		setup := manifest.Destination
		placement := setup.Placement
		bound, managed := api.ManagedBinding{}, false
		if p.live != nil {
			bound, managed = p.live.Binding.(api.ManagedBinding)
		}
		peer := p.browser.createWorld().peer(setup.Machine)
		if p.child != child || p.local.Child != child.passageChildDraft || child.pending || child.Manifest != manifest ||
			!review.ValidContextManifest(*manifest) || placement.Launch.ID != child.AsideID || manifest.ActionID != child.ActionID ||
			!managed || *p.live != placement.Parent || bound.Epoch != p.latest.Epoch || p.latest.Target == nil ||
			!p.workScope(*p.latest.Target, p.latest.Epoch) || p.ref.SessionRef() != manifest.Source ||
			manifest.Range != nil && manifest.Range.Target != *p.latest.Target ||
			peer == nil || !peer.OK || peer.LifecycleAuthority == nil ||
			peer.LifecycleAuthority.Enrollment != placement.DestinationEnrollment ||
			peer.LifecycleAuthority.StoreIncarnation != placement.Launch.Incarnation ||
			!slices.ContainsFunc(peer.Profiles, func(profile api.Profile) bool {
				return profile.Key == setup.Profile && profile.Provider == setup.Provider &&
					profile.AccountScope == setup.Account && profile.Supports(api.LaunchManaged)
			}) {
			return barFacts{ended: statusFailure{"child destination or parent changed · prepare the question again"}}
		}
		if child.Confirmed && !child.resumeReady || !child.Confirmed && (!child.preview || !reflect.DeepEqual(child.page.Manifest, *manifest)) {
			return barFacts{ended: statusFailure{"review the exact child preview first"}}
		}
		return barFacts{subject: identity.Configured(setup.Provider, child.Profile.Profile.Label).Mark() + " on " + peer.Label + " · " + defaultLabel(setup.Model, "profile default"),
			grant:    manifest.ActionID + "/" + manifest.SHA256,
			evidence: []string{fmt.Sprintf("%s · %d bytes · account %s", setup.CWD, manifest.Length, shortID(setup.Account))}}
	}
	q.perform = func(*model) tea.Cmd {
		confirmed := child.Confirmed
		child.pending, child.Confirmed = true, true
		if !p.persist() {
			child.pending, child.Confirmed = false, confirmed
			return nil
		}
		child.resumeReady = false
		ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
		sealed, id := *manifest, child.AsideID
		return func() tea.Msg {
			defer cancel()
			turn, err := p.client.OpenPreparedAside(ctx, sealed, id)
			return passageChildResponse{view: p, child: child, turn: &turn, err: err}
		}
	}
	p.askInBar(q)
}

func (p *passageView) readChildTrust(child *passageChild, grant bool) tea.Cmd {
	cp := child.Profile
	host, err := machine.Parse(cp.Machine)
	if err != nil || !api.ValidSHA256(cp.Profile.AccountScope) {
		p.fail("the selected Claude account could not be verified")
		return nil
	}
	if !api.ValidUUID(child.AsideID) {
		p.fail("invalid child launch id")
		return nil
	}
	client, ctx, cwd, launchID := p.client, p.ctx, child.CWD, child.AsideID
	if child.Trust == nil {
		child.pending = true
		return func() tea.Msg {
			trust, problem := inspectWorkspace(ctx, client.Execute, host, cp.Profile.Key, cp.Profile.AccountScope, cwd, launchID, false, false)
			return passageChildResponse{view: p, child: child, trust: trust, trustProblem: problem}
		}
	}
	approval := *child.Trust
	if !approval.matches(cp.Profile.Key, cp.Profile.AccountScope, cwd, launchID) ||
		!api.ValidUUID(approval.ID) || grant && approval.State != "needs_approval" || !grant && approval.State != "unknown" {
		p.fail("the workspace decision no longer matches this question")
		return nil
	}
	child.Trust.State = "unknown"
	if !p.persist() {
		child.Trust.State = approval.State
		return nil
	}
	child.pending = true
	return func() tea.Msg {
		outcome := approval.observe(ctx, client.Execute, host, grant)
		return passageChildResponse{view: p, child: child, trust: &outcome}
	}
}

func (p *passageView) inspectChild() tea.Cmd {
	child := p.child
	if child.pending || child.Manifest == nil {
		return nil
	}
	child.pending = true
	manifest, id := *child.Manifest, child.AsideID
	return func() tea.Msg {
		turn, err := p.client.ReadAside(p.ctx, manifest.Source.Machine, manifest.Source.Handle(), id, manifest.ActionID)
		return passageChildResponse{view: p, child: child, turn: &turn, observed: true, err: err}
	}
}

func (p *passageView) handleChild(response passageChildResponse) tea.Cmd {
	if response.view != p || p.child != response.child {
		return nil
	}
	child := p.child
	if response.modelProfile.Machine != "" {
		if response.modelRead == child.modelRead && response.modelProfile.same(child.Profile) {
			child.models, child.modelNotice = response.models, ""
			if response.err != nil {
				child.modelNotice = reviewError(response.err)
			}
		}
		return nil
	}
	child.pending = false
	if response.trustProblem != "" {
		p.fail(response.trustProblem)
		return nil
	}
	if response.trust != nil {
		trust := response.trust
		var canceled *api.ReviewContextManifest
		previous := *child.passageChildDraft
		preview := child.preview
		if child.Manifest != nil && child.Manifest.Destination.CWD != trust.Target.CWD {
			if child.Confirmed {
				p.fail("the original child destination is no longer canonical")
				return nil
			}
			canceled = child.Manifest
			child.Manifest, child.ActionID, child.preview = nil, "", false
		}
		child.Trust = trust
		if !p.persist() {
			*child.passageChildDraft, child.preview = previous, preview
			return nil
		}

		if canceled != nil {
			return func() tea.Msg {
				_ = p.client.CancelAsideContext(p.ctx, *canceled)
				return nil
			}
		}
		return nil
	}
	if response.err != nil {
		p.fail(reviewError(response.err))
		var failure *fleetclient.Failure
		if errors.As(response.err, &failure) && (failure.Code == "ReviewContextRestart" ||
			response.observed && failure.Code == "ReviewNotFound" && response.turn != nil && response.turn.ActionID == "") {
			child.resumeReady = true
			p.fail("question not dispatched · enter to resume")
		} else if child.Confirmed {
			p.fail("child delivery unknown · enter to inspect")
		}
		return nil
	}
	if response.profiles != nil {
		child.profiles = response.profiles
		if child.Profile.Machine == "" {
			i := slices.IndexFunc(child.profiles, func(candidate passageChildProfile) bool {
				return candidate.Machine == p.ref.Machine && candidate.Profile.Key == p.profile
			})
			if i < 0 {
				p.fail("choose the account for this question")
				return nil
			}
			child.Profile = child.profiles[i]
			child.Model = p.latest.Model
			p.persist()
			return p.readChildModels(child)
		}
	}
	if response.manifest != nil {
		child.Manifest, child.preview = response.manifest, true
		p.persist()
	}
	if response.page != nil {
		child.page, child.pageText, child.previewTop = *response.page, response.pageText, 0
		child.preview = true
	}
	turn := response.turn
	if turn == nil {
		return nil
	}
	capacity := turn.Result != nil && turn.Result.Reason == "capacity_refused"
	launchRefused := turn.LaunchReceipt != nil && turn.LaunchReceipt.State == "refused"
	inputRefused := turn.Receipt != nil && turn.Receipt.State == "refused"
	if capacity || launchRefused || inputRefused {
		switch {
		case capacity:
			p.fail("model refused the length · shorten the question to open a fresh child")
		case launchRefused:
			p.fail("child launch refused · " + turn.LaunchReceipt.Reason)
		default:
			p.fail("child opened · question not sent · " + turn.Receipt.Reason)
		}
		if !capacity && !launchRefused && turn.Child != nil && child.Manifest != nil {
			child.RetryDestination = &child.Manifest.Destination
			child.CWD = child.RetryDestination.CWD
		} else {
			child.AsideID, child.RetryDestination = newUUID(), nil
		}
		child.Confirmed, child.preview, child.resumeReady, child.knownChild = false, false, false, false
		child.Trust = nil
		child.ActionID, child.Manifest = "", nil
		child.field = childQuestion
		p.persist()
		return nil
	}
	if turn.Receipt == nil && turn.Child != nil && turn.LaunchReceipt != nil && turn.LaunchReceipt.State == "created" {
		child.resumeReady, child.knownChild = true, true
		p.fail("child opened · question not sent · enter to resume")
		return nil
	}
	if turn.Child == nil || turn.LaunchReceipt == nil || child.Manifest == nil {
		p.fail("child opening pending · enter to inspect")
		return nil
	}
	destination := child.Manifest.Destination
	ref := fleetclient.ReferenceFromTarget(destination.Machine, *turn.Child)
	name := identity.Configured(destination.Provider, child.Profile.Profile.Label).Words()
	if turn.Result == nil {
		p.local.LastChild = child.passageChildDraft
	}
	p.local.Child, p.child = nil, nil
	p.persist()
	return func() tea.Msg {
		return passageOpened{from: p, profile: destination.Profile, ref: ref, name: name, cwd: destination.CWD}
	}
}

func (p *passageView) childPage(direction int) tea.Cmd {
	child := p.child
	if child == nil || child.Manifest == nil || child.pending {
		return nil
	}
	manifest := *child.Manifest
	offset := child.page.Offset + direction*api.ReviewPageSize
	if offset < 0 || offset >= manifest.Length {
		return nil
	}
	child.pending = true
	return func() tea.Msg {
		page, text, err := p.contextPreviewPage(p.ctx, manifest, offset)
		return passageChildResponse{view: p, child: child, page: &page, pageText: text, err: err}
	}
}

func (c *passageChild) editable() bool {
	return !c.busy() && !c.preview && !c.Confirmed && c.Trust == nil
}

func (c *passageChild) textField(index int) (*string, *field) {
	value, f := &c.Model, &c.modelInput
	if index == childDirectory {
		value, f = &c.CWD, &c.directoryInput
	} else if index != childModel {
		return nil, nil
	}
	if f.text() != *value {
		*f = newField(*value, textedit.Line, nil)
	}
	f.accept = func(text string) bool { return !strings.ContainsRune(text, 0) }
	return value, f
}

func (p *passageView) editChildText(edit func(*field) fieldInput) (*field, fieldInput) {
	c := p.child
	if c == nil || !c.editable() {
		return nil, fieldInput{}
	}
	value, f := c.textField(c.field)
	if f == nil {
		return nil, fieldInput{}
	}
	before, manifest := *f, c.Manifest
	input := edit(f)
	if input.changed {
		previous := *value
		*value, c.Manifest = f.text(), nil
		if !p.persist() {
			*value, *f, c.Manifest = previous, before, manifest
			return f, fieldInput{handled: true}
		}
	}
	return f, input
}

func (p *passageView) childKey(k tea.KeyPressMsg) (bool, tea.Cmd) {
	child := p.child
	if child.busy() {
		return k.String() != "ctrl+]", nil
	}
	if trust := child.Trust; trust != nil && (!trust.ready() || !child.preview) {
		switch k.String() {
		case "y":
			if trust.State == "needs_approval" {
				return true, p.readChildTrust(child, true)
			}
		case "enter":
			switch {
			case trust.State == "unknown":
				return true, p.readChildTrust(child, false)
			case trust.ready():
				return true, p.submitChild()
			}
		case "up":
			child.trustOffset = max(0, child.trustOffset-1)
		case "down":
			child.trustOffset++
		case "esc":
			if trust.State == "unknown" {
				return false, nil
			}
			child.Trust, child.trustOffset = nil, 0
			p.persist()
		}
		return true, nil
	}
	if child.preview {
		switch k.String() {
		case "enter":
			return true, p.submitChild()
		case "up":
			child.previewTop = max(0, child.previewTop-1)
			return true, nil
		case "down":
			child.previewTop++
			return true, nil
		case "pgup":
			child.previewTop = max(0, child.previewTop-max(1, p.height-10))
			return true, nil
		case "pgdown":
			child.previewTop += max(1, p.height-10)
			return true, nil
		case "left":
			return true, p.childPage(-1)
		case "right":
			return true, p.childPage(1)
		case "esc":
			if child.Confirmed {
				return true, nil
			}
			manifest := child.Manifest
			child.Manifest, child.preview, child.Trust = nil, false, nil
			p.persist()
			return true, func() tea.Msg {
				if manifest != nil {
					_ = p.client.CancelAsideContext(p.ctx, *manifest)
				}
				return nil
			}
		default:
			return true, nil
		}
	}
	if child.Confirmed {
		switch k.String() {
		case "enter":
			return true, p.submitChild()
		case "esc":
			return false, nil
		default:
			return true, nil
		}
	}
	if f, input := p.editChildText(func(f *field) fieldInput { return f.key(tea.Key(k)) }); f != nil && input.handled {
		return true, p.browser.fieldEffect(f, input)
	}
	switch k.String() {
	case "tab", "shift+tab":
		delta := 1
		if k.String() == "shift+tab" {
			delta = -1
		}
		p.browser.selectField(nil)
		child.field = (child.field + childOpen + 1 + delta) % (childOpen + 1)
		return true, nil
	case "enter":
		if child.field >= childQuestion {
			path, _, problem := parseDirectoryDraft(child.CWD)
			if problem != "" || !filepath.IsAbs(path) {
				child.field = childDirectory
				p.fail("enter an absolute directory on the destination machine")
				return true, nil
			}
			return true, p.submitChild()
		}
		p.browser.selectField(nil)
		child.field++
		return true, nil
	case "esc":
		return false, nil
	}
	if child.field >= childQuestion {
		return child.field == childOpen, nil
	}
	direction := 0
	switch k.String() {
	case "up":
		direction = -1
	case "down":
		direction = 1
	}
	switch child.field {
	case childMachine, childLaunch:
		if direction == 0 || len(child.profiles) == 0 {
			return true, nil
		}
		previous := child.Profile
		if child.field == childMachine {
			var machines []string
			for _, profile := range child.profiles {
				if !slices.Contains(machines, profile.Machine) {
					machines = append(machines, profile.Machine)
				}
			}
			next := cycleChoice(machines, previous.Machine, direction)
			if next != previous.Machine {
				index := slices.IndexFunc(child.profiles, func(profile passageChildProfile) bool { return profile.Machine == next })
				child.Profile = child.profiles[index]
				child.CWD = ""
			}
		} else {
			var choices []passageChildProfile
			for _, profile := range child.profiles {
				if profile.Machine == previous.Machine {
					choices = append(choices, profile)
				}
			}
			if len(choices) > 0 {
				i := slices.IndexFunc(choices, previous.same)
				if i < 0 && direction < 0 {
					i = 0
				}
				child.Profile = choices[(i+len(choices)+direction)%len(choices)]
			}
		}
		if !child.Profile.same(previous) {
			child.Manifest, child.Model, child.models = nil, "", nil
			p.persist()
			return true, p.readChildModels(child)
		}
	case childModel:
		if direction != 0 && len(child.models) != 0 {
			value := cycleChoice(append([]string{""}, child.models...), child.Model, direction)
			p.editChildText(func(f *field) fieldInput { return fieldInput{changed: f.replace(value)} })
		}
	case childInclude:
		if k.String() == " " || k.String() == "space" {
			child.Include = p.latest.Target != nil && !child.Include
		} else if direction != 0 {
			p.shiftContextStart(child, direction > 0)
		} else {
			return true, nil
		}
		child.Manifest = nil
		p.persist()
	}
	return true, nil
}

func (p *passageView) shiftContextStart(child *passageChild, forward bool) {
	rng := p.childRange(child)
	if rng == nil {
		return
	}
	var starts []api.ReviewSource
	lastSelected := -1
	for _, block := range p.book.page.Blocks {
		if block.Sealed && block.Source.Kind == "item" && block.StartByte == 0 {
			starts = append(starts, block.Source)
		}
		if slices.Contains(rng.Candidates, block.Source) {
			lastSelected = len(starts)
		}
	}
	if lastSelected >= 0 {
		starts = starts[:lastSelected]
	}
	position := -1
	if child.Start != nil {
		position = slices.Index(starts, *child.Start)
	}
	if forward && position+1 < len(starts) {
		child.Start = new(starts[position+1])
	} else if !forward && position >= 0 {
		child.Start = nil
		if position > 0 {
			child.Start = new(starts[position-1])
		}
	}
}

func (c *passageChild) busy() bool { return c.pending }

func (p *passageView) childLines() []string {
	c := p.child
	profile := identity.Configured(c.Profile.Profile.Provider, c.Profile.Profile.Label)
	if trust := c.Trust; trust != nil && (!trust.ready() || !c.preview) {
		action := "enter previews the question"
		if c.Manifest != nil {
			action = "enter opens the child"
		}
		return trust.lines(c.Profile.Host, profile, action, p.textW, p.height-6, &c.trustOffset)
	}
	return nil
}

func (c *passageChild) previewPage(width int) pageContent {
	manifest := c.Manifest
	context := "excerpts and question"
	if bounds := manifest.Bounds; bounds != nil {
		context = "from " + shortID(bounds.First.Item) + " through reply " + shortID(bounds.Last.Item)
		if bounds.MissingBefore {
			context += " · beginning unavailable"
		}
	}
	first := c.page.Offset + 1
	if len(c.page.Data) == 0 {
		first = 0
	}
	setup := manifest.Destination
	destination := identity.Configured(setup.Provider, c.Profile.Profile.Label)
	return pageContent{
		title: "question preview",
		lead:  line{{text: fmt.Sprintf("%s · %d bytes · %d–%d", context, manifest.Length, first, c.page.Offset+len(c.page.Data))}},
		rows: pageTextRows(slices.Concat(
			[]string{"to " + destination.Mark() + " on " + c.Profile.Host, "account " + shortID(setup.Account) + " · " + defaultLabel(setup.Model, "profile default"),
				"in " + setup.CWD, ""},
			wrapped(c.pageText, width-2))),
	}
}

func (p *passageView) childFormRows() []line {
	c := p.child
	mode := "off"
	if c.Include {
		mode = "on"
		if c.Start != nil {
			mode += " · shorter range"
		}
	}
	var rows []line
	for index, pair := range [...][2]string{
		{"machine", c.Profile.Host},
		{"launch", identity.Configured(c.Profile.Profile.Provider, c.Profile.Profile.Label).Mark()},
		{"model", c.Model},
		{"directory", c.CWD},
		{"include chat through this reply", mode},
		{"question", ""},
		{"preview question", ""},
	} {
		focused := c.field == index
		if value, f := c.textField(index); f != nil {
			prefix := "  " + pair[0] + "  "
			if focused {
				prefix = "› " + pair[0] + "  "
			}
			var focus func() bool
			if c.editable() {
				focus = func() bool { c.field = index; return true }
			}
			rows = appendAnswerRows(rows, f, prefix, p.textW, 1, focused && c.editable(), focus)
			if index == childModel && len(rows) != 0 {
				label := c.modelNotice
				if *value == "" {
					label = strings.TrimSuffix("profile default · "+label, " · ")
				}
				if label != "" {
					row := rows[len(rows)-1]
					rows[len(rows)-1] = append(row, span{text: ansi.Truncate(" "+displaytext.SingleLine(label), max(0, p.textW-row.width()), "…"), role: quietRole})
				}
			}
			continue
		}
		var text string
		switch index {
		case childInclude:
			rows = append(rows, line{{text: displaytext.SingleLine("parent     " + p.name)}})
			text = pair[0] + "  " + pair[1]
		case childQuestion, childOpen:
			text = pair[0]
		default:
			row := sessionFormField(pair[0], pair[1], p.textW-2, focused, true, true)
			text = row[0].text + row[1].text
		}
		if focused && index > childLaunch {
			text = "› " + text
		}
		rows = append(rows, line{{text: displaytext.SingleLine(text)}})
	}
	focus := c.field
	if c.field >= childInclude {
		focus++
	}
	room := max(1, p.height-11)
	start := max(0, focus-room+1)
	rows = rows[start:min(len(rows), start+room)]
	hint := "tab next field"
	switch {
	case c.field == childMachine || c.field == childLaunch || c.field == childModel && len(c.models) != 0:
		hint = "↑↓ choose · " + hint
	case c.field == childInclude:
		hint = "space toggle · ↑↓ range · " + hint
	}
	return append(rows, line{{text: hint, role: quietRole}})
}

func defaultLabel(text, fallback string) string {
	if text != "" {
		return text
	}
	return fallback
}

func (p *passageView) readChildModels(child *passageChild) tea.Cmd {
	child.modelRead++
	child.modelNotice = "reading suggestions…"
	read, profile := child.modelRead, child.Profile
	return func() tea.Msg {
		models, err := p.client.AsideModels(p.ctx, profile.Machine, profile.Profile.Key, profile.Profile.AccountScope)
		return passageChildResponse{view: p, child: child, modelProfile: profile, modelRead: read, models: models, err: err}
	}
}

func (p *passageView) contextPreviewPage(ctx context.Context, manifest api.ReviewContextManifest, offset int) (api.ReviewContextPage, string, error) {
	page, err := p.client.ReadAsideContext(ctx, manifest, offset)
	if err != nil {
		return page, "", err
	}
	data := page.Data
	for len(data) > 0 && !utf8.RuneStart(data[0]) {
		data = data[1:]
	}
	for at := len(data) - 1; at >= 0 && len(data)-at < utf8.UTFMax; at-- {
		if !utf8.RuneStart(data[at]) {
			continue
		}
		if !utf8.FullRune(data[at:]) && offset+len(page.Data) < manifest.Length {
			next, err := p.client.ReadAsideContext(ctx, manifest, offset+len(page.Data))
			if err != nil {
				return page, "", err
			}
			end := 0
			for end < len(next.Data) && !utf8.RuneStart(next.Data[end]) {
				end++
			}
			data = append(slices.Clone(data), next.Data[:end]...)
		}
		break
	}
	return page, string(data), nil
}

func shortID(value string) string { return value[:min(len(value), 8)] }
