package sessionui

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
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
	Files            []passageAttachment        `json:"files,omitempty"`
	Caret            int                        `json:"caret"`
	Profile          passageChildProfile        `json:"profile"`
	Model            string                     `json:"model"`
	CWD              string                     `json:"cwd"`
	Include          bool                       `json:"include"`
	Endpoints        []api.ReviewSource         `json:"endpoints,omitempty"`
	Start            *api.ReviewSource          `json:"start,omitempty"`
	Manifest         *api.ReviewContextManifest `json:"manifest,omitempty"`
	Confirmed        bool                       `json:"confirmed,omitempty"`
	RetryDestination *api.ReviewAsideSetup      `json:"retryDestination,omitempty"`
	Trust            *workspaceApproval         `json:"trust,omitempty"`
	Preparation      *api.ReviewContextPrepare  `json:"preparation,omitempty"`
	TrustHost        api.HostIdentity           `json:"trustHost,omitzero"`
}

type childPhase uint8

const (
	childEditing childPhase = iota
	childPasting
	childReadingTrust
	childPreparing
	childReadingPreview
	childReviewing
	childSending
	childObserving
	childRecovering
	childResuming
	childRestageOffered
)

type passageChild struct {
	*passageChildDraft
	endpoint   childEndpoint
	origin     *passageReturn
	page       api.ReviewContextPage
	pageText   string
	previewTop int
	phase      childPhase
	resume     fleetclient.AsideContinuation
	restage    *fleetclient.AsideStageMissing
}

type passageChildResponse struct {
	view               *passageView
	child              *passageChild
	setup              *childSetup
	choice             childChoiceScope
	modelRead, dirRead uint64
	models, paths      []string
	manifest           *api.ReviewContextManifest
	page               *api.ReviewContextPage
	pageText           string
	turn               *api.ReviewAsideTurn
	continuation       fleetclient.AsideContinuation
	paste              *childFilePaste
	trust              *workspaceApproval
	trustProblem       string
	err                error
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
	endpoint, present := p.currentChildEndpoint()
	if p.local.Child == nil && p.local.LastChild != nil {
		p.local.Child, p.local.LastChild = p.local.LastChild, nil
		p.persist()
	}
	if !present && (p.local.Child == nil || !p.local.Child.Confirmed) {
		p.fail("live parent unavailable for a child question")
		return nil
	}
	if p.local.Child == nil {
		p.local.Child = &passageChildDraft{AsideID: newUUID(), CWD: defaultLabel(p.latest.WorkspaceCWD, p.cwd), Model: p.latest.Model}
		for part := range p.book.selectionParts {
			if part.sealed {
				p.local.Child.Endpoints = append(p.local.Child.Endpoints, part.Source)
			}
		}
		if len(p.local.Child.Endpoints) == 0 && p.focus == passageConversation {
			if block := p.selectedLiveBlock(); block != nil && block.Sealed {
				p.local.Child.Endpoints = []api.ReviewSource{block.Source}
			}
		}
		if peer := p.browser.createWorld().peer(p.ref.Machine); peer != nil {
			for _, choice := range childProfiles(*peer) {
				if choice.Profile.Key == endpoint.writer.Profile && choice.Profile.Provider == endpoint.writer.Foreground.Provider && choice.Profile.AccountScope == endpoint.writer.Account {
					p.local.Child.Profile = choice
					break
				}
			}
		}
	}
	p.child = &passageChild{passageChildDraft: p.local.Child, endpoint: endpoint, origin: p.readerReturn()}
	p.focus = passageEditor
	switch {
	case p.child.Confirmed:
		return p.inspectChild()
	case p.child.Manifest != nil:
		return p.childPage(0)
	}
	return nil
}

func (p *passageView) leaveChild() {
	child := p.child
	p.child = nil
	if child.origin != nil {
		p.restoreReader(child.origin)
	}
}

func (p *passageView) childRange(child *passageChild) *api.ReviewContextRange {
	if p.latest.Target == nil {
		return nil
	}
	target := *p.latest.Target
	var items []api.ReviewSource
	seen := make(map[api.ReviewSource]bool)
	add := func(source api.ReviewSource) {
		if !source.DisplayOnly && !source.ExportOnly && source.Kind == "item" && source.Thread == target.Thread &&
			source.Account == target.Account && strings.EqualFold(source.Provider, target.Foreground.Provider) &&
			source.Cutoff != "" && source.Turn != "" && source.Item != "" && !seen[source] {
			items = append(items, source)
			seen[source] = true
		}
	}
	for _, source := range child.Endpoints {
		add(source)
	}
	for _, segment := range child.Segments {
		if segment.Citation == nil {
			continue
		}
		for _, part := range segment.Citation.Parts {
			add(part.Source)
		}
	}
	if len(items) == 0 {
		return nil
	}
	return &api.ReviewContextRange{Target: target, Candidates: items}
}

func (p *passageView) prepareChild(child *passageChild, choice childDestination) tea.Cmd {
	if _, err := review.RenderSegments(child.Segments); err != nil {
		p.fail("edit the question before preparing it")
		return nil
	}
	parent, ok := p.currentChildEndpoint()
	peer := p.browser.createWorld().peer(p.ref.Machine)
	if !ok || parent != child.endpoint || peer == nil || !peer.OK || peer.LifecycleAuthority == nil ||
		peer.LifecycleAuthority.Enrollment != parent.parent.Address.Enrollment {
		p.fail("parent changed · reopen before preparing a child")
		return nil
	}
	original := *child.passageChildDraft
	child.Profile, child.CWD, child.Model = choice.profile, choice.dir, choice.model
	child.Include, child.Start = choice.history != nil, nil
	if choice.history != nil {
		child.Start = choice.history.Start
	}
	init := api.ReviewAsideSetup{Machine: choice.profile.Machine, Profile: choice.profile.Profile.Key, Provider: choice.profile.Profile.Provider,
		Account: choice.profile.Profile.AccountScope, CWD: choice.dir, Supervisor: p.ref.SessionRef(), Model: choice.model}
	retry := child.RetryDestination
	if retry != nil {
		init.Placement = retry.Placement
		if *retry != init || retry.Placement.Parent != parent.parent || retry.Placement.Launch.Incarnation != choice.host.StoreIncarnation ||
			retry.Placement.DestinationEnrollment != choice.host.Enrollment {
			child.AsideID, child.Trust, child.RetryDestination, init.Placement = newUUID(), nil, nil, api.ChildAdmission{}
		}
	}
	if init.Provider == "Claude" && child.RetryDestination == nil {
		if trust := child.Trust; trust == nil || !trust.matches(init.Profile, init.Account, init.CWD, child.AsideID) ||
			!choice.profile.same(original.Profile) || child.TrustHost != choice.host || trust.State == "refused" {
			child.Trust, child.TrustHost = nil, choice.host
			if !p.persist() {
				*child.passageChildDraft = original
				return nil
			}
			return p.readChildTrust(child, false)
		}
		if !child.Trust.ready() {
			if !p.persist() {
				*child.passageChildDraft = original
				return nil
			}
			return p.openChildTrust(child)
		}
		init.CWD = child.Trust.Target.CWD
	}
	parentHost := peer.LifecycleAuthority.HostIdentity
	key := api.OperationKey{Incarnation: choice.host.StoreIncarnation, ID: child.AsideID}
	init.Placement = api.ChildAdmission{
		ID: api.WorkflowID("review aside admission", key.String()), Parent: parent.parent, ParentIncarnation: parentHost.StoreIncarnation,
		DestinationHost: choice.host.Host, DestinationEnrollment: choice.host.Enrollment, Launch: key,
	}
	request := api.ReviewContextPrepare{SessionProtocol: api.ManagedSessionProtocol, Source: p.ref.SessionRef(), Range: choice.history,
		Question: slices.Clone(child.Segments), Destination: init}
	if len(child.Files) != 0 {
		request.Files = attachmentDescriptors(child.Files)
	}
	if child.Preparation == nil || !reflect.DeepEqual(*child.Preparation, request) {
		child.ActionID = newUUID()
	}
	child.Preparation = &request
	if !p.persist() {
		*child.passageChildDraft = original
		return nil
	}
	child.phase = childPreparing
	action, client := child.ActionID, p.client
	route := fleetclient.AsideRoute{Home: parentHost, Destination: choice.host, HomeRoute: p.client.CurrentRoute(p.ref.Machine), DestinationRoute: choice.route}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(p.ctx, 40*time.Second)
		defer cancel()
		response := passageChildResponse{view: p, child: child}
		manifest, err := client.PrepareAsideContext(ctx, route, request, action)
		if err != nil {
			response.err = err
			return response
		}
		page, text, err := p.contextPreviewPage(ctx, route, manifest, 0)
		response.manifest, response.page, response.pageText, response.err = &manifest, &page, text, err
		return response
	}
}

func (p *passageView) asideRoute(place api.ChildAdmission) (fleetclient.AsideRoute, bool) {
	world := p.browser.createWorld()
	home, dest := world.peer(place.Parent.Address.Host), world.peer(place.DestinationHost)
	if home == nil || dest == nil || !home.OK || !dest.OK || home.LifecycleAuthority == nil || dest.LifecycleAuthority == nil ||
		home.LifecycleAuthority.Enrollment != place.Parent.Address.Enrollment || home.LifecycleAuthority.StoreIncarnation != place.ParentIncarnation ||
		dest.LifecycleAuthority.Enrollment != place.DestinationEnrollment || dest.LifecycleAuthority.StoreIncarnation != place.Launch.Incarnation {
		return fleetclient.AsideRoute{}, false
	}
	return fleetclient.AsideRoute{Home: home.LifecycleAuthority.HostIdentity, Destination: dest.LifecycleAuthority.HostIdentity,
		HomeRoute: p.client.CurrentRoute(home.Machine), DestinationRoute: p.client.CurrentRoute(dest.Machine)}, true
}

func (p *passageView) askPreparedChild(child *passageChild) {
	manifest := child.Manifest
	if manifest == nil {
		return
	}
	route, ok := p.asideRoute(manifest.Destination.Placement)
	if !ok {
		p.fail("child destination or parent route changed · reopen before asking")
		return
	}
	verb, attempt := "ask", fleetclient.AsideInitial
	if child.Confirmed {
		verb, attempt = "resume", child.resume
	}
	restage := child.restage
	if restage != nil {
		verb = "restage and resume"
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
		currentRoute, routeOK := p.asideRoute(setup.Placement)
		if !routeOK || currentRoute != route || p.child != child || p.local.Child != child.passageChildDraft || child.busy() || child.Manifest != manifest ||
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
		switch {
		case restage != nil:
			if !child.Confirmed || child.phase != childRestageOffered || child.restage != restage || !restage.Matches(route, *manifest, child.AsideID) ||
				!slices.Equal(manifest.Files, attachmentDescriptors(child.Files)) {
				return barFacts{ended: statusFailure{"original child files unavailable · receipt kept"}}
			}
		case child.Confirmed:
			if child.phase != childResuming || child.resume != attempt || attempt == fleetclient.AsideObserve {
				return barFacts{ended: statusFailure{"check the original question first"}}
			}
		default:
			if child.phase != childReviewing || !reflect.DeepEqual(child.page.Manifest, *manifest) ||
				!slices.Equal(manifest.Files, attachmentDescriptors(child.Files)) {
				return barFacts{ended: statusFailure{"review the exact child preview first"}}
			}
		}
		proof := fmt.Sprintf("%s · %d bytes · account %s", setup.CWD, manifest.Length, shortID(setup.Account))
		if len(manifest.Files) != 0 {
			proof += fmt.Sprintf(" · %d file", len(manifest.Files))
			if len(manifest.Files) > 1 {
				proof += "s"
			}
		}
		return barFacts{subject: identity.Configured(setup.Provider, child.Profile.Profile.Label).Mark() + " on " + peer.Label + " · " + defaultLabel(setup.Model, "profile default"),
			grant: manifest.ActionID + "/" + manifest.SHA256 + "/" + verb + "/" + strconv.Itoa(int(attempt)), evidence: []string{proof}}
	}
	q.perform = func(*model) tea.Cmd {
		confirmed, phase := child.Confirmed, child.phase
		child.phase, child.Confirmed = childSending, true
		if !p.persist() {
			child.phase, child.Confirmed = phase, confirmed
			return nil
		}
		p.browser.status.begin()
		child.restage = nil
		sealed, id, files := *manifest, child.AsideID, slices.Clone(child.Files)
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
			defer cancel()
			openFile := func(index int) (*fleetclient.ReviewAttachmentFile, error) {
				if index >= len(files) || files[index].Descriptor != sealed.Files[index] || !api.ValidUUID(files[index].CacheID) {
					return nil, errors.New("the original child file is unavailable")
				}
				return fleetclient.OpenReviewAttachment(p.attachmentPath(files[index]), "file")
			}
			var turn api.ReviewAsideTurn
			var err error
			if restage != nil {
				turn, err = p.client.RestagePreparedAside(ctx, restage, openFile)
			} else {
				turn, err = p.client.OpenPreparedAside(ctx, route, sealed, id, attempt, openFile)
			}
			return passageChildResponse{view: p, child: child, turn: &turn, err: err}
		}
	}
	p.askInBar(q)
}

func (p *passageView) openChildTrust(child *passageChild) tea.Cmd {
	approval := child.Trust
	if approval == nil || approval.ready() {
		return nil
	}
	if approval.State == "unknown" {
		return p.readChildTrust(child, false)
	}
	pick := &slot{kind: pickSlot, label: "allow", selected: barOption{key: "no"}}
	q := &question{verb: "trust", slot: pick}
	host := child.TrustHost
	route := p.client.CurrentRoute(host.Host)
	q.check = func(*model) barFacts {
		endpoint, ok := p.currentChildEndpoint()
		peer := p.browser.createWorld().peer(host.Host)
		if !ok || endpoint != child.endpoint || p.child != child || child.busy() || child.Trust != approval ||
			p.client.CurrentRoute(host.Host) != route || approval.State != "needs_approval" || !approval.matches(child.Profile.Profile.Key, child.Profile.Profile.AccountScope, child.CWD, child.AsideID) ||
			peer == nil || !peer.OK || peer.LifecycleAuthority == nil || peer.LifecycleAuthority.HostIdentity != host ||
			!slices.ContainsFunc(childProfiles(*peer), child.Profile.same) {
			return barFacts{ended: statusFailure{"workspace trust scope changed · reopen preview"}}
		}
		f := barFacts{subject: "Claude folder on " + peer.Label, grant: approval.ID,
			options:  []barOption{{key: "no", label: "not yet"}, {key: "yes", label: "approve"}},
			evidence: []string{approval.Target.Root + " · account " + shortID(approval.Target.Account)}}
		if pick.selected.key != "yes" {
			f.why = "choose approve for this exact folder"
		}
		return f
	}
	q.perform = func(*model) tea.Cmd { return p.readChildTrust(child, true) }
	p.askInBar(q)
	return nil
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
	authority, route := child.TrustHost, p.client.CurrentRoute(cp.Machine)
	peer := p.browser.createWorld().peer(cp.Machine)
	if peer == nil || !peer.OK || peer.LifecycleAuthority == nil || peer.LifecycleAuthority.HostIdentity != authority {
		p.fail("workspace trust machine changed · reopen preview")
		return nil
	}
	execute := func(ctx context.Context, request fleetclient.Request) fleetclient.Result {
		return client.WorkspaceTrustAt(ctx, authority, route, request)
	}
	if child.Trust == nil {
		child.phase = childReadingTrust
		return func() tea.Msg {
			trust, problem := inspectWorkspace(ctx, execute, host, cp.Profile.Key, cp.Profile.AccountScope, cwd, launchID, false, false)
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
	child.phase = childReadingTrust
	return func() tea.Msg {
		outcome := approval.observe(ctx, execute, host, grant)
		return passageChildResponse{view: p, child: child, trust: &outcome}
	}
}

func (p *passageView) inspectChild() tea.Cmd {
	child := p.child
	if child.busy() || child.Manifest == nil {
		return nil
	}
	manifest, id := *child.Manifest, child.AsideID
	route, ok := p.asideRoute(manifest.Destination.Placement)
	if !ok {
		p.fail("original child route unavailable")
		return nil
	}
	p.browser.status.begin()
	child.phase = childObserving
	return func() tea.Msg {
		turn, continuation, err := p.client.ObservePreparedAside(p.ctx, route, manifest, id)
		return passageChildResponse{view: p, child: child, turn: &turn, continuation: continuation, err: err}
	}
}

func (p *passageView) handleChild(response passageChildResponse) tea.Cmd {
	if response.paste != nil {
		return p.acceptChildPaste(response)
	}
	if response.view != p || p.child != response.child {
		return nil
	}
	child := p.child
	if setup := response.setup; setup != nil {
		current, _ := setup.choice(p)
		if p.browser.bar == setup.q && current == response.choice {
			if response.modelRead != 0 && response.modelRead == setup.modelRead {
				setup.models = response.models
			}
			if response.dirRead != 0 && response.dirRead == setup.dirRead {
				setup.paths = response.paths
			}
		}
		return nil
	}
	if !child.busy() {
		return nil
	}
	submitted := child.phase == childSending
	switch child.phase {
	case childReadingPreview:
		child.phase = childEditing
		if len(child.page.Data) != 0 {
			child.phase = childReviewing
		}
	case childSending, childObserving:
		child.phase = childRecovering
	default:
		child.phase = childEditing
	}
	if response.trustProblem != "" {
		p.fail(response.trustProblem)
		return nil
	}
	if response.trust != nil {
		trust := response.trust
		var canceled *api.ReviewContextManifest
		previous := *child.passageChildDraft
		phase := child.phase
		if child.Manifest != nil && child.Manifest.Destination.CWD != trust.Target.CWD {
			if child.Confirmed {
				p.fail("the original child destination is no longer canonical")
				return nil
			}
			canceled = child.Manifest
			child.Manifest, child.Preparation, child.ActionID, child.phase = nil, nil, "", childEditing
		}
		child.Trust = trust
		if !p.persist() {
			*child.passageChildDraft, child.phase = previous, phase
			return nil
		}

		if canceled != nil {
			return p.cancelChildPreparation(*canceled)
		}
		if trust.State == "needs_approval" && p.browser.bar == nil && p.visible() {
			return p.openChildTrust(child)
		}
		if trust.ready() {
			p.receipt("folder trust verified · enter to preview")
		}
		return nil
	}
	if response.err != nil {
		if missing, ok := errors.AsType[*fleetclient.AsideStageMissing](response.err); ok && submitted && child.Confirmed && child.Manifest != nil {
			route, current := p.asideRoute(child.Manifest.Destination.Placement)
			if current && missing.Matches(route, *child.Manifest, child.AsideID) {
				if !slices.Equal(child.Manifest.Files, attachmentDescriptors(child.Files)) {
					p.fail("original child files unavailable · receipt kept")
				} else {
					child.phase, child.restage = childRestageOffered, missing
					p.receipt("destination stage missing · enter to review restage")
				}
				return nil
			}
		}
		p.fail(reviewError(response.err))
		if child.Confirmed {
			p.fail("child result unknown · enter to inspect · " + reviewError(response.err))
		}
		return nil
	}
	if response.continuation != fleetclient.AsideObserve && child.Confirmed {
		child.phase, child.resume = childResuming, response.continuation
		p.receipt("original question not dispatched · enter to review resume")
		return nil
	}

	if response.manifest != nil {
		endpoint, ok := p.currentChildEndpoint()
		if !ok || endpoint != child.endpoint || response.manifest.ActionID != child.ActionID ||
			child.Preparation == nil || response.manifest.Destination != child.Preparation.Destination {
			p.fail("child preparation no longer matches this parent or draft")
			return nil
		}
		child.Manifest = response.manifest
		if !p.persist() {
			child.Manifest = nil
			return nil
		}
	}
	if response.page != nil {
		child.page, child.pageText, child.previewTop = *response.page, response.pageText, 0
		child.phase = childReviewing
	}
	turn := response.turn
	if turn == nil {
		return nil
	}
	if turn.AsideID != child.AsideID || turn.ActionID != child.ActionID {
		p.fail("child receipt does not match the original question")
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
		child.Confirmed, child.phase = false, childEditing
		child.Trust = nil
		child.ActionID, child.Manifest, child.Preparation = "", nil, nil
		p.persist()
		return nil
	}
	if turn.Receipt == nil {
		p.fail("original child turn present · enter to inspect")
		return nil
	}

	if turn.Child == nil || turn.LaunchReceipt == nil || child.Manifest == nil {
		p.fail("child opening pending · enter to inspect")
		return nil
	}
	destination := child.Manifest.Destination
	birth := turn.LaunchReceipt
	if birth.AsideID != child.AsideID ||
		birth.Operation != destination.Placement.Launch || birth.Destination == nil || *birth.Destination != destination ||
		birth.State != "created" || birth.Live == nil || !birth.Live.Valid() || birth.Ready == nil || birth.Ready.Address() != *turn.Child ||
		birth.Live.Address.Host != destination.Machine || birth.Live.Address.Enrollment != destination.Placement.DestinationEnrollment {
		p.fail("child opened but its exact writer is not verified · enter to inspect")
		return nil
	}
	binding, managed := birth.Live.Binding.(api.ManagedBinding)
	if !managed || binding.Conversation != birth.Ready.Thread || binding.Epoch != birth.ReadyEpoch ||
		binding.Account.Scope() != destination.Account || birth.Ready.Foreground.Provider != destination.Provider ||
		birth.Ready.Profile != destination.Profile || birth.Ready.Account != destination.Account || birth.Ready.Session.Machine != destination.Machine || birth.EffectiveModel == "" {
		p.fail("child writer does not match the reviewed destination · enter to inspect")
		return nil
	}
	name := identity.Configured(destination.Provider, child.Profile.Profile.Label).Words()
	parent, current := p.currentChildEndpoint()
	if turn.Result == nil || !current || parent != child.endpoint || !p.visible() {
		p.local.LastChild = child.passageChildDraft
	}
	p.local.Child = nil
	if !p.persist() {
		p.local.Child = child.passageChildDraft
		p.local.LastChild = nil
		return nil
	}
	if p.local.LastChild != child.passageChildDraft {
		for _, file := range child.Files {
			p.releaseAttachment(file)
		}
	}
	if !current || parent != child.endpoint || !p.visible() {
		p.child = nil
		return nil
	}
	p.leaveChild()
	return func() tea.Msg {
		return passageOpened{from: p, profile: destination.Profile, live: birth.Live, name: name, cwd: destination.CWD,
			conversation: &api.ReviewConversation{Provider: destination.Provider, Account: destination.Account, Thread: binding.Conversation}}
	}

}

func (p *passageView) childPage(direction int) tea.Cmd {
	child := p.child
	if child == nil || child.Manifest == nil || child.busy() {
		return nil
	}
	manifest := *child.Manifest
	offset := child.page.Offset + direction*api.ReviewPageSize
	if offset < 0 || offset >= manifest.Length {
		return nil
	}
	route, ok := p.asideRoute(manifest.Destination.Placement)
	if !ok {
		p.fail("child preview route changed")
		return nil
	}
	child.phase = childReadingPreview
	return func() tea.Msg {
		page, text, err := p.contextPreviewPage(p.ctx, route, manifest, offset)
		return passageChildResponse{view: p, child: child, page: &page, pageText: text, err: err}
	}
}

func (c *passageChild) editable() bool {
	return c.phase == childEditing && !c.Confirmed
}

func (p *passageView) childKey(k tea.KeyPressMsg) (bool, tea.Cmd) {
	child := p.child
	if child.busy() {
		if k.String() == "esc" {
			p.leaveChild()
		}
		return k.String() != "ctrl+]", nil
	}
	if child.phase == childReviewing {
		if step := pageReadStep(k.String(), p.height-pageBody); step != 0 {
			last := max(0, len(child.previewPage(p.textW).rows)-1)
			child.previewTop = min(max(0, min(child.previewTop, last)+step), last)
			return true, nil
		}
		switch k.String() {
		case "enter":
			p.askPreparedChild(child)
			return true, nil
		case "left":
			return true, p.childPage(-1)
		case "right":
			return true, p.childPage(1)
		case "esc":
			if child.Confirmed {
				return true, nil
			}
			previous, page := *child.passageChildDraft, child.page
			manifest := child.Manifest
			child.Manifest, child.Preparation, child.phase, child.page = nil, nil, childEditing, api.ReviewContextPage{}
			if !p.persist() {
				*child.passageChildDraft, child.page, child.phase = previous, page, childReviewing
				return true, nil
			}
			return true, p.cancelChildPreparation(*manifest)
		default:
			return true, nil
		}
	}
	if child.Confirmed {
		switch k.String() {
		case "enter":
			if child.phase == childResuming || child.phase == childRestageOffered {
				p.askPreparedChild(child)
				return true, nil
			}
			return true, p.inspectChild()
		case "esc":
			p.leaveChild()
		default:
			return k.String() != "ctrl+]", nil
		}
		return true, nil
	}
	switch k.String() {
	case attachmentChord:
		p.openAttachmentPicker()
		return true, nil
	case "enter":
		return true, p.openChildSetup(child)
	case "esc":
		if p.collapseComposerSelection() {
			return true, nil
		}
		p.leaveChild()
		return true, nil
	case "tab", "shift+tab":
		return true, nil
	}
	return false, nil
}

func (p *passageView) childStarts(rng *api.ReviewContextRange) []api.ReviewSource {
	var starts []api.ReviewSource
	last := -1
	for _, block := range p.book.page.Blocks {
		if block.Sealed && block.Source.Kind == "item" && block.StartByte == 0 &&
			block.Source.Thread == rng.Target.Thread && block.Source.Account == rng.Target.Account && block.Source.Cutoff != "" {
			starts = append(starts, block.Source)
		}
		if slices.Contains(rng.Candidates, block.Source) {
			last = len(starts)
		}
	}
	if last < 0 {
		return nil
	}
	return starts[:last]
}

func (c *passageChild) busy() bool {
	switch c.phase {
	case childPasting, childReadingTrust, childPreparing, childReadingPreview, childSending, childObserving:
		return true
	}
	return false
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
	rows := []string{"to " + destination.Mark() + " on " + c.Profile.Host, "account " + shortID(setup.Account) + " · " + defaultLabel(setup.Model, "profile default"), "in " + setup.CWD}
	for _, file := range manifest.Files {
		rows = append(rows, wrapped(fmt.Sprintf("file %s · %d bytes · sha256 %s", file.Name, file.Length, file.SHA256), width-2)...)
	}
	rows = append(rows, "")
	return pageContent{
		title: "question preview",
		lead:  line{{text: fmt.Sprintf("%s · %d bytes · %d–%d", context, manifest.Length, first, c.page.Offset+len(c.page.Data))}},
		rows:  pageTextRows(append(rows, wrapped(c.pageText, width-2)...)),
	}
}

func defaultLabel(text, fallback string) string {
	if text != "" {
		return text
	}
	return fallback
}

func (p *passageView) cancelChildPreparation(manifest api.ReviewContextManifest) tea.Cmd {
	route, ok := p.asideRoute(manifest.Destination.Placement)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		_ = p.client.CancelAsideContext(p.ctx, route, manifest)
		return nil
	}
}

func (p *passageView) contextPreviewPage(ctx context.Context, route fleetclient.AsideRoute, manifest api.ReviewContextManifest, offset int) (api.ReviewContextPage, string, error) {
	page, err := p.client.ReadAsideContext(ctx, route, manifest, offset)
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
			next, err := p.client.ReadAsideContext(ctx, route, manifest, offset+len(page.Data))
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
