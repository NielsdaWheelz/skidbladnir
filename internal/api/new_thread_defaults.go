package api

// NewThreadSelection is pinned to the enrolled provider instance and account.
type NewThreadSelection struct {
	Profile  string `json:"profile"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

type NewThreadPreferences struct {
	Selection                *NewThreadSelection `json:"selection"`
	Permission               string              `json:"permission,omitempty"`
	PromptSuggestionsEnabled *bool               `json:"promptSuggestionsEnabled,omitempty"`
}

type NewThreadDefaults struct {
	Unavailable      string               `json:"unavailable,omitempty"`
	DefaultsRevision string               `json:"defaultsRevision"`
	Project          NewThreadPreferences `json:"project"`
	Environment      NewThreadPreferences `json:"environment"`
	Effective        NewThreadPreferences `json:"effective"`
	Source           string               `json:"source,omitempty"`
	ModelEfforts     map[string]string    `json:"modelEfforts,omitempty"`
}

// AutomationScope is the durable destination. A pane or pid identifies only one visit.
type AutomationScope struct {
	Provider, Profile, Account, Thread, CWD, Model, Effort string
	Terminal                                               Target
}

func (s AutomationScope) Matches(t AutomationScope) bool {
	return s.Provider == t.Provider && s.Profile == t.Profile && s.Account == t.Account && s.Thread == t.Thread
}
