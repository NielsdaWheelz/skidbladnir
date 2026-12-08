package sessionui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// RunManaged opens the chat directly, without a browser compositor.
func RunManaged(ctx context.Context, client *fleetclient.Client, row fleetclient.Session, input, output *os.File) error {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)
	m := &model{ctx: ctx, client: client, standalone: true, cursor: -1, ground: terminalGround(output)}
	m.initRoster()
	m.managed = m.readerForSession(&fleetclient.Row{Session: row})
	m.recapFocus = startDesktopReviewFocus(ctx, client)
	m.navOutput = &paneOutput{File: output}
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(m.navOutput), tea.WithColorProfile(m.ground.profile)).Run()
	m.recapFocus.close()
	cancel()
	m.closeReaders()
	return errors.Join(err, m.rail.err)
}
