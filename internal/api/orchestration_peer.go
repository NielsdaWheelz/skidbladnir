package api

// A peer notice retains its route and effect identity independently of its rendered words.
type OrchestrationPeerNote struct{ orchestrationValue }

type orchestrationInterim struct {
	Source      OrchestrationSubject `json:"source" required:"true"`
	Destination SavedAddress         `json:"destination" required:"true"`
	Text        string               `json:"text" required:"true"`
}

func (p orchestrationInterim) valid() bool {
	return p.Source.Valid() && p.Source.Kind() == "input" && p.Destination.Valid() && p.Text != "" && ValidPromptText(p.Text)
}

type orchestrationFinal struct {
	Source      OrchestrationSubject `json:"source" required:"true"`
	Destination SavedAddress         `json:"destination" required:"true"`
	Outcome     OrchestrationOutcome `json:"outcome" required:"true"`
}

func (p orchestrationFinal) valid() bool {
	ref, hasResult := p.Outcome.ResultRef()
	return p.Source.Valid() && p.Destination.Valid() && (p.Source.Kind() != "task" || p.Source.Address() == p.Destination) && p.Outcome.Kind() != "" && (!hasResult || ref == p.Source)
}

func OrchestrationInterim(source OrchestrationSubject, dest SavedAddress, text string) OrchestrationPeerNote {
	return OrchestrationPeerNote{orchestrationValue{"interim", &orchestrationInterim{
		Source: source, Destination: dest, Text: text,
	}}}
}

func OrchestrationFinal(source OrchestrationSubject, dest SavedAddress, outcome OrchestrationOutcome) OrchestrationPeerNote {
	return OrchestrationPeerNote{orchestrationValue{"final", &orchestrationFinal{
		Source: source, Destination: dest, Outcome: outcome,
	}}}
}

func (n OrchestrationPeerNote) Route() (OrchestrationSubject, SavedAddress) {
	switch p := n.fields.(type) {
	case *orchestrationInterim:
		return p.Source, p.Destination
	case *orchestrationFinal:
		return p.Source, p.Destination
	}
	return OrchestrationSubject{}, SavedAddress{}
}

// A named task's final notice resumes work in its recorded parent conversation.
func (n OrchestrationPeerNote) TaskContinuation() bool {
	source, dest := n.Route()
	return n.Kind() == "final" && source.Kind() == "task" && source.Address() == dest
}

func (n OrchestrationPeerNote) Text() string {
	switch p := n.fields.(type) {
	case *orchestrationInterim:
		return p.Text
	case *orchestrationFinal:
		ref, _ := p.Source.Ref()
		return "peer result · " + p.Outcome.Kind() + " · " + ref
	}
	return ""
}

func (n *OrchestrationPeerNote) UnmarshalJSON(data []byte) error {
	return n.read(data, func(k string) orchestrationPayload {
		switch k {
		case "interim":
			return new(orchestrationInterim)
		case "final":
			return new(orchestrationFinal)
		}
		return nil
	})
}

type OrchestrationReplyRequest struct {
	Caller OrchestrationCaller `json:"caller" required:"true"`
	Text   string              `json:"text" required:"true"`
}
