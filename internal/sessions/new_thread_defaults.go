package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/newthread"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func (m *Manager) newThreadStore() *newthread.Store {
	return newthread.New(filepath.Dir(m.recovery.path))
}

func (m *Manager) newThreadProject(cwd string) (string, error) {
	if cwd == "" {
		return "", nil
	}
	path, err := m.workdir.ParseStart(cwd)
	if err != nil || workdir.CheckStart(path) != nil {
		return "", errors.New("choose an available project directory")
	}
	return filepath.EvalSymlinks(path)
}

func (m *Manager) NewThreadDefaults(cwd, profile string) (api.NewThreadDefaults, error) {
	project, err := m.newThreadProject(cwd)
	if err != nil {
		return api.NewThreadDefaults{}, err
	}
	runtime := m.settings.Load()
	page, err := m.newThreadStore().View(project, profile, runtime.profiles)
	if errors.Is(err, newthread.ErrSelectionUnavailable) {
		page.Unavailable = err.Error()
	} else if err != nil {
		return page, err
	}
	page.SupportsClaudeCompactionWindow = true
	page.Effective.Permission = capNewThreadPermission(page.Effective.Permission, runtime.newThreadMaxPermission)
	data, err := json.Marshal(struct {
		Project      string
		Effective    api.NewThreadPreferences
		ModelEfforts map[string]string
	}{project, page.Effective, page.ModelEfforts})
	if err != nil {
		return page, err
	}
	page.DefaultsRevision = fmt.Sprintf("%x", sha256.Sum256(data))
	return page, nil
}

// LaunchProfiles reports the configured profiles and the host's access ceiling from one snapshot.
func (m *Manager) LaunchProfiles() ([]agentruntime.Profile, []string) {
	runtime := m.settings.Load()
	ceiling := capNewThreadPermission(api.PermissionLabels[len(api.PermissionLabels)-1], runtime.newThreadMaxPermission)
	return runtime.profiles, slices.Clone(api.PermissionLabels[:slices.Index(api.PermissionLabels[:], ceiling)+1])
}

func capNewThreadPermission(permission, maximum string) string {
	ceiling := api.PermissionLabel(maximum)
	if maximum == "supervised" {
		ceiling = "Supervised"
	}
	if ceiling != "" && slices.Index(api.PermissionLabels[:], permission) > slices.Index(api.PermissionLabels[:], ceiling) {
		return ceiling
	}
	return permission
}

func (m *Manager) SetNewThreadDefaults(ctx context.Context, cwd string, prefs api.NewThreadPreferences) error {
	if err := m.acquire(ctx); err != nil {
		return err
	}
	defer m.release()
	project, err := m.newThreadProject(cwd)
	if err != nil {
		return err
	}
	if prefs.Permission != "" && !slices.Contains(api.PermissionLabels[:], prefs.Permission) {
		return errors.New("choose an available permission or inherit")
	}
	if prefs.PromptSuggestionsEnabled != nil && cwd != "" {
		return errors.New("prompt suggestions belong to the selected computer")
	}
	if selected := prefs.Selection; selected != nil {
		profile, ok := m.Profile(agentruntime.ProfileKey(selected.Profile))
		if !ok || profile.Provider == "" || profile.Provider.String() != selected.Provider || agentruntime.ConfiguredAccountScope(profile) != selected.Account ||
			selected.Model != "" && !validLaunchOption(selected.Model, 255) || selected.Effort != "" && !validLaunchOption(selected.Effort, 64) {
			return errors.New("choose an enrolled profile, account and valid launch options")
		}
	}
	return m.newThreadStore().Set(project, prefs)
}

// Resolve a new selection before arming the recorded launch. Resumes and
// delegation have their own selection lifetimes.
func (m *Manager) resolveNewThread(request *api.AgentLaunchRequest) (permission string, remember *api.NewThreadSelection, err error) {
	project := request.CWD
	if request.Scratch {
		project = ""
	}
	page, err := m.NewThreadDefaults(project, request.Profile)
	if err != nil {
		return "", nil, err
	}
	if request.DefaultsRevision != "" && request.DefaultsRevision != page.DefaultsRevision {
		return "", nil, errors.New("new_thread_defaults_changed")
	}
	s := page.Effective.Selection
	if s == nil {
		return "", nil, errors.New("no enrolled profile is available for this new conversation")
	}
	if request.ExpectedAccount != "" && request.ExpectedAccount != s.Account ||
		request.EnrollmentScope != "" && request.EnrollmentScope != api.EnrollmentScope(s.Account) {
		return "", nil, errors.New("the selected profile account changed")
	}
	if request.Profile != "" || request.Model != nil || request.Effort != nil {
		remember = &api.NewThreadSelection{Profile: s.Profile, Provider: s.Provider, Account: s.Account}
		if request.Model != nil {
			remember.Model = *request.Model
		}
		if request.Effort != nil {
			remember.Effort = *request.Effort
			if request.Model == nil {
				remember.Model = s.Model
			}
		}
	}
	request.Profile, request.ExpectedAccount = s.Profile, s.Account
	if request.Model == nil && s.Model != "" {
		request.Model = &s.Model
	}
	if request.Effort == nil {
		effort := s.Effort
		if request.Model != nil && *request.Model != s.Model {
			effort = page.ModelEfforts[*request.Model]
		}
		if effort != "" {
			request.Effort = &effort
		}
	}
	if request.Model != nil && *request.Model == "" {
		request.Model = nil
	}
	if request.Effort != nil && *request.Effort == "" {
		request.Effort = nil
	}
	return page.Effective.Permission, remember, nil
}

var (
	ErrClaudeCompactionProfileUnavailable = errors.New("the selected claude profile is no longer available on this machine")
	ErrClaudeCompactionHomeUnavailable    = errors.New("the selected claude account directory is unavailable on this machine")
	ErrClaudeCompactionAccount            = errors.New("the selected claude profile now points to a different account")
)

func (m *Manager) claudeCompactionAccount(profile, account string) error {
	p, ok := m.Profile(agentruntime.ProfileKey(profile))
	if !ok || p.Provider != agentruntime.ProviderClaude {
		return ErrClaudeCompactionProfileUnavailable
	}
	if agentruntime.ConfiguredAccountScope(p) != account {
		return ErrClaudeCompactionAccount
	}
	if p.AuthHome != "" {
		p.Home = p.AuthHome
	}
	bound, err := agentruntime.AccountScope(p)
	if err != nil {
		return ErrClaudeCompactionHomeUnavailable
	}
	if bound != account {
		return ErrClaudeCompactionAccount
	}
	return nil
}

func (m *Manager) ClaudeCompactionWindow(profile, account string) (api.ClaudeCompactionWindow, error) {
	if err := m.claudeCompactionAccount(profile, account); err != nil {
		return api.ClaudeCompactionWindow{}, err
	}
	return m.newThreadStore().CompactionWindow(profile, account)
}

func (m *Manager) SetClaudeCompactionWindow(ctx context.Context, edit api.ClaudeCompactionEdit) (api.ClaudeCompactionWindow, error) {
	// Profile reassignment and a preference write share the host mutation lock.
	if err := m.acquire(ctx); err != nil {
		return api.ClaudeCompactionWindow{}, err
	}
	defer m.release()
	if err := m.claudeCompactionAccount(edit.Profile, edit.Account); err != nil {
		return api.ClaudeCompactionWindow{}, err
	}
	return m.newThreadStore().SetCompactionWindow(edit)
}
