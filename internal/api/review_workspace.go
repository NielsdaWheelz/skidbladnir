package api

const ReviewWorkspaceCapability = "review-workspace/1"
const ReviewWorkspaceFileCapability = "review-workspace-file/1"
const ReviewWorkspaceEditorCapability = "review-workspace-editor/1"
const ReviewWorkspaceEditorOperation = "workspace.open"
const ReviewWorkspacePath = "/v1/review-workspace"

type ReviewWorkspaceRequest struct {
	SessionProtocol string       `json:"sessionProtocol"`
	Target          ReviewTarget `json:"target"`
	Epoch           string       `json:"epoch"`
	Directory       string       `json:"directory,omitempty"`
	Path            string       `json:"path,omitempty"`
}

type ReviewWorkspaceEntry struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type ReviewWorkspace struct {
	Directory string                 `json:"directory,omitempty"`
	Parent    string                 `json:"parent,omitempty"`
	Entries   []ReviewWorkspaceEntry `json:"entries"`
	Insert    string                 `json:"insert,omitempty"`
}
