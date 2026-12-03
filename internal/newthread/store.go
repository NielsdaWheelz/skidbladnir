// Package newthread owns preferences for fresh conversations on this host.
package newthread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type Store struct{ path string }

// Keep the original workflow settings file. Registration and the session's
// project default can then be published in one durable replacement.
func New(stateDir string) *Store {
	return &Store{filepath.Join(stateDir, "workflows", "settings.json")}
}

type WorkflowSettings struct {
	WebhooksDisabled bool `json:"webhooksDisabled,omitempty"`
	Enabled          bool
	Projects         map[string]api.AutomationScope
}

type document struct {
	WorkflowSettings
	NewThreads *preferences `json:"newThreads,omitempty"`
}

type preferences struct {
	Ambiguous   map[string]bool                     `json:"ambiguousLegacyProjects,omitempty"`
	Environment api.NewThreadPreferences            `json:"environment"`
	Projects    map[string]api.NewThreadPreferences `json:"projects,omitempty"`
	Active      string                              `json:"active,omitempty"`
	Remembered  map[string]rememberedProfile        `json:"remembered,omitempty"`
}

type rememberedProfile struct {
	Provider string            `json:"provider"`
	Account  string            `json:"account"`
	Model    string            `json:"model,omitempty"`
	Efforts  map[string]string `json:"efforts,omitempty"`
}

func (s *Store) read() (document, error) {
	var d document
	b, err := privatefile.ReadAll(s.path)
	if err == nil {
		err = json.Unmarshal(b, &d)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return d, err
	}
	if d.NewThreads == nil {
		d.NewThreads = &preferences{}
		// Two old registrations can address the same physical project. A
		// conflict needs a deliberate selection before the next implicit birth.
		for cwd, scope := range d.Projects {
			key := projectKey(cwd)
			if !d.NewThreads.Ambiguous[key] {
				old := d.NewThreads.Projects[key].Selection
				d.selectProject(key, scope)
				if old != nil && *old != *d.NewThreads.Projects[key].Selection {
					if d.NewThreads.Ambiguous == nil {
						d.NewThreads.Ambiguous = make(map[string]bool)
					}
					d.NewThreads.Ambiguous[key] = true
					delete(d.NewThreads.Projects, key)
				}
			}
			scope.Model, scope.Effort = "", ""
			d.Projects[cwd] = scope
		}
	}
	return d, nil
}

// Existing workflow registrations may name a symlink. Keep the registration
// at its original address, while ordinary defaults use the physical project.
func projectKey(cwd string) string {
	if key, err := filepath.EvalSymlinks(cwd); err == nil {
		return key
	}
	return cwd
}

func (d *document) selectProject(cwd string, scope api.AutomationScope) {
	delete(d.NewThreads.Ambiguous, cwd)
	if d.NewThreads.Projects == nil {
		d.NewThreads.Projects = make(map[string]api.NewThreadPreferences)
	}
	p := d.NewThreads.Projects[cwd]
	p.Selection = &api.NewThreadSelection{Profile: scope.Profile, Provider: scope.Provider, Account: scope.Account, Model: scope.Model, Effort: scope.Effort}
	d.NewThreads.Projects[cwd] = p
}

var errUnchanged = errors.New("preferences unchanged")

func (s *Store) change(f func(*document) error) error {
	lock, err := privatefile.Lock(context.Background(), s.path+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	d, err := s.read()
	if err != nil {
		return err
	}
	if err := f(&d); err != nil {
		if errors.Is(err, errUnchanged) {
			return nil
		}
		return err
	}
	b, err := json.Marshal(&d)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(s.path, b)
}

// An empty cwd selects the environment. The caller canonicalizes project paths.
func (s *Store) Set(cwd string, p api.NewThreadPreferences) error {
	return s.change(func(d *document) error {
		delete(d.NewThreads.Ambiguous, cwd)
		switch {
		case cwd == "":
			d.NewThreads.Environment = p
		case p == (api.NewThreadPreferences{}):
			delete(d.NewThreads.Projects, cwd)
		default:
			if d.NewThreads.Projects == nil {
				d.NewThreads.Projects = make(map[string]api.NewThreadPreferences)
			}
			d.NewThreads.Projects[cwd] = p
		}
		return nil
	})
}

// Remember only the choices made explicitly for a new conversation. Options
// belong to a model within a provider instance and its enrolled account.
func (s *Store) Remember(sel api.NewThreadSelection, modelSet, effortSet bool) error {
	return s.change(func(d *document) error {
		p := d.NewThreads
		if p.Remembered == nil {
			p.Remembered = make(map[string]rememberedProfile)
		}
		m := p.Remembered[sel.Profile]
		if m.Provider != sel.Provider || m.Account != sel.Account {
			m = rememberedProfile{Provider: sel.Provider, Account: sel.Account}
		}
		if modelSet {
			m.Model = sel.Model
		}
		if effortSet {
			if sel.Effort == "" {
				delete(m.Efforts, sel.Model)
			} else if sel.Model != "" {
				if m.Efforts == nil {
					m.Efforts = make(map[string]string)
				}
				m.Efforts[sel.Model] = sel.Effort
			}
		}
		p.Active, p.Remembered[sel.Profile] = sel.Profile, m
		return nil
	})
}

// ErrSelectionUnavailable leaves the preferences readable for repair while blocking a birth.
var ErrSelectionUnavailable = errors.New("new-thread selection unavailable")

func (s *Store) View(cwd, explicitProfile string, profiles []agentruntime.Profile) (api.NewThreadDefaults, error) {
	d, err := s.read()
	if err != nil {
		return api.NewThreadDefaults{}, err
	}
	p := d.NewThreads
	v := api.NewThreadDefaults{Environment: p.Environment, Project: p.Projects[cwd]}
	v.Effective.Permission = v.Project.Permission
	if v.Effective.Permission == "" {
		v.Effective.Permission = v.Environment.Permission
	}
	if v.Effective.Permission == "" {
		v.Effective.Permission = "Full access"
	}

	if p.Ambiguous[cwd] && explicitProfile == "" {
		v.Source = "project"
		return v, fmt.Errorf("%w: previous workflow registrations disagree for this folder. choose a project default or reset it to inherit", ErrSelectionUnavailable)
	}

	// A configured selection replaces the sticky model and its options.
	configured, source := v.Project.Selection, "project"
	if configured == nil {
		configured, source = v.Environment.Selection, "environment"
	}
	profileKey := explicitProfile
	if profileKey == "" {
		if configured != nil {
			profileKey = configured.Profile
		} else {
			profileKey = p.Active
		}
	}
	// An explicit or configured instance must still name the same account.
	// An obsolete sticky instance can fall back to another enrolled profile.
	var first *api.NewThreadSelection
	for _, profile := range profiles {
		account, err := agentruntime.AccountScope(profile)
		if err != nil {
			continue
		}
		sel := api.NewThreadSelection{Profile: string(profile.Key), Provider: profile.Provider.String(), Account: account}
		if first == nil {
			first = &sel
		}
		if sel.Profile != profileKey {
			continue
		}
		m := p.Remembered[sel.Profile]
		if m.Provider == sel.Provider && m.Account == account {
			v.ModelEfforts = m.Efforts
			sel.Model, sel.Effort = m.Model, m.Efforts[m.Model]
			v.Source = "remembered"
		} else {
			v.Source = "provider"
		}
		if configured != nil && configured.Profile == sel.Profile {
			if configured.Provider != sel.Provider || configured.Account != sel.Account {
				v.Source = source
				return v, fmt.Errorf("%w: the configured account changed. choose its profile again", ErrSelectionUnavailable)
			}
			sel.Model, sel.Effort = configured.Model, configured.Effort
			v.Source = source
		}
		v.Effective.Selection = &sel
		return v, nil
	}
	if configured != nil && (explicitProfile == "" || configured.Profile == explicitProfile) {
		v.Source = source
		return v, fmt.Errorf("%w: the configured profile is unavailable. choose another or reset it to inherit", ErrSelectionUnavailable)
	}
	if explicitProfile != "" {
		return v, errors.New("the selected new-thread profile is unavailable")
	}
	v.Effective.Selection, v.Source = first, "provider"
	return v, nil
}

func (s *Store) Workflow() (WorkflowSettings, error) {
	d, err := s.read()
	return d.WorkflowSettings, err
}

var ErrWorkflowsOff = errors.New("workflows are off on this machine")

// A nil enabled selects this session as the project's default. Ordinary
// preference edits never enroll a workflow project or change its destination.
func (s *Store) ConfigureWorkflow(enabled *bool, scope api.AutomationScope) (bool, error) {
	changed := false
	err := s.change(func(d *document) error {
		if enabled != nil {
			if d.Enabled == *enabled {
				return errUnchanged
			}
			d.Enabled, changed = *enabled, true
			if _, registered := d.Projects[scope.CWD]; !*enabled || registered {
				return nil
			}
		} else if !d.Enabled {
			return ErrWorkflowsOff
		}
		key := projectKey(scope.CWD)
		if enabled == nil || (d.NewThreads.Projects[key].Selection == nil && !d.NewThreads.Ambiguous[key]) {
			d.selectProject(key, scope)
		}
		// Continues retain the original thread and terminal. Fresh workflow
		// threads resolve their selection through View just like ordinary starts.
		scope.Model, scope.Effort = "", ""
		if d.Projects == nil {
			d.Projects = make(map[string]api.AutomationScope)
		}
		d.Projects[scope.CWD] = scope
		return nil
	})
	return changed, err
}
