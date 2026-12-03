package api

// ReviewFigure identifies a figure inside an immutable item detail. Ordinals
// are zero-based within each kind and can have gaps in native tool results.
type ReviewFigure struct {
	Kind    string `json:"kind"`
	Ordinal int    `json:"ordinal"`
	Label   string `json:"label"`
}

type ReviewFigureSelection struct {
	Kind    string `json:"kind"`
	Ordinal int    `json:"ordinal"`
	Offset  int    `json:"offset"`
	View    string `json:"view,omitempty"`
}

const publishedHTMLLimit = 25 << 20

func (s ReviewFigureSelection) Valid() bool {
	if s.Ordinal < 0 || s.Offset < 0 || s.Offset > WorkspaceRenderedLimit || s.Offset%ReviewPageSize != 0 {
		return false
	}
	switch s.Kind {
	case "diagram":
		return s.View == "" || s.View == "source"
	case "image":
		return s.View == ""
	case "html":
		return s.Ordinal == 0 && s.View == "" && s.Offset < publishedHTMLLimit
	}
	return false
}

type ReviewFigurePage struct {
	Kind       string `json:"kind"`
	Ordinal    int    `json:"ordinal"`
	Offset     int    `json:"offset"`
	Status     string `json:"status"`
	Source     string `json:"source,omitempty"`
	MIMEType   string `json:"mimeType,omitempty"`
	Length     int    `json:"length,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Data       string `json:"data,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Superseded bool   `json:"superseded,omitempty"`
}

func (p ReviewFigurePage) Matches(s ReviewFigureSelection) bool {
	if !s.Valid() || s.Kind != p.Kind || s.Ordinal != p.Ordinal || s.Offset != p.Offset || len(p.Source) > ReviewPageSize || (p.Offset > 0 || s.Kind != "diagram") && p.Source != "" {
		return false
	}
	switch p.Status {
	case "rendered":
		if p.Length < 0 || p.Length > WorkspaceRenderedLimit || p.Offset > p.Length || (p.Offset == p.Length && p.Offset != 0) || !ValidSHA256(p.SHA256) ||
			len(p.Data) != 4*((min(ReviewPageSize, p.Length-p.Offset)+2)/3) {
			return false
		}
		if s.View == "source" {
			return p.MIMEType == "text/plain; charset=utf-8"
		}
		if s.Kind == "html" {
			return p.MIMEType == "text/html" && p.Length > 0 && p.Length <= publishedHTMLLimit
		}
		if s.Kind == "diagram" {
			return p.MIMEType == "image/svg+xml" && p.Length > 0
		}
		return p.Length > 0 && p.Length <= 10<<20 && (p.MIMEType == "image/png" || p.MIMEType == "image/jpeg" || p.MIMEType == "image/webp" || p.MIMEType == "image/gif")
	case "invalid", "limited", "unavailable":
		return p.Data == "" && p.SHA256 == "" && p.Length == 0
	}
	return false
}
