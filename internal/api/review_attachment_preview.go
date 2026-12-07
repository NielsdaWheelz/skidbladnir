package api

// ReviewAttachmentPreviewRequest selects one page of a retained draft or queue part.
type ReviewAttachmentPreviewRequest struct {
	Target     ReviewTarget           `json:"target"`
	Source     ReviewAttachmentSource `json:"source"`
	Attachment ReviewAttachment       `json:"attachment"`
	Offset     int                    `json:"offset" required:"true"`
}

type ReviewAttachmentPreviewPage struct {
	Offset *int   `json:"offset"`
	Data   string `json:"data"`
}

// A retained index belongs to its original list, which can predate the current upload count.
func (s ReviewAttachmentSource) Valid() bool {
	return ValidUUID(s.Action) && s.Index >= 0 &&
		(s.Edit == "" || !s.Queue && ValidUUID(s.Edit))
}

func (p ReviewAttachmentPreviewRequest) Valid() bool {
	return p.Source.Valid() && p.Attachment.Valid(p.Target.Foreground.Provider) &&
		p.Offset >= 0 && p.Offset < p.Attachment.Length && p.Offset%ReviewPageSize == 0
}
