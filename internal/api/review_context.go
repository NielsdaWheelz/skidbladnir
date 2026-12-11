package api

// ReviewContextRange names an inclusive range of finished public history.
// The absent start means the earliest available item, with an explicit report
// if the provider retained only a suffix. The source resolves the last reply
// from the selected candidates in provider order.
type ReviewContextRange struct {
	Target     ReviewTarget   `json:"target"`
	Start      *ReviewSource  `json:"start,omitempty"`
	Candidates []ReviewSource `json:"candidates"`
}

func (s ReviewSource) IsPrompt() bool {
	return s.ItemKind == "user" || s.ItemKind == "userMessage" || s.ItemKind == "user_message"
}

func (s ReviewSource) IsReply() bool {
	return s.ItemKind == "assistant" || s.ItemKind == "agentMessage" || s.ItemKind == "assistant_message"
}

type ReviewContextBounds struct {
	First         ReviewSource `json:"first"`
	Last          ReviewSource `json:"last"`
	MissingBefore bool         `json:"missingBefore,omitempty"`
}

type ReviewCitationManifest struct {
	Citations []ReviewCitation `json:"citations"`
	Markers   []int            `json:"markers"`
}

type ReviewContextManifest struct {
	CitationSHA256 string               `json:"citationSha256,omitempty"`
	ActionID       string               `json:"actionId"`
	Source         SessionRef           `json:"source"`
	Range          *ReviewContextRange  `json:"range,omitempty"`
	Bounds         *ReviewContextBounds `json:"bounds,omitempty"`
	Destination    ReviewAsideSetup     `json:"destination"`
	Files          []ReviewAttachment   `json:"files,omitempty"`
	// Length and SHA256 describe only the separately paged text preview.
	Length        int    `json:"length"`
	SHA256        string `json:"sha256"`
	MissingBefore bool   `json:"missingBefore,omitempty"`
}

type ReviewContextStage struct {
	SessionProtocol string                `json:"sessionProtocol,omitempty"`
	Manifest        ReviewContextManifest `json:"manifest"`
	FileIndex       *int                  `json:"fileIndex,omitempty"` // Absent selects the preview text.
	Page            string                `json:"page"`
}

type ReviewContextCancel struct {
	SessionProtocol string `json:"sessionProtocol,omitempty"`
}

type ReviewContextPage struct {
	CitationManifest *ReviewCitationManifest `json:"citationManifest,omitempty"`
	Manifest         ReviewContextManifest   `json:"manifest"`
	Offset           int                     `json:"offset" required:"true"`
	Page             string                  `json:"page"`
	Data             []byte                  `json:"-"`
}

type ReviewContextProgress struct {
	NextOffset int  `json:"nextOffset"`
	Sealed     bool `json:"sealed"`
}

// ReviewSealedInput has no caller-controlled path. The worker derives it from
// its own state directory and verifies its own aside socket before opening it.
type ReviewSealedInput struct {
	EffectiveModel string                `json:"effectiveModel"`
	AsideID        string                `json:"asideId"`
	Manifest       ReviewContextManifest `json:"manifest"`
}

type ReviewContextPrepare struct {
	SessionProtocol string              `json:"sessionProtocol,omitempty"`
	Source          SessionRef          `json:"source"`
	Range           *ReviewContextRange `json:"range,omitempty"`
	Destination     ReviewAsideSetup    `json:"destination"`
	Question        []ReviewSegment     `json:"question"`
	Files           []ReviewAttachment  `json:"files,omitempty"`
}

// ValidReviewContextFiles bounds the whole child selection, not just each part.
// Child paste uses host file paths, never inline native media.
func ValidReviewContextFiles(provider string, files []ReviewAttachment) bool {
	if len(files) > ReviewAttachmentCount {
		return false
	}
	remaining := ReviewFileLimit
	for _, file := range files {
		if file.Kind != "file" || !file.Valid(provider) || file.Length > remaining {
			return false
		}
		remaining -= file.Length
	}
	return true
}

// ReviewModels lists provider-observed choices from an existing managed worker.
type ReviewModels struct {
	Profile string   `json:"profile"`
	Account string   `json:"account"`
	Models  []string `json:"models"`
}
