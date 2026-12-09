package api

// The lifecycle receipt names the live instance. The saved address comes
// from the proven birth and remains usable after that instance exits.
type OrchestrationBirth struct {
	Receipt LifecycleLaunchReceipt `json:"receipt" required:"true"`
	Saved   *SavedAddress          `json:"saved,omitempty"`
}
type OrchestrationStart struct{ orchestrationValue }
type launchOnly struct {
	Launch OrchestrationBirth `json:"launch" required:"true"`
}
type promptedLaunch struct {
	Launch     OrchestrationBirth   `json:"launch" required:"true"`
	FirstInput OrchestrationReceipt `json:"firstInput" required:"true"`
}
type delegatedLaunch struct {
	Launch     OrchestrationBirth   `json:"launch" required:"true"`
	FirstInput OrchestrationReceipt `json:"firstInput" required:"true"`
	TaskRef    OrchestrationSubject `json:"taskRef" required:"true"`
}

func (p OrchestrationBirth) valid() bool {
	r := p.Receipt
	if !r.Operation.Valid() {
		return false
	}
	if p.Saved != nil {
		if r.Target == nil || !r.Target.Valid() || r.Target.Address.Host != p.Saved.Host || r.Target.Address.Enrollment != p.Saved.Enrollment {
			return false
		}
		if _, err := EncodeLifecycleReference(*p.Saved); err != nil {
			return false
		}
	}
	switch r.Phase {
	case LaunchOpened:
		return p.Saved != nil
	case LaunchReserved, LaunchDispatching, LaunchCanceled, LaunchRefused, LaunchPartial, LaunchEnded, LaunchUnresolved:
		return true
	default:
		return false
	}
}
func (p launchOnly) valid() bool { return p.Launch.valid() }
func (p promptedLaunch) valid() bool {
	return p.Launch.valid() && p.Launch.Saved != nil && p.FirstInput.Subject.Kind() == "input" && p.FirstInput.valid() && *p.Launch.Saved == p.FirstInput.Subject.Address()
}
func (p delegatedLaunch) valid() bool {
	return (promptedLaunch{p.Launch, p.FirstInput}).valid() && p.TaskRef.Kind() == "task" && p.TaskRef.Valid()
}
func LaunchOnly(r OrchestrationBirth) OrchestrationStart {
	return OrchestrationStart{orchestrationValue{"launch_only", &launchOnly{r}}}
}
func PromptedStart(r OrchestrationBirth, input OrchestrationReceipt) OrchestrationStart {
	return OrchestrationStart{orchestrationValue{"prompted", &promptedLaunch{r, input}}}
}
func DelegatedStart(r OrchestrationBirth, input OrchestrationReceipt, task OrchestrationSubject) OrchestrationStart {
	return OrchestrationStart{orchestrationValue{"delegated", &delegatedLaunch{r, input, task}}}
}
func (s *OrchestrationStart) UnmarshalJSON(data []byte) error {
	return s.read(data, func(k string) orchestrationPayload {
		switch k {
		case "launch_only":
			return new(launchOnly)
		case "prompted":
			return new(promptedLaunch)
		case "delegated":
			return new(delegatedLaunch)
		default:
			return nil
		}
	})
}

func (s OrchestrationStart) Birth() OrchestrationBirth {
	switch p := s.fields.(type) {
	case *launchOnly:
		return p.Launch
	case *promptedLaunch:
		return p.Launch
	case *delegatedLaunch:
		return p.Launch
	}
	return OrchestrationBirth{}
}

func (s OrchestrationStart) FirstInput() (OrchestrationReceipt, bool) {
	switch p := s.fields.(type) {
	case *promptedLaunch:
		return p.FirstInput, true
	case *delegatedLaunch:
		return p.FirstInput, true
	}
	return OrchestrationReceipt{}, false
}

func (s OrchestrationStart) Task() (OrchestrationSubject, bool) {
	if p, ok := s.fields.(*delegatedLaunch); ok {
		return p.TaskRef, true
	}
	return OrchestrationSubject{}, false
}
