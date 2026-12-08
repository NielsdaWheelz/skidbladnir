package api

import (
	"errors"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type ExtraDirectoryCapability string

const (
	ExtraDirectoriesAllowed     ExtraDirectoryCapability = "allowed"
	ExtraDirectoriesNative      ExtraDirectoryCapability = "native_interface"
	ExtraDirectoriesUnqualified ExtraDirectoryCapability = "provider_unqualified"
)

type unavailableDirectories struct {
	Reason string `json:"reason" required:"true"`
}

func (c ExtraDirectoryCapability) Allowed() bool { return c == ExtraDirectoriesAllowed }

func (c ExtraDirectoryCapability) UnavailableReason() string {
	if c.Allowed() {
		return ""
	}
	return string(c)
}

func (c ExtraDirectoryCapability) MarshalJSON() ([]byte, error) {
	switch c {
	case ExtraDirectoriesAllowed:
		return encodeLifecycleVariant("allowed", struct{}{})
	case ExtraDirectoriesNative, ExtraDirectoriesUnqualified:
		return encodeLifecycleVariant("unavailable", unavailableDirectories{Reason: string(c)})
	default:
		return nil, errors.New("invalid additional-directory capability")
	}
}

func (c *ExtraDirectoryCapability) UnmarshalJSON(data []byte) error {
	var v lifecycleVariant
	if err := strictjson.Decode(data, &v); err != nil {
		return err
	}
	switch v.Kind {
	case "allowed":
		if err := strictjson.Decode(v.Value, &struct{}{}); err != nil {
			return err
		}
		*c = ExtraDirectoriesAllowed
	case "unavailable":
		var x unavailableDirectories
		if err := strictjson.Decode(v.Value, &x); err != nil {
			return err
		}
		reason := ExtraDirectoryCapability(x.Reason)
		if reason != ExtraDirectoriesNative && reason != ExtraDirectoriesUnqualified {
			return errors.New("invalid additional-directory reason")
		}
		*c = reason
	default:
		return errors.New("invalid additional-directory capability")
	}
	return nil
}

type LaunchAccessPolicy string

const (
	AccessProviderSettings LaunchAccessPolicy = "provider_settings"
	AccessSandboxedReview  LaunchAccessPolicy = "sandboxed_review"
)

type LaunchAccess struct {
	levels []string
	policy LaunchAccessPolicy
}

type selectableAccess struct {
	Levels []string `json:"levels" required:"true"`
}

type fixedAccess struct {
	Policy LaunchAccessPolicy `json:"policy" required:"true"`
}

func SelectableLaunchAccess(levels []string) LaunchAccess {
	return LaunchAccess{levels: slices.Clone(levels)}
}

func FixedLaunchAccess(policy LaunchAccessPolicy) LaunchAccess {
	return LaunchAccess{policy: policy}
}

func (a LaunchAccess) Levels() []string                { return slices.Clone(a.levels) }
func (a LaunchAccess) FixedPolicy() LaunchAccessPolicy { return a.policy }

func (a LaunchAccess) MarshalJSON() ([]byte, error) {
	switch {
	case a.validLevels():
		return encodeLifecycleVariant("selectable", selectableAccess{Levels: a.levels})
	case a.policy == AccessProviderSettings || a.policy == AccessSandboxedReview:
		return encodeLifecycleVariant("fixed", fixedAccess{Policy: a.policy})
	default:
		return nil, errors.New("invalid launch access")
	}
}

func (a *LaunchAccess) UnmarshalJSON(data []byte) error {
	var v lifecycleVariant
	if err := strictjson.Decode(data, &v); err != nil {
		return err
	}
	switch v.Kind {
	case "selectable":
		var x selectableAccess
		if err := strictjson.Decode(v.Value, &x); err != nil {
			return err
		}
		value := LaunchAccess{levels: x.Levels}
		if !value.validLevels() {
			return errors.New("invalid selectable launch levels")
		}
		*a = value
	case "fixed":
		var x fixedAccess
		if err := strictjson.Decode(v.Value, &x); err != nil {
			return err
		}
		if x.Policy != AccessProviderSettings && x.Policy != AccessSandboxedReview {
			return errors.New("invalid fixed launch policy")
		}
		*a = FixedLaunchAccess(x.Policy)
	default:
		return errors.New("invalid launch access")
	}
	return nil
}

func (a LaunchAccess) validLevels() bool {
	return len(a.levels) > 0 && len(a.levels) <= len(PermissionLabels) &&
		slices.Equal(a.levels, PermissionLabels[:len(a.levels)])
}
