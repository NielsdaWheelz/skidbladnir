package api

type OrchestrationOutcome struct{ orchestrationValue }
type answerResult struct {
	ResultRef OrchestrationSubject `json:"resultRef" required:"true"`
}

func (p answerResult) valid() bool { return p.ResultRef.Valid() }
func AnsweredOutcome(subject OrchestrationSubject) OrchestrationOutcome {
	return OrchestrationOutcome{orchestrationValue{"answered", &answerResult{subject}}}
}
func FailedOutcome(reason string) OrchestrationOutcome {
	return OrchestrationOutcome{orchestrationValue{"failed", &orchestrationReason{reason}}}
}
func InterruptedOutcome(reason string) OrchestrationOutcome {
	return OrchestrationOutcome{orchestrationValue{"interrupted", &orchestrationReason{reason}}}
}
func RefusedOutcome(reason string) OrchestrationOutcome {
	return OrchestrationOutcome{orchestrationValue{"refused", &orchestrationReason{reason}}}
}
func (o OrchestrationOutcome) ResultRef() (OrchestrationSubject, bool) {
	if p, ok := o.fields.(*answerResult); ok {
		return p.ResultRef, true
	}
	return OrchestrationSubject{}, false
}
func (o OrchestrationOutcome) Reason() string {
	if p, ok := o.fields.(*orchestrationReason); ok {
		return p.Reason
	}
	return ""
}
func (o *OrchestrationOutcome) UnmarshalJSON(data []byte) error {
	return o.read(data, func(k string) orchestrationPayload {
		switch k {
		case "answered":
			return new(answerResult)
		case "failed", "interrupted", "refused":
			return new(orchestrationReason)
		default:
			return nil
		}
	})
}

type OrchestrationTurn struct {
	Conversation  SavedAddress `json:"conversation" required:"true"`
	WriterEpoch   string       `json:"writerEpoch" required:"true"`
	ReceivingTurn string       `json:"receivingTurn" required:"true"`
}

func (t OrchestrationTurn) Valid() bool {
	return t.Conversation.Valid() && ValidUUID(t.WriterEpoch) &&
		validLifecycleField(t.ReceivingTurn) && ValidReviewWorkID(t.ReceivingTurn)
}

type OrchestrationQuestion struct {
	Conversation  SavedAddress `json:"conversation" required:"true"`
	WriterEpoch   string       `json:"writerEpoch" required:"true"`
	InteractionID string       `json:"interactionId" required:"true"`
}

func (q OrchestrationQuestion) valid() bool {
	return q.Conversation.Valid() && ValidUUID(q.WriterEpoch) && ValidUUID(q.InteractionID)
}

type inputScopeFields struct {
	Input OrchestrationSubject `json:"input" required:"true"`
}

func (s inputScopeFields) valid() bool { return s.Input.Kind() == "input" && s.Input.Valid() }

type turnScopeFields struct {
	Turn OrchestrationTurn `json:"turn" required:"true"`
}

func (s turnScopeFields) valid() bool { return s.Turn.Valid() }

type OrchestrationScope struct{ orchestrationValue }

func InputScope(input OrchestrationSubject) OrchestrationScope {
	return OrchestrationScope{orchestrationValue{"input", &inputScopeFields{input}}}
}
func TurnScope(turn OrchestrationTurn) OrchestrationScope {
	return OrchestrationScope{orchestrationValue{"turn", &turnScopeFields{turn}}}
}
func (s OrchestrationScope) Input() (OrchestrationSubject, bool) {
	if p, ok := s.fields.(*inputScopeFields); ok {
		return p.Input, true
	}
	return OrchestrationSubject{}, false
}
func (s OrchestrationScope) Turn() (OrchestrationTurn, bool) {
	if p, ok := s.fields.(*turnScopeFields); ok {
		return p.Turn, true
	}
	return OrchestrationTurn{}, false
}
func scopeFields(k string) orchestrationPayload {
	switch k {
	case "input":
		return new(inputScopeFields)
	case "turn":
		return new(turnScopeFields)
	default:
		return nil
	}
}
func (s *OrchestrationScope) UnmarshalJSON(data []byte) error {
	return s.read(data, scopeFields)
}

type OrchestrationProgress struct{ orchestrationValue }

func InputProgress(a OrchestrationAdmission) OrchestrationProgress {
	return OrchestrationProgress{a.orchestrationValue}
}
func TaskProgress(phase string) OrchestrationProgress {
	if !taskProgressPhase(phase) {
		return OrchestrationProgress{}
	}
	return OrchestrationProgress{orchestrationValue{phase, &emptyFields{}}}
}
func taskProgressPhase(phase string) bool {
	switch phase {
	case "admitted", "starting", "working", "joining":
		return true
	default:
		return false
	}
}
func (p OrchestrationProgress) Admission() (OrchestrationAdmission, bool) {
	if admissionFields(p.Kind()) != nil {
		return OrchestrationAdmission{p.orchestrationValue}, true
	}
	return OrchestrationAdmission{}, false
}
func (p *OrchestrationProgress) UnmarshalJSON(data []byte) error {
	return p.read(data, func(k string) orchestrationPayload {
		if taskProgressPhase(k) {
			return new(emptyFields)
		}
		return admissionFields(k)
	})
}

type waitObservation struct {
	Subject OrchestrationSubject  `json:"subject" required:"true"`
	Last    OrchestrationProgress `json:"last" required:"true"`
}

func (p waitObservation) valid() bool {
	if !p.Subject.Valid() {
		return false
	}
	if p.Subject.Kind() == "task" {
		return taskProgressPhase(p.Last.Kind())
	}
	a, ok := p.Last.Admission()
	return ok && (OrchestrationReceipt{p.Subject, a}).valid()
}

type waitOutcome struct {
	Subject OrchestrationSubject `json:"subject" required:"true"`
	Outcome OrchestrationOutcome `json:"outcome" required:"true"`
}

func (p waitOutcome) valid() bool {
	r, ok := p.Outcome.ResultRef()
	return p.Subject.Valid() && p.Outcome.Kind() != "" && (!ok || r.Matches(p.Subject))
}

type waitAttention struct {
	Subject  OrchestrationSubject  `json:"subject" required:"true"`
	Scope    OrchestrationScope    `json:"scope" required:"true"`
	Question OrchestrationQuestion `json:"questionRef" required:"true"`
	Offer    ReviewInteraction     `json:"offer" required:"true"`
}

func (p waitAttention) valid() bool {
	if !p.Subject.Valid() || !p.Question.valid() || p.Offer.ID != p.Question.InteractionID || p.Offer.Kind == "" {
		return false
	}
	if input, ok := p.Scope.Input(); ok {
		return input.Address() == p.Question.Conversation && (p.Subject.Kind() == "task" || input.Matches(p.Subject))
	}
	turn, ok := p.Scope.Turn()
	return ok && turn.Conversation == p.Question.Conversation && turn.WriterEpoch == p.Question.WriterEpoch && (p.Subject.Kind() == "task" || p.Subject.Address() == turn.Conversation)
}

type waitBlock struct {
	Subject OrchestrationSubject `json:"subject" required:"true"`
	Session LiveTarget           `json:"sessionRef" required:"true"`
	Reason  string               `json:"reason" required:"true"`
}

func (p waitBlock) valid() bool {
	return p.Subject.Valid() && p.Session.Valid() && validLifecycleField(p.Reason)
}

type waitReason struct {
	Subject OrchestrationSubject `json:"subject" required:"true"`
	Reason  string               `json:"reason" required:"true"`
}

func (p waitReason) valid() bool { return p.Subject.Valid() && validLifecycleField(p.Reason) }

type waitSubject struct {
	Subject OrchestrationSubject `json:"subject" required:"true"`
}

func (p waitSubject) valid() bool { return p.Subject.Valid() }

type OrchestrationWait struct{ orchestrationValue }

func PendingWait(s OrchestrationSubject, last OrchestrationProgress) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"pending", &waitObservation{s, last}}}
}
func TimedOutWait(s OrchestrationSubject, last OrchestrationProgress) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"timed_out", &waitObservation{s, last}}}
}
func DoneWait(s OrchestrationSubject, out OrchestrationOutcome) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"done", &waitOutcome{s, out}}}
}
func NeedsAnswerWait(s OrchestrationSubject, scope OrchestrationScope, q OrchestrationQuestion, offer ReviewInteraction) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"needs_answer", &waitAttention{s, scope, q, offer}}}
}
func BlockedWait(s OrchestrationSubject, session LiveTarget, reason string) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"blocked", &waitBlock{s, session, reason}}}
}
func UnresolvedWait(s OrchestrationSubject, reason string) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"unresolved", &waitReason{s, reason}}}
}
func UnavailableWait(s OrchestrationSubject, reason string) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"unavailable", &waitReason{s, reason}}}
}
func RetiredWait(s OrchestrationSubject) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"retired", &waitSubject{s}}}
}
func DisposedWait(s OrchestrationSubject) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"disposed", &waitSubject{s}}}
}
func MissingWait(s OrchestrationSubject) OrchestrationWait {
	return OrchestrationWait{orchestrationValue{"missing", &waitSubject{s}}}
}
func (w OrchestrationWait) Subject() OrchestrationSubject {
	switch p := w.fields.(type) {
	case *waitObservation:
		return p.Subject
	case *waitOutcome:
		return p.Subject
	case *waitAttention:
		return p.Subject
	case *waitBlock:
		return p.Subject
	case *waitReason:
		return p.Subject
	case *waitSubject:
		return p.Subject
	default:
		return OrchestrationSubject{}
	}
}
func (w OrchestrationWait) Last() (OrchestrationProgress, bool) {
	if p, ok := w.fields.(*waitObservation); ok {
		return p.Last, true
	}
	return OrchestrationProgress{}, false
}
func (w OrchestrationWait) Outcome() (OrchestrationOutcome, bool) {
	if p, ok := w.fields.(*waitOutcome); ok {
		return p.Outcome, true
	}
	return OrchestrationOutcome{}, false
}
func (w OrchestrationWait) Attention() (OrchestrationScope, OrchestrationQuestion, ReviewInteraction, bool) {
	if p, ok := w.fields.(*waitAttention); ok {
		return p.Scope, p.Question, p.Offer, true
	}
	return OrchestrationScope{}, OrchestrationQuestion{}, ReviewInteraction{}, false
}
func (w OrchestrationWait) Blocker() (LiveTarget, bool) {
	if p, ok := w.fields.(*waitBlock); ok {
		return p.Session, true
	}
	return LiveTarget{}, false
}
func (w OrchestrationWait) Reason() string {
	switch p := w.fields.(type) {
	case *waitReason:
		return p.Reason
	case *waitBlock:
		return p.Reason
	default:
		return ""
	}
}
func (w *OrchestrationWait) UnmarshalJSON(data []byte) error {
	return w.read(data, func(k string) orchestrationPayload {
		switch k {
		case "pending", "timed_out":
			return new(waitObservation)
		case "done":
			return new(waitOutcome)
		case "needs_answer":
			return new(waitAttention)
		case "blocked":
			return new(waitBlock)
		case "unresolved", "unavailable":
			return new(waitReason)
		case "retired", "disposed", "missing":
			return new(waitSubject)
		default:
			return nil
		}
	})
}
