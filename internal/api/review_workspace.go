package api

const ReviewWorkspaceCapability = "review-workspace/1"
const ReviewWorkspaceFileCapability = "review-workspace-file/1"
const ReviewWorkspaceEditorCapability = "review-workspace-editor/1"
const ReviewWorkspaceEditorOperation = "workspace.open"
const WorkspaceRenderedLimit = 64 << 20
const WorkspaceDocumentLimit = 50 << 20
const WorkspaceLargeTextLimit = 256 << 20
const ReviewWorkspacePath = "/v1/review-workspace"

// Selecting a visual preview reads this exact revision from the same working file.
type WorkspaceFilePreview struct {
	SourceText bool   `json:"sourceText,omitempty"` // The source rows are original UTF-8 text, suitable for a code quote.
	Kind       string `json:"kind"`
	MediaType  string `json:"mediaType"`
	Length     int64  `json:"length"`
	Revision   string `json:"revision"`
	Assets     string `json:"assets,omitempty"` // digest of the complete document with its workspace images
}

func (p WorkspaceFilePreview) Rendered() bool {
	switch p.Kind {
	case "image", "audio", "video", "pdf", "html":
		return false
	default:
		return true
	}
}

// Local inspectors read one verified snapshot, including when the working copy subsequently changes.
func (p WorkspaceFilePreview) OriginalLimit() int64 {
	switch p.Kind {
	case "archive", "sqlite", "document":
		return WorkspaceDocumentLimit
	case "table", "markdown", "text":
		return WorkspaceLargeTextLimit
	default:
		return 0
	}
}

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
