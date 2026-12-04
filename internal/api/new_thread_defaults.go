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
	SupportsClaudeCompactionWindow bool                 `json:"supportsClaudeCompactionWindow,omitempty"`
	Unavailable                    string               `json:"unavailable,omitempty"`
	DefaultsRevision               string               `json:"defaultsRevision"`
	Project                        NewThreadPreferences `json:"project"`
	Environment                    NewThreadPreferences `json:"environment"`
	Effective                      NewThreadPreferences `json:"effective"`
	Source                         string               `json:"source,omitempty"`
	ModelEfforts                   map[string]string    `json:"modelEfforts,omitempty"`
}

// AutomationScope is the durable destination. A pane or pid identifies only one visit.
type AutomationScope struct {
	Provider, Profile, Account, Thread, CWD, Model, Effort string
	Terminal                                               Target
}

func (s AutomationScope) Matches(t AutomationScope) bool {
	return s.Provider == t.Provider && s.Profile == t.Profile && s.Account == t.Account && s.Thread == t.Thread
}

// ClaudeCompactionWindow is the host's revisioned choice for new conversations
// on one enrolled account. A nil window leaves the native default in effect.
type ClaudeCompactionWindow struct {
	Profile           string `json:"profile"`
	Account           string `json:"account"`
	Revision          int    `json:"revision"`
	AutoCompactWindow *int   `json:"autoCompactWindow"`
}

type ClaudeCompactionEdit struct {
	Profile           string `json:"profile" required:"true"`
	Account           string `json:"account" required:"true"`
	ExpectedRevision  int    `json:"expectedRevision" required:"true"`
	AutoCompactWindow *int   `json:"autoCompactWindow" required:"true"`
}

func ValidClaudeCompactionWindow(value int) bool { return value >= 100_000 && value <= 1_000_000 }
