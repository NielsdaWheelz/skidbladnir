package sessionui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

func closeConsequence(plan *api.ClosePlan) string {
	work := "unfinished work may be lost"
	if slices.ContainsFunc(plan.Members, func(m api.CloseMember) bool { _, terminal := m.Target.BindingTarget(); return terminal }) {
		work = "current terminal work and other unfinished work may be lost"
	}
	return work + " · on affected codex builds another program may stop"
}

type closeReview struct {
	title   string
	members []string
}

func describeClose(plan *api.ClosePlan, hosts map[string]string) closeReview {
	view := closeReview{members: make([]string, len(plan.Members))}
	counts := make(map[string]int, len(plan.Members))
	for i, member := range plan.Members {
		address := member.Target.Address
		name := displaytext.SingleLine(cmp.Or(member.Name, string(address.Instance)))
		host := displaytext.SingleLine(cmp.Or(hosts[address.Host], address.Host))
		view.members[i] = name + " on " + host
		counts[view.members[i]]++
	}
	for i, label := range view.members {
		if counts[label] > 1 {
			view.members[i] += " · " + string(plan.Members[i].Target.Address.Instance)
		}
	}
	view.title = "close " + view.members[0] + "?"
	if len(view.members) > 1 {
		root := plan.Members[0]
		suffix := fmt.Sprintf("its %d descendants", len(view.members)-1)
		if len(view.members) == 2 {
			suffix = "its descendant"
		}
		view.title = "close " + displaytext.SingleLine(cmp.Or(root.Name, string(root.Target.Address.Instance))) + " and " + suffix + "?"
	}
	return view
}

type CloseReviewResult struct {
	Plan       *api.ClosePlan
	Effect     api.OperationKey
	Receipt    fleetclient.CloseReceipt
	Err        error
	RestoreErr error
}

// ReviewTerminalClose owns the tty until one explicit scope is sent or canceled.
// The caller has already joined the previous input owner.
func ReviewTerminalClose(ctx context.Context, client *fleetclient.Client, target api.LiveTarget, proposal api.OperationKey, name string, tty *os.File, out io.Writer, input *terminalclient.ReviewInput) CloseReviewResult {
	return reviewTerminalClose(ctx, client, target, proposal, name, tty, out, input, nil)
}

func reviewTerminalClose(ctx context.Context, client *fleetclient.Client, target api.LiveTarget, proposal api.OperationKey, name string, tty *os.File, out io.Writer, input *terminalclient.ReviewInput, accepted func(api.OperationKey) bool) (result CloseReviewResult) {
	if input == nil {
		input = new(terminalclient.ReviewInput)
	}
	fd := int(tty.Fd())
	raw, err := term.MakeRaw(fd)
	if err != nil {
		return CloseReviewResult{Err: err}
	}
	defer func() {
		_, reset := io.WriteString(out, ansi.ResetModeBracketedPaste+ansi.ResetModeFocusEvent)
		result.RestoreErr = errors.Join(reset, term.Restore(fd, raw))
	}()
	if input.EarlyConfirmation() {
		return CloseReviewResult{Err: input.Read(ctx, tty, nil, func(terminalclient.ReviewStroke) {})}
	}
	if _, err = io.WriteString(out, ansi.SetModeBracketedPaste+ansi.SetModeFocusEvent); err != nil {
		return CloseReviewResult{Err: err}
	}
	ctx, cancel := context.WithCancel(ctx)
	painted, strokes, stopped := make(chan uint64, 1), make(chan terminalclient.ReviewStroke, 16), make(chan error, 1)
	go func() {
		stopped <- input.Read(ctx, tty, painted, func(stroke terminalclient.ReviewStroke) {
			select {
			case strokes <- stroke:
			case <-ctx.Done():
			}
		})
	}()
	defer func() {
		cancel()
		if stopped != nil {
			<-stopped
		}
	}()
	mode := "terminal"
	kind := "this terminal"
	if _, managed := target.Binding.(api.ManagedBinding); managed {
		mode, kind = "managed", "this conversation"
	}
	focused, group := true, false
	var question uint64
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	defer signal.Stop(resize)
	setGrant := func(id uint64) {
		select {
		case <-painted:
		default:
		}
		painted <- id
	}
	repaint := func() error {
		question++
		setGrant(0)
		columns, rows, err := term.GetSize(fd)
		if err != nil {
			return err
		}
		width := max(1, columns-1)
		selected := []string{"› " + kind, "  verified group"}
		if group {
			selected = []string{"  " + kind, "› verified group"}
		}
		detail := "unfinished work may be lost"
		if group {
			detail = closeConsequence(&api.ClosePlan{Members: []api.CloseMember{{Target: target}}})
			detail += " · unverified descendants are left alone"
		}
		lines := wrappedParagraphs([]string{"close " + displaytext.SingleLine(name) + "?", detail}, width)
		lines = append(lines, wrappedParagraphs(selected, width)...)
		lines = append(lines, keyHintRows(width, "↑↓ scope", "y close", "n cancel")...)
		fits := len(lines) <= rows
		if !fits {
			lines = wrapped("enlarge to review · n cancel", width)
			lines = lines[:min(len(lines), max(0, rows))]
		}
		frame := ansi.CursorHomePosition + ansi.EraseEntireScreen + strings.Join(lines, "\r\n")
		n, err := io.WriteString(out, frame)
		if err == nil && n != len(frame) {
			err = io.ErrShortWrite
		}
		if err == nil && focused && fits {
			setGrant(question)
		}
		return err
	}
	for err = repaint(); err == nil; {
		select {
		case <-ctx.Done():
			return CloseReviewResult{Err: ctx.Err()}
		case err = <-stopped:
			stopped = nil
			return CloseReviewResult{Err: err}
		case <-resize:
			err = repaint()
		case stroke := <-strokes:
			switch stroke.Key {
			case "blur":
				focused = false
			case "focus":
				focused = true
				err = repaint()
			case "y":
				if !focused || stroke.Question != question {
					// Revocation can cross an already-read press in the stroke
					// queue. A legacy repeat would look fresh after repaint.
					if stroke.LegacyY {
						return CloseReviewResult{Err: terminalclient.ErrEarlyConfirm}
					}
					continue
				}
				if err := ctx.Err(); err != nil {
					return CloseReviewResult{Err: err}
				}
				key := proposal
				_, err = fmt.Fprintf(out, "\r\nclosing %s…\r\n", displaytext.SingleLine(name))
				if err != nil {
					break
				}
				if err := ctx.Err(); err != nil {
					return CloseReviewResult{Err: err}
				}
				if accepted != nil && !accepted(key) {
					return CloseReviewResult{Err: errors.New("session changed")}
				}
				// A proved exit can remove the row while this request is
				// still returning. Losing the view must not cancel its receipt.
				bounded, finish := context.WithTimeout(context.WithoutCancel(ctx), fleetclient.Timeout)
				receipt, err := client.LifecycleClose(bounded, fleetclient.CloseSelection{Target: target, Key: key, Group: group}, mode, api.CloseSelectedLogin)
				finish()
				if err == nil && receipt.Result().Phase == api.CloseNeedsConfirmation {
					err = fleetclient.Failed("select verified group explicitly", "not_sent").Error
				}
				return CloseReviewResult{Plan: receipt.Result().Plan, Effect: key, Receipt: receipt, Err: err}
			case "n", "esc":
				return CloseReviewResult{}
			case "up", "down":
				if next := stroke.Key == "down"; focused && stroke.Question == question && next != group {
					group = next
					err = repaint()
				}
			}
		}
	}
	return CloseReviewResult{Err: err}
}

func CloseReviewProgress(review CloseReviewResult, hosts map[string]string) []string {
	if review.Plan == nil || len(review.Plan.Members) == 0 {
		return nil
	}
	lines := describeClose(review.Plan, hosts).members
	closed, terminals := review.Receipt.Ended(), review.Receipt.TerminalOnly()
	for i, member := range review.Plan.Members {
		state := "not confirmed closed"
		if slices.Contains(closed, member.Target) {
			state = "closed"
		} else if slices.Contains(terminals, member.Target) {
			state = "terminal closed · conversation exit unconfirmed"
		} else if reason, ok := review.Receipt.Refusal(member.Target); ok {
			state = "close not sent"
			if reason != "" {
				state += " · " + strings.ReplaceAll(reason, "_", " ")
			}
		}
		lines[i] += " · " + state
	}
	for _, omitted := range review.Plan.Omitted {
		host := displaytext.SingleLine(cmp.Or(hosts[omitted.At.Host], omitted.At.Host))
		lines = append(lines, fmt.Sprintf("%s · %d unresolved family links left alone", host, omitted.Count))
	}
	return lines
}
