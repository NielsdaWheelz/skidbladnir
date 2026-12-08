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

const closeConsequence = "unfinished work may be lost · on affected codex builds another program may stop"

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
	Receipt    api.LifecycleCloseResult
	Err        error
	RestoreErr error
}

// ReviewTerminalClose owns a tty from checking the named scope through submitting
// an exact attempt. The caller has already joined the previous input owner.
func ReviewTerminalClose(ctx context.Context, client *fleetclient.Client, target api.LiveTarget, proposal api.OperationKey, name string, hosts map[string]string, tty *os.File, out io.Writer, input *terminalclient.ReviewInput) CloseReviewResult {
	return reviewTerminalClose(ctx, client, target, proposal, name, hosts, tty, out, input, nil)
}

func reviewTerminalClose(ctx context.Context, client *fleetclient.Client, target api.LiveTarget, proposal api.OperationKey, name string, hosts map[string]string, tty *os.File, out io.Writer, input *terminalclient.ReviewInput, accepted func(*api.ClosePlan, api.OperationKey) bool) (result CloseReviewResult) {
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
	if _, err = io.WriteString(out, ansi.SetModeBracketedPaste+ansi.SetModeFocusEvent+
		"checking sessions under "+displaytext.SingleLine(name)+"…\r\n"); err != nil {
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
	mode := "interrupt"
	if _, managed := target.Binding.(api.ManagedBinding); managed {
		mode = "managed"
	}
	type previewResult struct {
		plan *api.ClosePlan
		err  error
	}
	previewed := make(chan previewResult, 1)
	go func() {
		preview, release := context.WithTimeout(ctx, fleetclient.Timeout)
		defer release()
		plan, err := client.PreviewClose(preview, target, proposal, mode, api.CloseSelectedLogin)
		previewed <- previewResult{plan, err}
	}()
	focused := true
	var plan *api.ClosePlan
	for plan == nil {
		select {
		case <-ctx.Done():
			return CloseReviewResult{Err: ctx.Err()}
		case err := <-stopped:
			stopped = nil
			return CloseReviewResult{Err: err}
		case stroke := <-strokes:
			switch stroke.Key {
			case "blur":
				focused = false
			case "focus":
				focused = true
			case "n", "esc":
				return CloseReviewResult{}
			}
		case response := <-previewed:
			if response.err != nil {
				return CloseReviewResult{Err: fmt.Errorf("close preview unavailable · %w", response.err)}
			}
			plan = response.plan
		}
	}
	view := describeClose(plan, hosts)
	var question uint64
	offset, page := 0, 1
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
		lines := wrappedParagraphs([]string{view.title, closeConsequence}, width)
		members := wrappedParagraphs(view.members, width)
		hints := keyHintRows(width, "y close", "n cancel")
		if len(lines)+len(members)+len(hints) > rows {
			hints = keyHintRows(width, "y close", "n cancel", "↑↓ scroll")
		}
		page = rows - len(lines) - len(hints)
		if page > 0 {
			offset = min(max(0, offset), max(0, len(members)-page))
			lines = append(lines, members[offset:min(len(members), offset+page)]...)
			lines = append(lines, hints...)
		} else {
			lines = wrapped("enlarge to review · n cancel", width)
			lines = lines[:min(len(lines), max(0, rows))]
		}
		frame := ansi.CursorHomePosition + ansi.EraseEntireScreen + strings.Join(lines, "\r\n")
		n, err := io.WriteString(out, frame)
		if err == nil && n != len(frame) {
			err = io.ErrShortWrite
		}
		if err == nil && focused && page > 0 {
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
				key := api.OperationKey{Incarnation: proposal.Incarnation, ID: api.NewUUID()}
				_, err = fmt.Fprintf(out, "\r\nclosing %s…\r\n", displaytext.SingleLine(name))
				if err != nil {
					break
				}
				if err := ctx.Err(); err != nil {
					return CloseReviewResult{Err: err}
				}
				if accepted != nil && !accepted(plan, key) {
					return CloseReviewResult{Err: errors.New("session changed")}
				}
				// A proved exit can remove the row while this request is
				// still returning. Losing the view must not cancel its receipt.
				bounded, finish := context.WithTimeout(context.WithoutCancel(ctx), fleetclient.Timeout)
				receipt, err := client.LifecycleClose(bounded, target.Address, key, api.CloseCommand{Kind: "confirm", Plan: plan.ID, Digest: plan.Digest, RunAs: api.CloseSelectedLogin})
				finish()
				return CloseReviewResult{Plan: plan, Effect: key, Receipt: receipt, Err: err}
			case "n", "esc":
				return CloseReviewResult{}
			case "up", "down", "pgup", "pgdown":
				switch stroke.Key {
				case "up":
					offset--
				case "down":
					offset++
				case "pgup":
					offset -= page
				case "pgdown":
					offset += page
				}
				err = repaint()
			}
		}
	}
	return CloseReviewResult{Err: err}
}

// ClosedTargets never uses an inventory disappearance as a stop receipt.
func (review CloseReviewResult) ClosedTargets() []api.LiveTarget {
	if review.Plan == nil {
		return nil
	}
	var closed []api.LiveTarget
	for _, member := range review.Plan.Members {
		_, managed := member.Target.Binding.(api.ManagedBinding)
		if proof := review.memberReceipt(member); proof != nil && proof.Phase == api.MemberClosed && fleetclient.ProvedClose(proof.Effect, managed) {
			closed = append(closed, member.Target)
		}
	}
	return closed
}

func (review CloseReviewResult) memberReceipt(member api.CloseMember) *api.MemberReceipt {
	p, a, r := review.Plan, review.Receipt.Attempt, review.Receipt
	if a == nil || r.Historical || r.Root != p.Members[0].Target.Address || a.Root != r.Root ||
		a.ID != review.Effect.ID || a.Plan != (api.OperationKey{Incarnation: review.Effect.Incarnation, ID: p.ID}) || a.Digest != p.Digest {
		return nil
	}
	i := slices.IndexFunc(r.Members, func(proof api.MemberReceipt) bool {
		return proof.Participant.Instance == member.Target.Address.Instance && proof.Participant.Incarnation == member.Incarnation &&
			proof.Participant.Attempt == *a && !proof.Historical
	})
	if i < 0 {
		return nil
	}
	return &r.Members[i]
}

// CloseNotSent uses only exact member receipts. An unresolved envelope can
// still prove a refusal before any participant was stopped.
func (review CloseReviewResult) CloseNotSent() bool {
	if review.Plan == nil || len(review.Plan.Members) == 0 {
		return false
	}
	for _, member := range review.Plan.Members {
		if !refusedBeforeEffect(review.memberReceipt(member)) {
			return false
		}
	}
	return true
}

func refusedBeforeEffect(proof *api.MemberReceipt) bool {
	if proof == nil || proof.Effect == nil || proof.Effect.Phase != api.EffectRefused ||
		(proof.Phase != api.MemberRefused && proof.Phase != api.MemberAborted) {
		return false
	}
	e := proof.Effect
	return (e.Terminal == "" || e.Terminal == "not_sent") && (e.Interrupt == "" || e.Interrupt == "not_sent")
}

func ProvedCloseReview(review CloseReviewResult) bool {
	return review.Plan != nil && len(review.Plan.Members) != 0 && review.Receipt.Phase == api.CloseClosed && len(review.ClosedTargets()) == len(review.Plan.Members)
}

func CloseReviewProgress(review CloseReviewResult, hosts map[string]string) []string {
	if review.Plan == nil || len(review.Plan.Members) == 0 {
		return nil
	}
	lines := describeClose(review.Plan, hosts).members
	closed := review.ClosedTargets()
	for i, member := range review.Plan.Members {
		state := "not confirmed closed"
		if slices.Contains(closed, member.Target) {
			state = "closed"
		} else if proof := review.memberReceipt(member); refusedBeforeEffect(proof) {
			state = "close not sent"
			if proof.Effect.Reason != "" {
				state += " · " + strings.ReplaceAll(proof.Effect.Reason, "_", " ")
			}
		}
		lines[i] += " · " + state
	}
	return lines
}
