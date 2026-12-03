package api

import "regexp"

// ReviewPlanExport is the normalized markdown from one immutable proposed plan.
type ReviewPlanExport struct {
	Filename string
	Markdown string
}

type ReviewPlanExportPage struct {
	Filename string `json:"filename"`
	Length   int    `json:"length"`
	SHA256   string `json:"sha256"`
	Offset   int    `json:"offset"`
	Data     []byte `json:"data"`
}

var planFilename = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*\.md$`)

func (p ReviewPlanExportPage) Valid(offset int) bool {
	return p.Offset == offset && offset >= 0 && offset%ReviewPageSize == 0 && offset < p.Length &&
		len(p.Data) == min(ReviewPageSize, p.Length-offset) && ValidSHA256(p.SHA256) && planFilename.MatchString(p.Filename)
}

func (b ReviewBlock) IsProposedPlan() bool {
	s := b.Source
	return b.Detail != nil && s.Kind == "item" &&
		(s.Provider == "codex" && s.ItemKind == "plan" || s.Provider == "claude" && s.ItemKind == "proposed_plan")
}
