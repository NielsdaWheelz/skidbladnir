package sessionui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// One detail lookup belongs to one visible seat and one summary observation.
// Its entry also remembers a failed attempt until the next observation.
type bankRead struct {
	summary    usageProfile
	cancel     context.CancelFunc
	detail     api.UsageDetail
	receivedAt time.Time
}

type bankReadMsg struct {
	target     quotaTarget
	read       *bankRead
	detail     api.UsageDetail
	failure    *fleetclient.Failure
	receivedAt time.Time
}

func (m *model) reconcileBankReads(wanted []quotaChoice) tea.Cmd {
	for target, read := range m.bankReads {
		if !slices.ContainsFunc(wanted, func(source quotaChoice) bool {
			return source.quotaTarget == target && source.sample == read.summary
		}) {
			read.cancel()
			delete(m.bankReads, target)
		}
	}

	var commands []tea.Cmd
	for _, source := range wanted {
		target := source.quotaTarget
		if m.bankReads[target] != nil {
			continue
		}
		if m.bankReads == nil {
			m.bankReads = make(map[quotaTarget]*bankRead)
		}
		ctx, cancel := context.WithCancel(m.ctx)
		read := &bankRead{summary: source.sample, cancel: cancel}
		m.bankReads[target] = read
		client := m.client
		commands = append(commands, func() tea.Msg {
			defer cancel()
			detail, failure := client.UsageDetail(ctx, target.machine, target.key)
			return bankReadMsg{target, read, detail, failure, time.Now()}
		})
	}
	return tea.Batch(commands...)
}
