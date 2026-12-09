package api

import (
	"encoding/json"
	"errors"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"path/filepath"
	"strings"
)

const CheckoutProtocol = "checkout/2"

// CheckoutKey identifies one observed Git subject, including a branch whose
// tip happens to equal another branch's. Detached HEAD has no branch,
// and an unborn branch has no object ID.
type CheckoutKey struct {
	Worktree string `json:"worktree" required:"true"`
	GitDir   string `json:"gitDir" required:"true"`
	Branch   string `json:"branch" required:"true"`
	Head     string `json:"head" required:"true"`
}

func (k CheckoutKey) Valid() bool {
	return filepath.IsAbs(k.Worktree) && filepath.IsAbs(k.GitDir) &&
		(((len(k.Head) == 40 || len(k.Head) == 64) && strings.Trim(k.Head, "0123456789abcdef") == "") || k.Head == "" && k.Branch != "")
}

type CheckoutEnvelope struct {
	Incarnation StoreIncarnation `json:"incarnation" required:"true"`
	Target      LiveTarget       `json:"target" required:"true"`
	Request     json.RawMessage  `json:"request" required:"true"`
}

type CheckoutReadRequest struct {
	Kind string       `json:"kind" required:"true"`
	Key  *CheckoutKey `json:"key,omitempty"`
}

// A key is absent on core and required on every keyed request. RawMessage
// distinguishes omission from an explicit null without guessing the variant.
func (r *CheckoutReadRequest) UnmarshalJSON(data []byte) error {
	var in struct {
		Kind string          `json:"kind" required:"true"`
		Key  json.RawMessage `json:"key,omitempty"`
	}
	if err := strictjson.Decode(data, &in); err != nil {
		return err
	}
	decoded := CheckoutReadRequest{Kind: in.Kind}
	if len(in.Key) > 0 {
		var key CheckoutKey
		if err := strictjson.Decode(in.Key, &key); err != nil {
			return err
		}
		decoded.Key = &key
	}
	if !decoded.Valid() {
		return errors.New("invalid checkout read")
	}
	*r = decoded
	return nil
}

func (r CheckoutReadRequest) Valid() bool {
	switch r.Kind {
	case "core":
		return r.Key == nil
	case "detail", "sharing", "review":
		return r.Key != nil && r.Key.Valid()
	}
	return false
}
