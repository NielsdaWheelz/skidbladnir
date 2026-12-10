package tmux

import (
	"bufio"
	"context"
	"sync"
	"time"
)

// WatchProgramStatus wakes the same inventory for ordinary and owned panes.
// It never attaches a viewer or starts a server. Reconnection also wakes the
// inventory, after the server has installed the subscription.
func (client Client) WatchProgramStatus(ctx context.Context, started, changed chan<- struct{}, report func(string)) {
	var workers, starting sync.WaitGroup
	starting.Add(2)
	for _, source := range []Client{client, client.rawServer()} {
		workers.Go(func() {
			var first sync.Once
			var previous string
			check := func() {
				read, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				status, err := source.codexServer(read, false)
				if err != nil {
					status = err.Error()
				}
				if status != previous && ctx.Err() == nil {
					report(status)
					previous = status
				}
			}
			defer first.Do(starting.Done)
			delay := 200 * time.Millisecond
			for ctx.Err() == nil {
				subscribed := false
				source.watchProgramStatus(ctx, func() {
					if !subscribed {
						check()
						subscribed = true
						first.Do(starting.Done)
					}
					delay = 200 * time.Millisecond
					select {
					case changed <- struct{}{}:
					default:
					}
				})
				if !subscribed {
					check()
					first.Do(starting.Done) // an absent or older server may have no watch
				}
				select {
				case <-ctx.Done():
				case <-time.After(delay):
				}
				delay = min(2*delay, 2*time.Second)
			}
		})
	}
	starting.Wait()
	close(started)
	workers.Wait()
}

func (client Client) watchProgramStatus(ctx context.Context, changed func()) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	startup := time.AfterFunc(time.Second, cancel)
	defer startup.Stop()
	const event = "pane-program-status"
	command := client.command(ctx, nil, "wait-for", "-Er", event)
	stdout, err := command.StdoutPipe()
	if err != nil || command.Start() != nil {
		return
	}
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 64), 64)
	if scan.Scan() && scan.Text() == "ready" {
		startup.Stop()
		changed()
		for scan.Scan() && scan.Text() == event {
			changed()
		}
	}
	cancel()
	_ = command.Wait()
}
