package api

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type CreateCommand interface{ createCommand() }

type ShellCreate struct {
	CWD       string          `json:"cwd"`
	Name      string          `json:"name,omitempty"`
	Group     string          `json:"group,omitempty"`
	Placement *ChildAdmission `json:"child,omitempty"`
}

type ShellFromCreate struct {
	Source LiveTarget `json:"source" required:"true"`
}

// AsideCreate is recorded by the aside service after its input is sealed.
// The regular launch endpoint does not admit it.
type AsideCreate struct {
	Launch ReviewAsideLaunch `json:"launch" required:"true"`
}

type AgentCreate struct {
	Options   AgentLaunchRequest `json:"options" required:"true"`
	Placement *ChildAdmission    `json:"child,omitempty"`
}

type ResumeCreate struct {
	Saved     SavedAddress       `json:"saved" required:"true"`
	Options   AgentLaunchRequest `json:"options" required:"true"`
	Placement *ChildAdmission    `json:"child,omitempty"`
}

type ExactResumeCreate struct {
	Prior    OperationKey     `json:"prior" required:"true"`
	Expected SavedAddress     `json:"expected" required:"true"`
	RunAs    *LaunchAuthority `json:"runAs,omitempty"`
}

// ResolveRecoveryCreate selects a conversation. The slot, not the request,
// supplies account and destination. An explicit choice can use the current
// native profile when the original launch settings were never observed.
type ResolveRecoveryCreate struct {
	UseProfileSettings bool              `json:"useProfileSettings,omitempty"`
	SessionID          RecoverySessionID `json:"sessionId" required:"true"`
	ExpectedRevision   int64             `json:"expectedRevision" required:"true"`
	Saved              SavedAddress      `json:"saved" required:"true"`
}

func (c ResolveRecoveryCreate) Valid() bool {
	return c.SessionID.Valid() && c.ExpectedRevision > 0 && c.Saved.Valid()
}

func (ShellCreate) createCommand()           {}
func (ShellFromCreate) createCommand()       {}
func (AsideCreate) createCommand()           {}
func (AgentCreate) createCommand()           {}
func (ResumeCreate) createCommand()          {}
func (ExactResumeCreate) createCommand()     {}
func (ResolveRecoveryCreate) createCommand() {}

func DecodeCreateCommand(data []byte) (CreateCommand, error) {
	var tagged lifecycleVariant
	if err := strictjson.Decode(data, &tagged); err != nil {
		return nil, err
	}
	switch tagged.Kind {
	case "shell":
		var command ShellCreate
		err := strictjson.Decode(tagged.Value, &command)
		return command, err
	case "shell_from":
		var command ShellFromCreate
		err := strictjson.Decode(tagged.Value, &command)
		return command, err
	case "aside":
		var command AsideCreate
		err := strictjson.Decode(tagged.Value, &command)
		return command, err
	case "agent":
		var wire lifecycleAgentCreate
		if err := strictjson.Decode(tagged.Value, &wire); err != nil {
			return nil, err
		}
		options, err := wire.Options.request()
		return AgentCreate{Options: options, Placement: wire.Placement}, err
	case "resume":
		var wire lifecycleResumeCreate
		if err := strictjson.Decode(tagged.Value, &wire); err != nil {
			return nil, err
		}
		options, err := wire.Options.request()
		if options.Profile == "" {
			return nil, errLaunchSelection
		}
		return ResumeCreate{Saved: wire.Saved, Options: options, Placement: wire.Placement}, err
	case "resume_exact":
		var command ExactResumeCreate
		err := strictjson.Decode(tagged.Value, &command)
		return command, err
	case "resolve_recovery":
		var command ResolveRecoveryCreate
		if err := strictjson.Decode(tagged.Value, &command); err != nil {
			return nil, err
		}
		if !command.Valid() {
			return nil, errLaunchSelection
		}
		return command, nil
	default:
		return nil, errors.New("invalid create command")
	}
}

func EncodeCreateCommand(command CreateCommand) ([]byte, error) {
	switch c := NormalizeCreateCommand(command).(type) {
	case ShellCreate:
		return encodeLifecycleVariant("shell", c)
	case ShellFromCreate:
		return encodeLifecycleVariant("shell_from", c)
	case AsideCreate:
		return encodeLifecycleVariant("aside", c)
	case AgentCreate:
		options, err := lifecycleOptions(c.Options)
		if err != nil {
			return nil, err
		}
		return encodeLifecycleVariant("agent", lifecycleAgentCreate{Options: options, Placement: c.Placement})
	case ResumeCreate:
		if c.Options.Profile == "" {
			return nil, errLaunchSelection
		}
		options, err := lifecycleOptions(c.Options)
		if err != nil {
			return nil, err
		}
		return encodeLifecycleVariant("resume", lifecycleResumeCreate{Saved: c.Saved, Options: options, Placement: c.Placement})
	case ExactResumeCreate:
		return encodeLifecycleVariant("resume_exact", c)
	case ResolveRecoveryCreate:
		if !c.Valid() {
			return nil, errLaunchSelection
		}
		return encodeLifecycleVariant("resolve_recovery", c)
	default:
		return nil, errors.New("invalid create command")
	}
}

// NormalizeCreateCommand encodes implied defaults once. A nil model or
// effort stays nil, requesting that the host resolve it at dispatch.
func NormalizeCreateCommand(command CreateCommand) CreateCommand {
	switch c := command.(type) {
	case ShellCreate:
		if c.CWD == "" {
			c.CWD = "~"
		}
		return c
	case AgentCreate:
		if c.Options.Group != nil && *c.Options.Group == "" {
			c.Options.Group = nil
		}
		return c
	case ResumeCreate:
		if c.Options.Group != nil && *c.Options.Group == "" {
			c.Options.Group = nil
		}
		return c
	default:
		return command
	}
}

const LaunchWriterInUse = "writer_in_use"

type LaunchPhase string

const (
	LaunchReserved    LaunchPhase = "reserved"
	LaunchDispatching LaunchPhase = "dispatching"
	LaunchOpened      LaunchPhase = "opened"
	LaunchCanceled    LaunchPhase = "canceled"
	LaunchRefused     LaunchPhase = "refused"
	LaunchPartial     LaunchPhase = "partial"
	LaunchEnded       LaunchPhase = "ended"
	LaunchUnresolved  LaunchPhase = "unresolved"
)

func ManagedLaunchInputKey(launch OperationKey) OperationKey {
	return OperationKey{Incarnation: launch.Incarnation, ID: WorkflowID("managed first input", launch.String())}
}

type LifecycleLaunchReceipt struct {
	Saved      *SavedAddress         `json:"saved,omitempty"`
	FirstInput *OrchestrationReceipt `json:"firstInput,omitempty"`
	Operation  OperationKey          `json:"operation"`
	Phase      LaunchPhase           `json:"phase"`
	Target     *LiveTarget           `json:"target,omitempty"`
	Reason     string                `json:"reason,omitempty"`
	Effects    *AgentLaunchReceipt   `json:"effects,omitempty"`
	Admission  string                `json:"admission,omitempty"`
	Placement  *ChildAdmission       `json:"placement,omitempty"`
	NativeFork string                `json:"nativeFork,omitempty"`
	Custody    string                `json:"custody,omitempty"`
}

// ConfirmsNativeOpen binds the terminal open action to the exact owned pane.
func (r LifecycleLaunchReceipt) ConfirmsNativeOpen() bool {
	e := r.Effects
	if r.Target == nil || e == nil || e.Target == nil || e.Open == nil {
		return false
	}
	owned, ok := r.Target.Binding.(OwnedBinding)
	return ok && e.Open.Kind == "terminal" && e.Open.PaneID == owned.Pane && e.Open.Generation == owned.Generation &&
		NewOwnedBinding(*e.Target, owned.Generation) == owned
}
