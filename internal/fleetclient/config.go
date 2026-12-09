package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
)

var errConfiguration = errors.New("fleet state is invalid or unavailable; check skid status")
var errOutputLimit = errors.New("output limit")

type peer struct {
	Label             string
	enrollment, route string
	fleet.Target
}

// Open reads this installation's fleet from its state directory.
func Open(directory string) (*Client, error) {
	local, err := fleet.ReadLocal(directory)
	if err != nil {
		return nil, errConfiguration
	}
	return New(directory, local), nil
}

// New routes by local without reading the state directory; Refresh reads it.
func New(directory string, local fleet.Local) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	transport.Proxy = nil
	client := &Client{directory: directory, http: &http.Client{Transport: transport, Timeout: Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	client.Adopt(local)
	return client
}

// Adopt builds a new roster for each publication. Readers may keep the preceding roster.
func (client *Client) Adopt(local fleet.Local) {
	peers := make([]peer, 0, len(local.Machines))
	first := make(map[string]int, len(local.Machines))
	enrollments := make(map[string]string, len(local.Members))
	for _, member := range local.Members {
		if member.Kind == "computer" && enrollments[member.Machine] == "" {
			enrollments[member.Machine] = member.DeviceID
		}
	}
	var hub fleet.Target
	defaultMachine := Machine{local.Name, local.Machine}
	for index, m := range local.Machines {
		target := local.Route(m)
		if previous, ok := first[m.Machine]; ok {
			target = peers[previous].Target
		} else {
			first[m.Machine] = index
		}
		peers = append(peers, peer{Label: m.Name, Target: target, enrollment: enrollments[m.Machine]})
		if m.Machine == local.Hub {
			hub = target
		}
		if m.Name == local.Settings.DefaultMachine {
			defaultMachine = Machine{m.Name, m.Machine}
		}
	}
	client.mu.Lock()
	client.routeGeneration++
	generation := strconv.FormatUint(client.routeGeneration, 10)
	for i := range peers {
		next := &peers[i]
		next.route = generation
		if previous, ok := client.firstByMachine[next.Machine]; ok {
			old := client.peers[previous]
			if next.Target == old.Target && next.enrollment == old.enrollment && local.FleetID == client.quotaLocal.FleetID {
				next.route = old.route
			}
		}
	}
	client.peers, client.firstByMachine = peers, first
	client.quotaLocal = local
	client.defaultMachine, client.editor, client.hub, client.self = defaultMachine, local.Settings.Editor, hub, local.Target(local.Machine)
	client.mu.Unlock()
}

// Refresh adopts the installed service's current fleet file; it never writes host state.
func (client *Client) Refresh() error {
	// Keep file reads and their publications in the same order.
	client.refreshMu.Lock()
	defer client.refreshMu.Unlock()
	local, err := fleet.ReadLocal(client.directory)
	if err != nil {
		return errConfiguration
	}
	client.Adopt(local)
	return nil
}

// Apply asks the installed service to apply the hub's human configuration.
func (client *Client) Apply(ctx context.Context) error {
	client.mu.RLock()
	self := client.self
	client.mu.RUnlock()
	return fleet.Call(ctx, self, http.MethodPost, "/v1/local/apply", nil, nil)
}

// peerSnapshot returns a read-only roster. Its string-valued routes never change after publication.
func (client *Client) peerSnapshot() []peer {
	client.mu.RLock()
	defer client.mu.RUnlock()
	return client.peers
}

type Machine struct{ Label, Handle string }

func (client *Client) Machines() []Machine {
	peers := client.peerSnapshot()
	result := make([]Machine, 0, len(peers))
	for _, target := range peers {
		result = append(result, Machine{target.Label, target.Machine})
	}
	return result
}
func (client *Client) DefaultMachine() Machine {
	client.mu.RLock()
	defer client.mu.RUnlock()
	return client.defaultMachine
}

// Editor returns config.yaml's editor command, "" when unset.
func (client *Client) Editor() string {
	client.mu.RLock()
	defer client.mu.RUnlock()
	return client.editor
}

// Self returns this browser's machine handle.
func (client *Client) Self() string {
	client.mu.RLock()
	defer client.mu.RUnlock()
	return client.self.Machine
}

func (client *Client) StateDirectory() string { return client.directory }
