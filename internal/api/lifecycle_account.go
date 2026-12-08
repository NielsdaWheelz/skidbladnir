package api

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The scope addresses the writer. Observed subscriber evidence never replaces it.
type AccountBinding struct {
	scope    string
	home     bool
	observed subscriberObservation
}

type subscriberObservation struct {
	Scope SubscriberScope `json:"scope" required:"true"`
	Tier  string          `json:"tier" required:"true"`
}

type subscriberBinding struct {
	Scope SubscriberScope `json:"scope" required:"true"`
}

type homeBinding struct {
	HomeScope string           `json:"homeScope" required:"true"`
	Observed  lifecycleVariant `json:"observed" required:"true"`
}

func BoundSubscriber(scope string) AccountBinding { return AccountBinding{scope: scope} }
func BoundOwnerHome(scope string) AccountBinding  { return AccountBinding{scope: scope, home: true} }

func (a AccountBinding) OwnerHome() bool { return a.home }

func (a AccountBinding) Scope() string { return a.scope }
func (a AccountBinding) SubscriberUnverified() bool {
	return a.home && a.observed == (subscriberObservation{})
}

func (a AccountBinding) valid() bool {
	return ValidSHA256(a.scope) && (a.observed == (subscriberObservation{}) ||
		a.home && ValidSHA256(string(a.observed.Scope)) && validLifecycleField(a.observed.Tier))
}

func (a AccountBinding) MarshalJSON() ([]byte, error) {
	if !a.valid() {
		return nil, errors.New("invalid account binding")
	}
	if !a.home {
		return encodeLifecycleVariant("subscriber", subscriberBinding{Scope: SubscriberScope(a.scope)})
	}
	observation := lifecycleVariant{Kind: "unverified", Value: []byte("{}")}
	if a.observed != (subscriberObservation{}) {
		body, err := EncodeJSON(a.observed)
		if err != nil {
			return nil, err
		}
		observation = lifecycleVariant{Kind: "verified", Value: body}
	}
	return encodeLifecycleVariant("ownerHome", homeBinding{HomeScope: a.scope, Observed: observation})
}

func (a *AccountBinding) UnmarshalJSON(data []byte) error {
	var variant lifecycleVariant
	if err := strictjson.Decode(data, &variant); err != nil {
		return err
	}
	var value AccountBinding
	switch variant.Kind {
	case "subscriber":
		var subscriber subscriberBinding
		if err := strictjson.Decode(variant.Value, &subscriber); err != nil {
			return err
		}
		value = BoundSubscriber(string(subscriber.Scope))
	case "ownerHome":
		var home homeBinding
		if err := strictjson.Decode(variant.Value, &home); err != nil {
			return err
		}
		value = BoundOwnerHome(home.HomeScope)
		switch home.Observed.Kind {
		case "unverified":
			if err := strictjson.Decode(home.Observed.Value, &struct{}{}); err != nil {
				return err
			}
		case "verified":
			if err := strictjson.Decode(home.Observed.Value, &value.observed); err != nil {
				return err
			}
			if !ValidSHA256(string(value.observed.Scope)) || !validLifecycleField(value.observed.Tier) {
				return errors.New("invalid subscriber observation")
			}
		default:
			return errors.New("invalid subscriber observation")
		}
	default:
		return errors.New("invalid account binding")
	}
	if !value.valid() {
		return errors.New("invalid account binding")
	}
	*a = value
	return nil
}
