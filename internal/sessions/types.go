package sessions

import (
	"context"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/catalog"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type Config struct {
	NewThreadMaxPermission string
	WorkerExecutable       string
	LaunchRouter           string
	TmuxPath               string
	ShellPath              string // a hostconfig.Resolve shell; sessions trusts it
	SocketName             string
	Workdir                *workdir.Service
	Profiles               []agentruntime.Profile
	Machine                machine.Handle
	CheckpointPath         string
}

type TerminalInput struct {
	nativeFirstInput bool
	// Reviewed shells validate their offer immediately before birth and reserve first input.
	BeforeBirth                                 func(context.Context) error `json:"-"`
	NativeProfile, ExpectedAccount              string
	Model, Effort                               *string
	CWD, OptionalTmuxName, Admission, Objective string
	Parent                                      *api.SessionRef
	Group                                       group.Label
}

type createInput struct {
	TerminalInput
	Profile          string
	Model, Effort    *string
	Worker           *workerLaunch
	launchPermit     *LifecycleLaunchPermit
	nativeGeneration string
	holdInput        bool
	nativeLaunch     string // a qualified assignment command replaces the ordinary native launch
}

type workerLaunch struct {
	AutomaticTitle                         bool
	SideChatFrom                           *api.ReviewSideChatFrom
	SwitchThread                           string
	ForkNative, ForkTurn                   string
	Key                                    []byte
	LaunchID, ResumeThread, ProfileCommand string
	RestoreArchive                         string
	RetainedAccount                        string
	NewThreadPermission                    string
	CheckpointClaim                        string
}

type SetGroupInput struct {
	TmuxID        string
	IdentityToken string
	Group         group.Label
}

type KillInput struct {
	Managed       *api.PeerForeground
	CloseID       string
	TmuxID        string
	IdentityToken string
}

type Naming struct {
	Mode api.NameMode
	Name string
}
type RenameInput struct {
	TmuxID         string
	IdentityToken  string
	ExpectedNaming Naming
	Naming         Naming
}

type Session struct {
	ConversationID      string
	ConversationAccount string
	family              sessionFamily
	directRoot          string
	directPID           int // observed root of an ordinary pane on the admitted tmux server
	activeRawOwner      *tmuxclient.RawOwner
	RawPanes            []api.RawPane
	foreground          *processinfo.Observation
	foregroundFailed    bool
	TmuxID              string
	ActivePaneID        string
	TmuxName            string
	NameMode            api.NameMode
	IdentityToken       string
	LaunchProfile       agentruntime.ProfileKey
	Agent               *agentruntime.Agent
	Selection           sessionselection.Selection
	AgentLabel          string             // configured label in the settings that attributed Agent.Profile
	TerminalStatus      api.TerminalStatus // zero (invalid) until agentcontrol observes the session
	Connection          *api.Connection
	Objective           string
	Group               group.Label
	Character           catalog.Entry
	CWD                 string
	ActiveCommand       string
	AttachedClients     int
	Parent              *api.SessionRef
	ParentRevision      string
	ParentUnresolved    bool
	Previous            []api.SessionRef

	ManagedCloseUnqualified bool
}

// Open describes the surface this captured session owns. An identified agent
// opens only its own pane; an unrelated owned shell cannot admit that agent.
func (session Session) Open() api.SessionOpen {
	open := api.SessionOpen{Kind: "external"}
	switch {
	case session.ConversationID != "":
		open = api.SessionOpen{Kind: "managed", Target: &api.Target{ConversationID: session.ConversationID}}
	case session.Agent != nil && session.Agent.WorkerSocket != "":
		open = api.SessionOpen{Kind: "managed", Target: &api.Target{TmuxID: session.TmuxID, IdentityToken: session.IdentityToken, PaneID: session.ActivePaneID}}
	case session.Agent != nil && session.directPID == 0:
		for _, p := range session.RawPanes {
			if p.PaneID == session.ActivePaneID {
				open = api.SessionOpen{Kind: "terminal", PaneID: p.PaneID, Generation: p.Generation}
				break
			}
		}
	case len(session.RawPanes) == 1:
		pane := session.RawPanes[0]
		open = api.SessionOpen{Kind: "terminal", PaneID: pane.PaneID, Generation: pane.Generation}
	case len(session.RawPanes) > 1:
		open = api.SessionOpen{Kind: "choosePane"}
	case session.directPID > 0:
		open = api.SessionOpen{Kind: "direct", Target: &api.Target{Root: session.directRoot, TmuxID: session.TmuxID, IdentityToken: session.IdentityToken, PaneID: session.ActivePaneID}}
	}
	return open
}

// ForegroundFailed reports that this sample could not identify the pane's
// foreground process. Agent and Connection are then unknown, not absent.
func (session Session) ForegroundFailed() bool { return session.foregroundFailed }

type Inventory struct {
	TerminalUnavailable bool
	ObservedAt          time.Time
	Sessions            []Session
	Profiles            []agentruntime.Profile // the one settings snapshot every LaunchProfile and Agent.Profile names
	Recovery            api.Recovery
	Server              tmuxclient.ServerIdentity // the one admitted lifetime, including an empty managed server
}

type ObservedSession struct {
	ObservedAt time.Time
	Session    Session
}

// Target retains the exact terminal once creation has observed it, even if final confirmation fails.
func (created *ObservedSession) Target() *api.Target {
	s := &created.Session
	if s.TmuxID == "" || s.IdentityToken == "" || s.ActivePaneID == "" {
		return nil
	}
	return &api.Target{TmuxID: s.TmuxID, IdentityToken: s.IdentityToken, PaneID: s.ActivePaneID}
}

type ErrorCode string

const (
	ErrorWorkingDirectoryInvalid         ErrorCode = "WorkingDirectoryInvalid"
	ErrorWorkingDirectoryUnavailable     ErrorCode = "WorkingDirectoryUnavailable"
	ErrorProfileUnknown                  ErrorCode = "ProfileUnknown"
	ErrorLaunchOptionsInvalid            ErrorCode = "LaunchOptionsInvalid"
	ErrorSessionNameInvalid              ErrorCode = "SessionNameInvalid"
	ErrorObjectiveInvalid                ErrorCode = "ObjectiveInvalid"
	ErrorSessionNameChanged              ErrorCode = "SessionNameChanged"
	ErrorSessionNameConflict             ErrorCode = "SessionNameConflict"
	ErrorSessionNotFound                 ErrorCode = "SessionNotFound"
	ErrorSessionIdentityMismatch         ErrorCode = "SessionIdentityMismatch"
	ErrorTerminalCloseRequiresSinglePane ErrorCode = "TerminalCloseRequiresSinglePane"
	ErrorTerminalServiceUnavailable      ErrorCode = "TerminalServiceUnavailable"
)

type Error struct {
	Code    ErrorCode
	Message string
}

func (err *Error) Error() string { return err.Message }
