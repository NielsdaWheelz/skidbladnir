package api

const WorkspaceMarkdownSave = "workspace.markdown.save"

// Allow a complete 1 MiB source even when each byte is JSON-escaped, plus the action envelope.
const WorkspaceMarkdownWireLimit = 6*(1<<20) + RequestBodyLimit
