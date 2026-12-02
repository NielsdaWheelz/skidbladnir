package api

// ReviewActionForm describes one way to fill the arguments for an offered action.
// The provider still validates the actual arguments and target at dispatch.
type ReviewActionForm struct {
	Label      string              `json:"label,omitempty"`
	RequireAny bool                `json:"requireAny,omitempty"`
	Fields     []ReviewActionField `json:"fields,omitempty"`
}

type ReviewActionField struct {
	Key        string              `json:"key"`
	Label      string              `json:"label"`
	Kind       string              `json:"kind"`
	Required   bool                `json:"required,omitempty"`
	Choices    []string            `json:"choices,omitempty"`
	Min        *int64              `json:"min,omitempty"`
	MustBeTrue bool                `json:"mustBeTrue,omitempty"`
	Nullable   bool                `json:"nullable,omitempty"`
	DependsOn  string              `json:"dependsOn,omitempty"`
	ChoicesBy  map[string][]string `json:"choicesBy,omitempty"`
}
