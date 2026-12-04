package hostconfig

import (
	"errors"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// Empty fields inherit. "off" disables the inactivity rule independently of PR outcomes.
type SettlementRule struct {
	AfterDays        string `yaml:"after_days,omitempty" json:"after_days,omitempty"`
	OnMerge          *bool  `yaml:"on_merge,omitempty" json:"on_merge,omitempty"`
	KeepPullRequests *bool  `yaml:"keep_pull_requests,omitempty" json:"keep_pull_requests,omitempty"`
}

type SettlementScope struct {
	SettlementRule `yaml:",inline"`
	Projects       map[string]SettlementRule `yaml:"projects,omitempty" json:"projects,omitempty"`
}

type SettlementSettings struct {
	SettlementScope `yaml:",inline"`
	Machines        map[string]SettlementScope `yaml:"machines,omitempty" json:"machines,omitempty"`
}

type SettlementPolicy struct {
	AfterDays                 float64
	OnMerge, KeepPullRequests bool
}

func (rule SettlementRule) apply(p *SettlementPolicy) error {
	switch rule.AfterDays {
	case "":
	case "off":
		p.AfterDays = 0
	default:
		days, err := strconv.ParseFloat(rule.AfterDays, 64)
		if err != nil || math.IsNaN(days) || days < 1 || days > 90 {
			return errors.New("auto_settle.after_days: choose 1 to 90 days or off")
		}
		p.AfterDays = days
	}
	if rule.OnMerge != nil {
		p.OnMerge = *rule.OnMerge
	}
	if rule.KeepPullRequests != nil {
		p.KeepPullRequests = *rule.KeepPullRequests
	}
	return nil
}

func (s SettlementScope) validate() error {
	var p SettlementPolicy
	if err := s.SettlementRule.apply(&p); err != nil {
		return err
	}
	for project, rule := range s.Projects {
		if !filepath.IsAbs(project) || filepath.Clean(project) != project {
			return errors.New("auto_settle.projects: use an absolute project path")
		}
		if err := rule.apply(&p); err != nil {
			return err
		}
	}
	return nil
}

func (s *SettlementSettings) validate() error {
	if s == nil {
		return nil
	}
	if err := s.SettlementScope.validate(); err != nil {
		return err
	}
	for name, scope := range s.Machines {
		if name == "" || strings.ToLower(name) != name {
			return errors.New("auto_settle.machines: use a lowercase machine name")
		}
		if err := scope.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (s *SettlementSettings) Policy(machine, project string) SettlementPolicy {
	p := SettlementPolicy{AfterDays: 7, OnMerge: true}
	if s != nil {
		host := s.Machines[strings.ToLower(machine)]
		// Rules were validated before this host accepted its configuration.
		for _, rule := range []SettlementRule{s.SettlementRule, host.SettlementRule, s.Projects[project], host.Projects[project]} {
			_ = rule.apply(&p)
		}
	}
	return p
}

// The service runs when any effective scope enables inactivity or merge checks.
// While running, a closed (unmerged) PR can settle a thread in every project.
func (s *SettlementSettings) SettlementEnabled(machine string) bool {
	enabled := func(project string) bool { p := s.Policy(machine, project); return p.AfterDays > 0 || p.OnMerge }
	if enabled("") {
		return true
	}
	for _, projects := range []map[string]SettlementRule{s.Projects, s.Machines[strings.ToLower(machine)].Projects} {
		for project := range projects {
			if enabled(project) {
				return true
			}
		}
	}
	return false
}
