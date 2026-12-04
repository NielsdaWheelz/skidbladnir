package api

type WorkflowHook struct {
	Workflow string `json:"workflow"`
	Name     string `json:"name"`
	Path     string `json:"path"`
}

type WorkflowHooks struct {
	Hooks []WorkflowHook `json:"hooks"`
}
