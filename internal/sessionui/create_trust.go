package sessionui

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type createTrustBasis struct {
	caps                    api.HostIdentity
	route, profile, account string
	mode                    api.LaunchMode
	cwd                     string
	scratch, worktree       bool
	retained                bool
	repos, dirs             []string
}

type createTrust struct {
	basis   createTrustBasis
	roots   []workspaceApproval
	problem string
	choice  string
	busy    bool
}

type createTrustRead struct {
	q      *question
	trust  *createTrust
	roots  []workspaceApproval
	why    string
	launch *fleetclient.Request // non-nil only for a painted approval
}

func (d *createDraft) trustBasis(m *model, f createForm) (createTrustBasis, bool) {
	p := f.profile(m.createWorld())
	if p.Provider != "Claude" || f.agent().mode != api.LaunchManaged {
		return createTrustBasis{}, false
	}
	caps := d.reviewedHost(m)
	if caps == nil || f.machine.Handle != caps.Host {
		return createTrustBasis{}, true
	}
	// Parent and name affect the eventual launch, not which workspace needs consent.
	f.parent = api.SessionRef{}
	r, _, why := f.request(m.createWorld())
	if why != "" || !api.ValidSHA256(r.ExpectedAccount) {
		return createTrustBasis{}, true
	}
	return createTrustBasis{caps: *caps, route: d.route, profile: r.Profile, account: r.ExpectedAccount, mode: r.Interface,
		cwd: r.CWD, scratch: r.Scratch, worktree: r.NewWorktree, retained: d.retained != nil,
		dirs: r.AdditionalDirectories, repos: r.WorktreeRepositories}, true
}

func (m *model) prefetchCreateTrust() tea.Cmd {
	q := m.bar
	if q == nil || q.create == nil || q.create.setup != nil || q.create.target == nil || m.rail.moving {
		return nil
	}
	d := q.create
	f, e := d.settled(m)
	basis, needs := d.trustBasis(m, f)
	if e == "" && needs && d.trust != nil && reflect.DeepEqual(d.trust.basis, basis) {
		return nil
	}
	if d.trust != nil {
		d.trust, d.id = nil, newUUID()
	}
	if d.focus == formTrust {
		d.focusField(formDirectory)
	}
	if e != "" || !needs || basis.caps == (api.HostIdentity{}) {
		return nil
	}
	t := &createTrust{basis: basis, busy: true}
	d.trust = t
	ctx, client, id := m.ctx, m.client, d.id
	return func() tea.Msg {
		roots, why := inspectCreateTrust(ctx, client, basis, id)
		return createTrustRead{q: q, trust: t, roots: roots, why: why}
	}
}

func inspectCreateTrust(ctx context.Context, client *fleetclient.Client, b createTrustBasis, id string) ([]workspaceApproval, string) {
	caps, err := client.HostIdentity(ctx, b.caps.Host)
	if err != nil || caps != b.caps {
		return nil, "host state changed · select the machine again"
	}
	var roots []workspaceApproval
	execute := func(ctx context.Context, request fleetclient.Request) fleetclient.Result {
		return client.WorkspaceTrustAt(ctx, b.caps, b.route, request)
	}
	host, err := machine.Parse(b.caps.Host)
	if err != nil {
		return nil, "invalid destination machine"
	}
	if b.worktree {
		res := execute(ctx, fleetclient.Request{
			Operation: "workspace-trust", TrustVerb: "inspect-worktree", MachineID: host,
			Profile: b.profile, ExpectedAccount: b.account, CWD: b.cwd, TrustLaunchID: id,
			WorktreeRepositories: b.repos,
		})
		if !res.OK {
			return nil, "could not verify worktree trust · " + displaytext.SingleLine(reviewError(res.Error))
		}
		for _, v := range res.Value.(api.AgentWorktreeTrustView).Roots {
			a := workspaceApproval{Target: v.Target(), InputCWD: v.CWD, State: v.State, TrustedBy: v.TrustedBy}
			if a.State == "needs_approval" {
				a.ID = v.LaunchID
				if a.ID == "" {
					a.ID = newUUID()
				}
			}
			roots = append(roots, a)
		}
	}
	dirs := b.dirs
	if !b.worktree {
		dirs = append([]string{b.cwd}, dirs...)
	}
	for i, dir := range dirs {
		primary := !b.worktree && i == 0
		launchID := ""
		if primary {
			launchID = id
		}
		a, why := inspectWorkspace(ctx, execute, host, b.profile, b.account, dir, launchID, primary && b.retained, primary && b.scratch)
		if why != "" {
			return nil, why
		}
		if !primary && a.Target.Scope != "project" {
			return nil, "additional directories must name a project"
		}
		if !slices.ContainsFunc(roots, func(other workspaceApproval) bool { return other.Target == a.Target }) {
			roots = append(roots, *a)
		}
	}
	return roots, ""
}

func (d *createDraft) needsApproval() bool {
	return d.trust != nil && slices.ContainsFunc(d.trust.roots, func(a workspaceApproval) bool { return !a.ready() })
}

func (d *createDraft) trustFacts(q *question, facts *barFacts) {
	q.slot = &slot{label: "trust", stepped: true, steps: true}
	if t := d.trust; t != nil && d.needsApproval() {
		if t.busy {
			facts.subject = "· checking approval"
		}
		facts.options = []barOption{{key: "no", label: "no"}, {key: "yes", label: "yes"}}
		q.slot.selected.key = t.choice
		var roots []string
		scope := "claude account " + t.basis.account[:12]
		for _, a := range t.roots {
			if a.Target.Worktree != (api.WorktreeTrustPlan{}) {
				scope = "this checkout · " + scope
			} else if a.Target.LaunchID != "" {
				scope = "this launch · " + scope
			}
			if !slices.Contains(roots, a.Target.Root) {
				roots = append(roots, a.Target.Root)
			}
		}
		for i, r := range roots {
			roots[i] = strconv.QuoteToGraphic(r)
		}
		facts.evidence = []string{scope + " · " + strings.Join(roots, " · ")}
	}
}

func (d *createDraft) trustRefusal(m *model, f createForm) (string, formField) {
	basis, needs := d.trustBasis(m, f)
	if !needs {
		return "", f.focus
	}
	t := d.trust
	if t == nil || t.busy || !reflect.DeepEqual(t.basis, basis) {
		return "checking trust", f.focus
	}
	if t.problem != "" {
		if d.needsApproval() {
			return t.problem, formTrust
		}
		return t.problem, formDirectory
	}
	if d.needsApproval() {
		if f.focus != formTrust {
			return "review trust before launch", formTrust
		}
		if t.choice == "" {
			return "choose yes or no", formTrust
		}
	}
	return "", f.focus
}

func (d *createDraft) perform(m *model, q *question) tea.Cmd {
	f, why := d.settled(m)
	r, problem, _ := d.request(m, f)
	if why != "" || problem != "" {
		return nil
	}
	d.apply(m, f)
	r.ID = d.id
	t := d.trust
	if d.needsApproval() {
		if t.choice != "yes" {
			m.receipt("workspace not approved · nothing launched")
			return m.closeHome(q.origin)
		}
		m.ask(q)
		t.busy = true
		ctx, client, roots, b := m.ctx, m.client, slices.Clone(t.roots), t.basis
		return func() tea.Msg {
			result := createTrustRead{q: q, trust: t, roots: roots, launch: &r}
			for i, a := range roots {
				if a.ready() {
					continue
				}
				caps, err := client.HostIdentity(ctx, b.caps.Host)
				if err != nil || caps != b.caps {
					result.why = "host state changed · select the machine again"
					break
				}
				outcome := a.observe(ctx, func(ctx context.Context, request fleetclient.Request) fleetclient.Result {
					if request.TrustVerb == "grant" && a.Target.Worktree != (api.WorktreeTrustPlan{}) {
						request.CWD, request.WorktreeRepositories = b.cwd, b.repos
					}
					return client.WorkspaceTrustAt(ctx, b.caps, b.route, request)
				}, r.MachineID, a.State == "needs_approval")
				roots[i] = outcome
				if !outcome.ready() {
					if outcome.State == "refused" {
						result.why = "approval refused · " + outcome.Reason
					}
					break // another painted enter may check this same decision
				}
			}
			return result
		}
	}
	return m.submitTrustedLaunch(q, r)
}

func (m *model) settleCreateTrust(msg createTrustRead) tea.Cmd {
	q := msg.q
	active := m.bar == q
	if q.create.trust != msg.trust || !active && m.parked != q ||
		active && (!m.outerFocused() || q.origin != nil && !m.closeOriginCurrent(q.origin)) {
		return nil
	}
	d, t := q.create, msg.trust
	f, why := d.settled(m)
	basis, needs := d.trustBasis(m, f)
	if why != "" || !needs || !reflect.DeepEqual(t.basis, basis) {
		return nil
	}
	t.roots, t.problem, t.busy = msg.roots, msg.why, false
	if !active || msg.launch == nil || msg.why != "" || d.needsApproval() || d.focus != formTrust || t.choice != "yes" || m.rail.moving {
		return nil
	}
	r, problem, _ := d.request(m, f)
	r.ID = d.id
	if problem != "" || !reflect.DeepEqual(r, *msg.launch) {
		return nil
	}
	m.bar = nil
	return m.submitTrustedLaunch(q, r)
}

func (m *model) submitTrustedLaunch(q *question, r fleetclient.Request) tea.Cmd {
	if t := q.create.trust; t != nil && !r.NewWorktree && !r.Scratch && len(t.roots) != 0 {
		r.CWD = t.roots[0].Target.CWD
	}
	return m.submitLaunch(q, r)
}
