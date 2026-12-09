package api

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var errLaunchSelection = errors.New("invalid launch selection")

type lifecycleAgentOptions struct {
	ManagedBrief          string             `json:"managedBrief,omitempty"`
	Interface             string             `json:"interface" required:"true"`
	CWD                   string             `json:"cwd" required:"true"`
	Selection             lifecycleSelection `json:"selection" required:"true"`
	OptionalTmuxName      *string            `json:"optionalTmuxName,omitempty"`
	Objective             *string            `json:"objective,omitempty"`
	Group                 *string            `json:"group,omitempty"`
	ForkFrom              *AgentConversation `json:"forkFrom,omitempty"`
	Scratch               bool               `json:"scratch,omitempty"`
	NewWorktree           bool               `json:"newWorktree,omitempty"`
	RestoreArchive        bool               `json:"restoreArchive,omitempty"`
	SelectedRetained      bool               `json:"selectedRetained,omitempty"`
	DelegationModes       *DelegationModes   `json:"delegationModes,omitempty"`
	DelegatedWorktree     *DelegatedWorktree `json:"delegatedWorktree,omitempty"`
	RequireGitProject     bool               `json:"requireGitProject,omitempty"`
	WorktreeRepositories  []string           `json:"worktreeRepositories,omitzero"`
	WorktreeBranch        string             `json:"worktreeBranch,omitempty"`
	WorktreeBaseRef       string             `json:"worktreeBaseRef,omitempty"`
	AdditionalDirectories []string           `json:"additionalDirectories,omitempty"`
	TrustAdditionalDirs   bool               `json:"trustAdditionalDirs,omitempty"`
	Assignment            *NativeAssignment  `json:"assignment,omitempty"`
	FirstInputID          string             `json:"firstInputId,omitempty"`
}

type lifecycleSelection struct {
	Profile  lifecycleVariant  `json:"profile" required:"true"`
	Defaults lifecycleVariant  `json:"defaults" required:"true"`
	RunAs    *lifecycleVariant `json:"runAs,omitempty"`
	Model    *string           `json:"model,omitempty"`
	Effort   *string           `json:"effort,omitempty"`
}

type selectedEnrollment struct {
	ProfileKey      string          `json:"profileKey" required:"true"`
	EnrollmentScope EnrollmentScope `json:"enrollmentScope" required:"true"`
}

type reviewedDefaults struct {
	Revision string `json:"revision" required:"true"`
}

type lifecycleAgentCreate struct {
	Options   lifecycleAgentOptions `json:"options" required:"true"`
	Placement *ChildAdmission       `json:"child,omitempty"`
}

type lifecycleResumeCreate struct {
	Saved     SavedAddress          `json:"saved" required:"true"`
	Options   lifecycleAgentOptions `json:"options" required:"true"`
	Placement *ChildAdmission       `json:"child,omitempty"`
}

func (o lifecycleAgentOptions) request() (AgentLaunchRequest, error) {
	s := o.Selection
	r := AgentLaunchRequest{
		ManagedBrief:   o.ManagedBrief,
		LaunchProtocol: AgentLaunchProtocol, CWD: o.CWD,
		Model: s.Model, Effort: s.Effort, OptionalTmuxName: o.OptionalTmuxName,
		Objective: o.Objective, Group: o.Group, ForkFrom: o.ForkFrom, Scratch: o.Scratch,
		NewWorktree: o.NewWorktree, RestoreArchive: o.RestoreArchive, SelectedRetained: o.SelectedRetained,
		DelegationModes: o.DelegationModes, DelegatedWorktree: o.DelegatedWorktree, RequireGitProject: o.RequireGitProject,
		WorktreeRepositories: o.WorktreeRepositories, WorktreeBranch: o.WorktreeBranch, WorktreeBaseRef: o.WorktreeBaseRef,
		AdditionalDirectories: o.AdditionalDirectories, TrustAdditionalDirs: o.TrustAdditionalDirs, Assignment: o.Assignment, FirstInputID: o.FirstInputID,
	}
	switch o.Interface {
	case "skid":
		r.Interface, r.SessionProtocol = LaunchManaged, ManagedSessionProtocol
	case "native":
		r.Interface = LaunchNative
	default:
		return r, errLaunchSelection
	}
	switch s.Profile.Kind {
	case "hostDefault":
		if s.RunAs != nil || strictjson.Decode(s.Profile.Value, &struct{}{}) != nil {
			return r, errLaunchSelection
		}
	case "selected":
		var selection selectedEnrollment
		if strictjson.Decode(s.Profile.Value, &selection) != nil || !validLifecycleField(selection.ProfileKey) ||
			!ValidSHA256(string(selection.EnrollmentScope)) || s.RunAs == nil {
			return r, errLaunchSelection
		}
		r.Profile, r.EnrollmentScope = selection.ProfileKey, selection.EnrollmentScope
		switch s.RunAs.Kind {
		case "configured":
			if strictjson.Decode(s.RunAs.Value, &struct{}{}) != nil {
				return r, errLaunchSelection
			}
		case "selectedLogin":
			if strictjson.Decode(s.RunAs.Value, &struct{}{}) != nil {
				return r, errLaunchSelection
			}
			r.RunAs = UseSelectedLogin()
		case "exact":
			var exact launchSubscriber
			if strictjson.Decode(s.RunAs.Value, &exact) != nil || !ValidSHA256(string(exact.Account)) {
				return r, errLaunchSelection
			}
			r.ExpectedAccount = string(exact.Account)
			r.RunAs = PinSubscriber(r.ExpectedAccount)
		default:
			return r, errLaunchSelection
		}
	default:
		return r, errLaunchSelection
	}
	switch s.Defaults.Kind {
	case "inherit":
		if strictjson.Decode(s.Defaults.Value, &struct{}{}) != nil {
			return r, errLaunchSelection
		}
	case "reviewed":
		var reviewed reviewedDefaults
		if strictjson.Decode(s.Defaults.Value, &reviewed) != nil || !validLifecycleField(reviewed.Revision) {
			return r, errLaunchSelection
		}
		r.DefaultsRevision = reviewed.Revision
	default:
		return r, errLaunchSelection
	}
	if !r.ValidInterface() || !r.validManagedBrief() {
		return r, errLaunchSelection
	}
	return r, nil
}

func lifecycleOptions(r AgentLaunchRequest) (lifecycleAgentOptions, error) {
	if !r.validManagedBrief() {
		return lifecycleAgentOptions{}, errLaunchSelection
	}
	o := lifecycleAgentOptions{
		ManagedBrief: r.ManagedBrief,
		CWD:          r.CWD, OptionalTmuxName: r.OptionalTmuxName, Objective: r.Objective,
		Group: r.Group, ForkFrom: r.ForkFrom, Scratch: r.Scratch, NewWorktree: r.NewWorktree,
		RestoreArchive: r.RestoreArchive, SelectedRetained: r.SelectedRetained, DelegationModes: r.DelegationModes,
		DelegatedWorktree: r.DelegatedWorktree, RequireGitProject: r.RequireGitProject,
		WorktreeRepositories: r.WorktreeRepositories, WorktreeBranch: r.WorktreeBranch, WorktreeBaseRef: r.WorktreeBaseRef,
		AdditionalDirectories: r.AdditionalDirectories, TrustAdditionalDirs: r.TrustAdditionalDirs, Assignment: r.Assignment, FirstInputID: r.FirstInputID,
	}
	if !r.ValidInterface() || r.Parent != nil || r.Admission != "" || r.Conversation != nil || r.ResumeFrom != "" ||
		r.Profile == "" && (r.RunAs != nil || r.ExpectedAccount != "" || r.EnrollmentScope != "") {
		return o, errLaunchSelection
	}
	switch r.Interface {
	case LaunchManaged:
		o.Interface = "skid"
	case LaunchNative:
		o.Interface = "native"
	default:
		return o, errLaunchSelection
	}
	s := lifecycleSelection{
		Profile:  lifecycleVariant{Kind: "hostDefault", Value: []byte("{}")},
		Defaults: lifecycleVariant{Kind: "inherit", Value: []byte("{}")},
		Model:    r.Model, Effort: r.Effort,
	}
	if r.Profile != "" {
		s.RunAs = &lifecycleVariant{Kind: "configured", Value: []byte("{}")}
		switch {
		case r.RunAs.UsesSelectedLogin():
			s.RunAs.Kind = "selectedLogin"
		case r.ExpectedAccount != "":
			value, err := EncodeJSON(launchSubscriber{Account: SubscriberScope(r.ExpectedAccount)})
			if err != nil {
				return o, err
			}
			s.RunAs = &lifecycleVariant{Kind: "exact", Value: value}
		}
		value, err := EncodeJSON(selectedEnrollment{ProfileKey: r.Profile, EnrollmentScope: r.EnrollmentScope})
		if err != nil {
			return o, err
		}
		s.Profile = lifecycleVariant{Kind: "selected", Value: value}
	}
	if r.DefaultsRevision != "" {
		value, err := EncodeJSON(reviewedDefaults{Revision: r.DefaultsRevision})
		if err != nil {
			return o, err
		}
		s.Defaults = lifecycleVariant{Kind: "reviewed", Value: value}
	}
	o.Selection = s
	_, err := o.request()
	return o, err
}

func (r AgentLaunchRequest) validManagedBrief() bool {
	return r.ManagedBrief == "" || r.Interface == LaunchManaged && r.Assignment == nil &&
		r.DelegationModes == nil && r.FirstInputID == "" && ValidPromptText(r.ManagedBrief) && TrimPromptText(r.ManagedBrief) != ""
}
