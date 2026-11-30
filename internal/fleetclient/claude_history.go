package fleetclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// A profile name belongs to the fleet configuration. Its Claude login can
// change on one machine independently of that login's measured quota.
type claudeBinding struct {
	api.Profile
	Account  string `json:"account,omitempty"`
	Verified bool   `json:"verified,omitempty"` // The login was readable in this observation.
}

type claudeBindings struct {
	ObservedAt time.Time       `json:"observedAt"`
	Profiles   []claudeBinding `json:"profiles"`
}

// The open browser can keep a reading even when its local disk is unwritable.
type claudeHistory struct {
	mu       sync.Mutex
	machines map[string]claudeBindings
	accounts map[string]api.ClaudeUsage
}

func (client *Client) bindingPath(machine string) string {
	return filepath.Join(claudeusage.Dir(client.directory), "machines", machine+".json")
}

func readClaudeBindings(path string) (claudeBindings, error) {
	var saved claudeBindings
	data, err := privatefile.Read(path, MaximumControlBytes)
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return saved, err
	}
	err = json.Unmarshal(data, &saved)
	return saved, err
}

func (peer ProfileUsagePeer) claudeBindings(previous []claudeBinding) []claudeBinding {
	var bindings []claudeBinding
	for _, row := range peer.Profiles {
		if row.Provider != "Claude" {
			continue
		}
		binding := claudeBinding{Profile: row.Profile}
		switch row.ReadState {
		case "ok":
			binding.Account = row.ClaudeAccount
			binding.Verified = true
		case "no_login":
			// A readable sign-out clears this home's saved account.
		case "unavailable":
			// An unreadable cache supplies no new login for this profile home.
			for _, old := range previous {
				if binding.AccountScope != "" && old.Key == binding.Key && old.AccountScope == binding.AccountScope {
					binding.Account = old.Account
					break
				}
			}
		}
		bindings = append(bindings, binding)
	}
	return bindings
}

// Both the browser and the background gateway can be first to see a reading.
func (client *Client) rememberClaudePeer(ctx context.Context, peer ProfileUsagePeer) (err error) {
	for _, reading := range peer.ClaudeAccounts {
		_, saveErr := claudeusage.Remember(ctx, client.directory, reading)
		err = errors.Join(err, saveErr)
	}
	path := client.bindingPath(peer.Machine)
	lock, lockErr := privatefile.Lock(ctx, path+".lock")
	if lockErr != nil {
		return errors.Join(err, lockErr)
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	previous, readErr := readClaudeBindings(path)
	if readErr != nil || !peer.ObservedAt.After(previous.ObservedAt) {
		return errors.Join(err, readErr)
	}
	bindings := peer.claudeBindings(previous.Profiles)
	data, encErr := json.Marshal(claudeBindings{peer.ObservedAt, bindings})
	if encErr != nil {
		return errors.Join(err, encErr)
	}
	return errors.Join(err, privatefile.WriteFile(path, data))
}

type ClaudeProfile struct {
	api.Profile
	Reading *api.ClaudeUsage
}

// KnownClaudeUsage prefers a verified local login, then agreeing verified peers.
// Without a verified login, all remembered accounts for the key must agree.
func (client *Client) KnownClaudeUsage(recent ...ProfileUsagePeer) []ClaudeProfile {
	client.mu.RLock()
	self, peers := client.self.Machine, client.peers
	client.mu.RUnlock()

	history := &client.claudeHistory
	history.mu.Lock()
	defer history.mu.Unlock()
	if history.machines == nil {
		history.machines = make(map[string]claudeBindings)
		history.accounts = make(map[string]api.ClaudeUsage)
	}

	byMachine := make(map[string]ProfileUsagePeer)
	for _, response := range recent {
		if !response.OK {
			continue
		}
		byMachine[response.Machine] = response
		for _, observed := range response.ClaudeAccounts {
			r := history.accounts[observed.Account]
			r.Merge(observed)
			history.accounts[observed.Account] = r
		}
	}
	const (
		remembered = iota + 1
		verifiedPeer
		verifiedLocal
	)
	type choice struct {
		api.Profile
		account  string
		priority int
	}
	byKey := make(map[string]*choice)
	var ordered []*choice
	for _, source := range peers {
		bindings := history.machines[source.Machine]
		if saved, err := readClaudeBindings(client.bindingPath(source.Machine)); err == nil && saved.ObservedAt.After(bindings.ObservedAt) {
			bindings = saved
		}
		response, currentRead := byMachine[source.Machine]
		if currentRead && response.ObservedAt.After(bindings.ObservedAt) {
			bindings = claudeBindings{response.ObservedAt, response.claudeBindings(bindings.Profiles)}
		}
		history.machines[source.Machine] = bindings
		for _, binding := range bindings.Profiles {
			current := byKey[binding.Key]
			if current == nil {
				current = &choice{Profile: binding.Profile}
				byKey[binding.Key] = current
				ordered = append(ordered, current)
			}
			if source.Machine == self {
				current.Profile = binding.Profile
			}
			if binding.Account == "" {
				continue
			}
			priority := remembered
			if currentRead && binding.Verified {
				priority = verifiedPeer
				if source.Machine == self {
					priority = verifiedLocal
				}
			}
			switch {
			case priority > current.priority:
				current.account, current.priority = binding.Account, priority
			case priority == current.priority && binding.Account != current.account:
				// A disagreement stays unresolved until a higher priority wins.
				current.account = ""
			}
		}
	}
	rows := make([]ClaudeProfile, 0, len(ordered))
	loaded := make(map[string]bool)
	for _, chosen := range ordered {
		row := ClaudeProfile{Profile: chosen.Profile}
		if account := chosen.account; account != "" {
			record := history.accounts[account]
			if !loaded[account] {
				loaded[account] = true
				if saved, err := claudeusage.Load(client.directory, account); err == nil {
					record.Merge(saved)
					history.accounts[account] = record
				}
			}
			if record.HasReading() {
				row.Reading = &record
			}
		}
		rows = append(rows, row)
	}
	return rows
}
