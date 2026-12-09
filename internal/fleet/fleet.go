// Package fleet owns this installation's fleet: its identity file, membership,
// the fixed hub's authority, the fleet routes and the member's copy loop.
//
// The hub is the computer that created the fleet (bootstrap or recover). It is the
// one writer of fleet state and serves it as plain json to authenticated members;
// members copy it. Identity and hub role are constants of one serve process: a
// committed trust change or a failed write stops the service, and its supervisor
// restarts it from fleet.json.
package fleet

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

const (
	LocalAddress = "127.0.0.1:7341"
	LocalOrigin  = "http://" + LocalAddress

	maximumStateBytes = 4 << 20
	LifecycleFormat   = 3
)

type Machine struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Origin  string `json:"origin,omitempty"`
}
type Member struct {
	DeviceID string `json:"deviceId"`
	Kind     string `json:"kind"` // computer | phone
	Machine  string `json:"machine,omitempty"`
	Verifier string `json:"verifier,omitempty"` // cleared in Status
}

// AndroidPush is the public firebase client configuration the phone reads. Only
// the phone view sets it, from the accepted settings.
type AndroidPush struct {
	ID            string `json:"id"`
	ProjectID     string `json:"projectId"`
	ApplicationID string `json:"applicationId"`
	SenderID      string `json:"senderId"`
	APIKey        string `json:"apiKey"`
}
type Invitation struct {
	FleetID   string    `json:"fleetId"`
	Hub       Machine   `json:"hub"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}
type ApplyStatus struct {
	DesiredConfigRevision uint64 `json:"desiredConfigRevision"`
	AppliedConfigRevision uint64 `json:"appliedConfigRevision"`
	Status                string `json:"status"` // applied | invalid_host | pending_offline; status displays unknown when no report is available
	Reason                string `json:"reason,omitempty"`
}
type SelfReport struct {
	Origin      string      `json:"origin,omitempty"`
	Version     string      `json:"version"`
	ApplyStatus ApplyStatus `json:"application"`
}
type Application struct {
	DeviceID   string     `json:"deviceId"`
	Name       string     `json:"name"`
	SelfReport SelfReport `json:"report"`
}
type Status struct {
	Version        string        `json:"version"`
	FleetID        string        `json:"fleetId"`
	Hub            string        `json:"hub"`
	StateRevision  uint64        `json:"stateRevision"`
	ConfigRevision uint64        `json:"configRevision"`
	Members        []Member      `json:"members"`
	Applications   []Application `json:"applications"`
	Message        string        `json:"message,omitempty"`
}
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"-"`
}

func (e *Error) Error() string { return e.Message }
func conflict(message string) error {
	return &Error{Code: "FleetConflict", Message: message, Status: 409}
}

// document is fleet.json, the one machine file. Authority is present only on the
// hub; its presence is the hub role.
type machineAuthority struct {
	ID         string `json:"id" required:"true"`
	Generation string `json:"lifecycle_generation" required:"true"`
}

type document struct {
	Machine     machineAuthority `json:"machine"`
	Name        string           `json:"name"`
	LocalBearer string           `json:"localBearer"`
	Fleet       membership       `json:"fleet"`
	Applied     applied          `json:"applied"`
	Authority   *authority       `json:"authority,omitempty"`
}
type membership struct {
	DeviceID string `json:"deviceId"`
	Bearer   string `json:"bearer"`
	State    state  `json:"state"`
}

// applied is history, not a cache: a host keeps its last launchable settings when
// newly accepted ones do not resolve locally.
type applied struct {
	Settings    hostconfig.Settings `json:"settings"`
	ApplyStatus ApplyStatus         `json:"application"`
}
type authority struct {
	ParentSlot *api.ParentSlot       `json:"parentSlot,omitempty"`
	Invites    []invite              `json:"invites"`
	Reports    map[string]SelfReport `json:"reports"`
}
type invite struct {
	Verifier  string `json:"verifier"`
	ExpiresAt int64  `json:"expiresAt"`
}

// state is the one wire-and-cache type: the hub's authority, the GET /v1/fleet and
// join reply, and every member's cache. Phones receive a public view, which adds
// androidPush.
type state struct {
	FleetID        string             `json:"fleetId"`
	Hub            string             `json:"hub"`
	StateRevision  uint64             `json:"stateRevision"`
	ConfigRevision uint64             `json:"configRevision"`
	Machines       []Machine          `json:"machines"` // hub first, then join order
	AndroidPush    *AndroidPush       `json:"androidPush,omitempty"`
	Members        []Member           `json:"members,omitempty"`
	Settings       *hostconfig.Config `json:"settings,omitempty"`
}

// view returns the snapshot and response limit used by this member's client.
func (s state) view(kind string) (state, int) {
	if kind == "computer" {
		return s, maximumStateBytes
	}
	s.AndroidPush = nil
	if p := s.Settings.AndroidPush; p != nil {
		s.AndroidPush = &AndroidPush{p.ID(), p.ProjectID, p.ApplicationID, p.SenderID, p.APIKey}
	}
	s.Members, s.Settings = nil, nil
	return s, 1 << 20 // Android FleetClient's public-view limit
}

// Local is this installation's fleet as one value. ReadLocal returns it out of
// process; Service.Watch returns it in process. Same bytes, same projection.
type Local struct {
	Machine, Name, LocalBearer      string
	LifecycleGeneration             string
	FleetID, Hub, Bearer, DeviceID  string
	Machines                        []Machine // hub first, then join order
	Members                         []Member
	Settings                        hostconfig.Settings // applied on this host
	QuotaProfiles                   []api.QuotaProfile
	ConfigRevision, AppliedRevision uint64
	Push                            *hostconfig.AndroidPush // accepted android push options
}

// Computer identifies the current enrollment, independent of the machine handle.
func (l Local) Computer(handle string) string {
	for _, member := range l.Members {
		if member.Kind == "computer" && member.Machine == handle {
			return member.DeviceID
		}
	}
	return ""
}

type Target struct{ Origin, Machine, Bearer string }

// Target resolves the first matching roster entry. An unknown remote has no origin.
func (l Local) Target(handle string) Target {
	if handle != l.Machine {
		for _, m := range l.Machines {
			if m.Machine == handle {
				return l.Route(m)
			}
		}
	}
	return l.Route(Machine{Machine: handle})
}

// Route selects local loopback and its bearer for self, or this remote's origin and fleet bearer.
func (l Local) Route(m Machine) Target {
	if m.Machine == l.Machine {
		return Target{LocalOrigin, m.Machine, l.LocalBearer}
	}
	return Target{m.Origin, m.Machine, l.Bearer}
}

// ReadLocal decodes fleet.json tolerantly. serve is its only writer.
func ReadLocal(directory string) (Local, error) {
	d, err := readDocument(directory)
	if err != nil {
		return Local{}, err
	}
	return d.local(), nil
}

func readDocument(directory string) (document, error) {
	data, err := privatefile.ReadAll(filepath.Join(directory, "fleet.json"))
	if err != nil {
		return document{}, err
	}
	var d document
	if err := json.Unmarshal(data, &d); err != nil {
		return document{}, err
	}
	if _, err := machine.Parse(d.Machine.ID); err != nil || !api.ValidUUID(d.Machine.Generation) || !api.ValidEnrollment(d.Fleet.DeviceID) {
		return document{}, errors.New("invalid installed lifecycle authority")
	}
	return d, nil
}

// Resolve names against this roster, including settings written with a different case.
func (d document) defaultMachineName(name string) string {
	for _, m := range d.Fleet.State.Machines {
		if strings.EqualFold(m.Name, name) {
			return m.Name
		}
	}
	return d.Name
}

func (d document) local() Local {
	l := Local{Machine: d.Machine.ID, LifecycleGeneration: d.Machine.Generation, Name: d.Name, LocalBearer: d.LocalBearer, FleetID: d.Fleet.State.FleetID, Hub: d.Fleet.State.Hub, Bearer: d.Fleet.Bearer, DeviceID: d.Fleet.DeviceID, Machines: d.Fleet.State.Machines, Members: d.Fleet.State.Members, Settings: d.Applied.Settings}
	l.Settings.DefaultMachine = d.defaultMachineName(l.Settings.DefaultMachine)
	l.ConfigRevision = d.Fleet.State.ConfigRevision
	l.AppliedRevision = d.Applied.ApplyStatus.AppliedConfigRevision
	if d.Fleet.State.Settings != nil {
		for _, profile := range d.Fleet.State.Settings.Profiles {
			if provider := agentruntime.ConfiguredProvider(profile.Provider); provider != "" {
				l.QuotaProfiles = append(l.QuotaProfiles, api.QuotaProfile{Key: profile.Name, Label: profile.Label, Provider: provider.String()})
			}
		}
		l.Push = d.Fleet.State.Settings.AndroidPush
	}
	return l
}

// ValidID recognizes the canonical spelling of a fleet's 32-byte identity.
func ValidID(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && hex.EncodeToString(decoded) == value
}

func ValidDeviceID(value string) bool {
	return api.ValidEnrollment(value)
}

// randomID is prefix + 32 lowercase hex.
func randomID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand cannot fail
	return prefix + hex.EncodeToString(b)
}

// newBearer mints a 256-bit bearer and its sha256 verifier.
func newBearer() (bearer, verifier string) {
	credential, _ := auth.NewCredential() // crypto/rand cannot fail
	return credential.CanonicalBearer(), credential.Verifier()
}
