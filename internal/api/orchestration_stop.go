package api

// A stop can name a task or session. An answer scope cannot.
type OrchestrationStopScope struct{ orchestrationValue }
type taskStopScope struct {
	Task OrchestrationSubject `json:"task" required:"true"`
}

func (p taskStopScope) valid() bool { return p.Task.Kind() == "task" && p.Task.Valid() }

type sessionStopScope struct {
	Session LiveTarget `json:"session" required:"true"`
}

func (p sessionStopScope) valid() bool { return p.Session.Valid() }
func StopInput(s OrchestrationSubject) OrchestrationStopScope {
	return OrchestrationStopScope{InputScope(s).orchestrationValue}
}
func StopTurn(turn OrchestrationTurn) OrchestrationStopScope {
	return OrchestrationStopScope{TurnScope(turn).orchestrationValue}
}
func StopTask(s OrchestrationSubject) OrchestrationStopScope {
	return OrchestrationStopScope{orchestrationValue{"task", &taskStopScope{s}}}
}
func StopSession(target LiveTarget) OrchestrationStopScope {
	return OrchestrationStopScope{orchestrationValue{"session", &sessionStopScope{target}}}
}
func (s *OrchestrationStopScope) UnmarshalJSON(data []byte) error {
	return s.read(data, func(k string) orchestrationPayload {
		switch k {
		case "task":
			return new(taskStopScope)
		case "session":
			return new(sessionStopScope)
		default:
			return scopeFields(k)
		}
	})
}

type OrchestrationStop struct{ orchestrationValue }
type stopRefusal struct {
	Reason       string                  `json:"reason" required:"true"`
	OfferedScope *OrchestrationStopScope `json:"offeredScope,omitempty"`
}

func (p stopRefusal) valid() bool { return validLifecycleField(p.Reason) }

type stopRequest struct {
	StopKey OperationKey           `json:"stopKey" required:"true"`
	Scope   OrchestrationStopScope `json:"scope" required:"true"`
}

func (p stopRequest) valid() bool { return p.StopKey.Valid() && p.Scope.Kind() != "" }

type stoppedMembers struct {
	StopKey  OperationKey             `json:"stopKey" required:"true"`
	Affected []OrchestrationStopScope `json:"affected" required:"true"`
}

func (p stoppedMembers) valid() bool { return p.StopKey.Valid() && len(p.Affected) > 0 }

type endedStop struct {
	Outcome OrchestrationOutcome `json:"outcome" required:"true"`
}

func (p endedStop) valid() bool { return p.Outcome.Kind() != "" }

type OrchestrationMemberStop struct {
	Scope   OrchestrationStopScope `json:"scope" required:"true"`
	Receipt OrchestrationStop      `json:"receipt" required:"true"`
}
type partialStop struct {
	MemberReceipts []OrchestrationMemberStop `json:"memberReceipts" required:"true"`
}

func (p partialStop) valid() bool { return len(p.MemberReceipts) > 0 }

type uncertainStop struct {
	StopKey OperationKey `json:"stopKey" required:"true"`
	Reason  string       `json:"reason" required:"true"`
}

func (p uncertainStop) valid() bool { return p.StopKey.Valid() && validLifecycleField(p.Reason) }
func RefusedStop(reason string, offered *OrchestrationStopScope) OrchestrationStop {
	return OrchestrationStop{orchestrationValue{"refused", &stopRefusal{reason, offered}}}
}
func RequestedStop(key OperationKey, scope OrchestrationStopScope) OrchestrationStop {
	return OrchestrationStop{orchestrationValue{"requested", &stopRequest{key, scope}}}
}
func ConfirmedStop(key OperationKey, affected []OrchestrationStopScope) OrchestrationStop {
	return OrchestrationStop{orchestrationValue{"confirmed", &stoppedMembers{key, affected}}}
}
func AlreadyEndedStop(out OrchestrationOutcome) OrchestrationStop {
	return OrchestrationStop{orchestrationValue{"already_ended", &endedStop{out}}}
}
func PartialStop(members []OrchestrationMemberStop) OrchestrationStop {
	return OrchestrationStop{orchestrationValue{"partial", &partialStop{members}}}
}
func UnresolvedStop(key OperationKey, reason string) OrchestrationStop {
	return OrchestrationStop{orchestrationValue{"unresolved", &uncertainStop{key, reason}}}
}
func (s *OrchestrationStop) UnmarshalJSON(data []byte) error {
	return s.read(data, func(k string) orchestrationPayload {
		switch k {
		case "refused":
			return new(stopRefusal)
		case "requested":
			return new(stopRequest)
		case "confirmed":
			return new(stoppedMembers)
		case "already_ended":
			return new(endedStop)
		case "partial":
			return new(partialStop)
		case "unresolved":
			return new(uncertainStop)
		default:
			return nil
		}
	})
}

func (s OrchestrationStopScope) Ref() (string, error) {
	switch p := s.fields.(type) {
	case *inputScopeFields:
		return p.Input.Ref()
	case *turnScopeFields:
		return p.Turn.Ref()
	case *taskStopScope:
		return p.Task.Ref()
	case *sessionStopScope:
		return EncodeLifecycleReference(p.Session)
	}
	return "", errOrchestration
}

func (s OrchestrationStopScope) Input() (OrchestrationSubject, bool) {
	return (OrchestrationScope{s.orchestrationValue}).Input()
}

func (s OrchestrationStopScope) Task() (OrchestrationSubject, bool) {
	p, ok := s.fields.(*taskStopScope)
	if ok {
		return p.Task, true
	}
	return OrchestrationSubject{}, false
}

func (s OrchestrationStopScope) Turn() (OrchestrationTurn, bool) {
	return (OrchestrationScope{s.orchestrationValue}).Turn()
}

func (s OrchestrationStopScope) Session() (LiveTarget, bool) {
	p, ok := s.fields.(*sessionStopScope)
	if ok {
		return p.Session, true
	}
	return LiveTarget{}, false
}

func (s OrchestrationStopScope) Owner() (host, enrollment string) {
	switch p := s.fields.(type) {
	case *inputScopeFields:
		a := p.Input.Address()
		return a.Host, a.Enrollment
	case *taskStopScope:
		a := p.Task.Address()
		return a.Host, a.Enrollment
	case *turnScopeFields:
		return p.Turn.Conversation.Host, p.Turn.Conversation.Enrollment
	case *sessionStopScope:
		return p.Session.Address.Host, p.Session.Address.Enrollment
	}
	return "", ""
}

func (s OrchestrationStop) Refusal() (string, *OrchestrationStopScope, bool) {
	p, ok := s.fields.(*stopRefusal)
	if !ok {
		return "", nil, false
	}
	return p.Reason, p.OfferedScope, true
}
func (s OrchestrationStop) Request() (OperationKey, OrchestrationStopScope, bool) {
	p, ok := s.fields.(*stopRequest)
	if !ok {
		return OperationKey{}, OrchestrationStopScope{}, false
	}
	return p.StopKey, p.Scope, true
}
func (s OrchestrationStop) Confirmed() (OperationKey, []OrchestrationStopScope, bool) {
	p, ok := s.fields.(*stoppedMembers)
	if !ok {
		return OperationKey{}, nil, false
	}
	return p.StopKey, p.Affected, true
}
func (s OrchestrationStop) Ended() (OrchestrationOutcome, bool) {
	p, ok := s.fields.(*endedStop)
	if !ok {
		return OrchestrationOutcome{}, false
	}
	return p.Outcome, true
}
func (s OrchestrationStop) Partial() []OrchestrationMemberStop {
	if p, ok := s.fields.(*partialStop); ok {
		return p.MemberReceipts
	}
	return nil
}
func (s OrchestrationStop) Unresolved() (OperationKey, string, bool) {
	p, ok := s.fields.(*uncertainStop)
	if !ok {
		return OperationKey{}, "", false
	}
	return p.StopKey, p.Reason, true
}
