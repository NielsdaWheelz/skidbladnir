package api

// A parent endpoint is bound to the exact host store as well as its runtime.
type ParentEndpoint struct {
	Target      LiveTarget       `json:"target" required:"true"`
	Incarnation StoreIncarnation `json:"incarnation" required:"true"`
}

func (p ParentEndpoint) Valid() bool { return p.Target.Valid() && ValidUUID(string(p.Incarnation)) }

type ParentBinding struct {
	Ended    bool            `json:"ended,omitempty"`
	Child    ParentEndpoint  `json:"child" required:"true"`
	Parent   *ParentEndpoint `json:"parent" required:"true"`
	Revision string          `json:"revision" required:"true"`
}

type ReparentRequest struct {
	Hub      HostCapabilities `json:"hub" required:"true"`
	Fleet    string           `json:"fleet" required:"true"`
	Expected ParentBinding    `json:"expected" required:"true"`
	Next     *ParentEndpoint  `json:"next" required:"true"`
}

type ReparentReceipt struct {
	Hub        HostCapabilities `json:"hub" required:"true"`
	Operation  OperationKey     `json:"operation" required:"true"`
	Request    ReparentRequest  `json:"request" required:"true"`
	Phase      string           `json:"phase" required:"true"`
	Reason     string           `json:"reason,omitempty"`
	Historical bool             `json:"historical,omitempty"`
}

func (r ReparentRequest) Members() []ParentEndpoint {
	result := []ParentEndpoint{r.Expected.Child}
	if p := r.Expected.Parent; p != nil {
		result = append(result, *p)
	}
	if p := r.Next; p != nil {
		result = append(result, *p)
	}
	return result
}

func (r ReparentRequest) Valid() bool {
	if r.Expected.Ended || !ValidSHA256(r.Fleet) || r.Hub.Protocol != LifecycleProtocol || !validHostAddress(r.Hub.Enrollment, r.Hub.Host) || !ValidUUID(string(r.Hub.StoreIncarnation)) || len(r.Expected.Revision) == 0 || len(r.Expected.Revision) > 256 || r.Expected.Parent == nil && r.Next == nil {
		return false
	}
	seen := map[LiveAddress]bool{}
	for _, p := range r.Members() {
		if !p.Valid() || seen[p.Target.Address] {
			return false
		}
		seen[p.Target.Address] = true
	}
	return true
}

type ReparentParticipant struct {
	Grant  ReparentReceipt `json:"grant" required:"true"`
	Member ParentEndpoint  `json:"member" required:"true"`
}

type ReparentAck struct {
	Operation OperationKey   `json:"operation" required:"true"`
	Member    ParentEndpoint `json:"member" required:"true"`
	Phase     string         `json:"phase" required:"true"`
}

// The child publishes its exact ended binding and current incoming edge. An
// older writer's exit or a former parent cannot retire this registration.
type MovedExit struct {
	CanRetire bool          `json:"canRetire,omitempty"`
	Binding   ParentBinding `json:"binding" required:"true"`
	ExitProof string        `json:"exitProof" required:"true"`
}
