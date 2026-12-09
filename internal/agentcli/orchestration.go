package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (c *command) parseSubject(args []string, values optionValues) error {
	if len(args) != 1 || c.screenStatus || len(c.attachments) != 0 || len(c.request.ThreadReferences) != 0 ||
		len(c.request.PullRequests) != 0 || len(c.request.AdditionalDirectories) != 0 || c.request.WorktreeRepositories != nil {
		return errors.New("select one in/ or task/ reference")
	}
	allowed := []string{"--json", "--config"}
	switch c.request.Operation {
	case "wait":
		allowed = append(allowed, "--timeout")
		c.immediateWait = values.has("--timeout") && c.request.WaitTimeout == 0
	case "reply":
		if !c.stdin {
			return errors.New("reply requires --stdin")
		}
		allowed = append(allowed, "--stdin", "--id")
		if values.has("--id") {
			key, ok := api.ParseOperationKey(values["--id"])
			if !ok {
				return errors.New("reply requires a scoped operation key")
			}
			c.controlKey = key
		}
	case "ack":
		if !c.stdin {
			return errors.New("ack requires the verified result on stdin")
		}
		allowed = append(allowed, "--stdin")
	}
	for flag := range values {
		if !slices.Contains(allowed, flag) {
			return fmt.Errorf("%s does not take %s", c.request.Operation, flag)
		}
	}
	subject, err := api.ParseOrchestrationSubject(args[0])
	if err != nil {
		return errors.New("select the exact in/ or task/ reference")
	}
	if c.request.Operation == "reply" && subject.Kind() != "input" {
		return errors.New("reply requires the exact inbound input")
	}
	c.subject = &subject
	return nil
}

func orchestrationFailure(c command, stdout, stderr io.Writer, err error) int {
	ref := c.controlRef
	if c.subject != nil {
		ref, _ = c.subject.Ref()
	} else if c.saved != nil {
		ref, _ = api.EncodeLifecycleReference(*c.saved)
	}
	code, dispatch := "unavailable", "not_sent"
	var failure *fleetclient.Failure
	if errors.As(err, &failure) {
		code, dispatch = failure.Code, failure.Dispatch
	} else {
		if errors.Is(err, context.Canceled) {
			code = "cancelled"
		}
		if c.request.Operation == "ack" || c.request.Operation == "reply" && c.controlKey.Valid() || c.controlRef != "" || c.request.Operation == "send" && c.subject != nil {
			dispatch = "unknown"
		}
	}
	if c.json {
		_ = json.NewEncoder(stdout).Encode(api.OrchestrationFailure[any](code, dispatch, ref))
	} else {
		fmt.Fprintf(stderr, "%s · %s · %s\n", displaytext.SingleLine(code), dispatch, ref)
	}
	return 1
}

func runSubject(ctx context.Context, client *fleetclient.Client, c command, stdout, stderr io.Writer) int {
	subject := *c.subject
	ref, _ := subject.Ref()
	var value any
	var code int
	switch c.request.Operation {
	case "ack":
		var result api.OrchestrationManifest
		if strictjson.Decode([]byte(c.request.Text), &result) != nil || !result.Subject.Matches(subject) {
			orchestrationFailure(c, stdout, stderr, fleetclient.Failed("invalid_input", "not_sent").Error)
			return 2
		}
		if err := client.AckOrchestrationResult(ctx, subject, result); err != nil {
			return orchestrationFailure(c, stdout, stderr, err)
		}
		value = map[string]any{"kind": "acknowledged", "subject": subject}
		if !c.json {
			fmt.Fprintf(stderr, "acknowledged · %s\n", ref)
		}
	case "result":
		result, err := client.ReadOrchestrationResult(ctx, subject)
		if err != nil {
			return orchestrationFailure(c, stdout, stderr, err)
		}
		value = result
		if !c.json {
			fmt.Fprintf(stderr, "%s · %s\n", result.Manifest.Result.State, ref)
			if _, err := io.WriteString(stdout, result.Answer); err != nil {
				return 1
			}
		}
	case "wait":
		wait, err := client.WaitOrchestration(ctx, subject, c.request.WaitTimeout, c.immediateWait)
		if err != nil {
			return orchestrationFailure(c, stdout, stderr, err)
		}
		value = wait
		// The typed result names its seal. The shell view instead emits just
		// the verified bytes so that a pipe preserves trailing whitespace.
		switch wait.Kind() {
		case "done":
			outcome, _ := wait.Outcome()
			resultRef, answered := outcome.ResultRef()
			if !answered {
				code = 1
			}
			if !c.json {
				if answered {
					result, err := client.ReadOrchestrationResult(ctx, resultRef)
					if err != nil {
						return orchestrationFailure(c, stdout, stderr, err)
					}
					if _, err := io.WriteString(stdout, result.Answer); err != nil {
						return 1
					}
				}
				fmt.Fprintf(stderr, "%s · %s\n", outcome.Kind(), ref)
				if outcome.Reason() != "" {
					fmt.Fprintln(stderr, displaytext.SingleLine(outcome.Reason()))
				}
			}
		case "needs_answer":
			code = 3
			if !c.json {
				scope, question, offer, _ := wait.Attention()
				fmt.Fprintf(stderr, "answer needed · %s\n", ref)
				if turn, ok := scope.Turn(); ok {
					turnRef, _ := turn.Ref()
					fmt.Fprintln(stderr, "shared turn", turnRef)
				}
				questionRef, _ := question.Ref()
				fmt.Fprintln(stderr, "question", questionRef)
				// The offer carries the provider's field ordinals and choices.
				b, _ := api.EncodeJSON(offer)
				fmt.Fprintln(stderr, string(b))
			}
		case "blocked":
			code = 3
			if !c.json {
				target, _ := wait.Blocker()
				live, _ := api.EncodeLifecycleReference(target)
				fmt.Fprintf(stderr, "blocked · %s · %s\ninspect %s\n", displaytext.SingleLine(wait.Reason()), ref, live)
			}
		case "timed_out":
			code = 4
			if !c.json {
				last, _ := wait.Last()
				fmt.Fprintf(stderr, "timed out · still %s · %s\n", last.Kind(), ref)
				if admission, ok := last.Admission(); ok {
					printAdmissionDetails(stderr, admission)
					if admission.Kind() == "reserved" {
						fmt.Fprintf(stderr, "no dispatch confirmed · for a send reservation, repeat the original send with --id %s\n", subject.Key().String())
					}
				}
			}
		default:
			code = 1
			if !c.json {
				fmt.Fprintf(stderr, "%s · %s\n", wait.Kind(), ref)
				if wait.Reason() != "" {
					fmt.Fprintln(stderr, displaytext.SingleLine(wait.Reason()))
				}
			}
		}
	}
	if c.json {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(api.OrchestrationOK(value)); err != nil {
			return 1
		}
	}
	return code
}

func (c *command) parseHistory(args []string, values optionValues) error {
	if len(args) != 1 || c.screenStatus || len(c.attachments) != 0 || len(c.request.ThreadReferences) != 0 ||
		len(c.request.PullRequests) != 0 || len(c.request.AdditionalDirectories) != 0 || c.request.WorktreeRepositories != nil {
		return errors.New("read requires the saved conversation reference")
	}
	for key := range values {
		if !slices.Contains([]string{"--json", "--config", "--view", "--cursor"}, key) {
			return fmt.Errorf("read does not take %s", key)
		}
	}
	ref, err := api.DecodeLifecycleReference(args[0])
	saved, ok := ref.(api.SavedAddress)
	if err != nil || !ok {
		return errors.New("read requires the saved conversation reference")
	}
	view := values["--view"]
	if !values.has("--view") {
		view = "messages"
	}
	if view != "messages" && view != "activity" {
		return errors.New("choose messages or activity")
	}
	c.saved, c.historyView, c.historyCursor = &saved, view, values["--cursor"]
	return nil
}

func readHistory(ctx context.Context, client *fleetclient.Client, c command, stdout, stderr io.Writer) int {
	page, err := client.ReadOrchestrationPage(ctx, *c.saved, c.historyView, c.historyCursor)
	if err != nil {
		return orchestrationFailure(c, stdout, stderr, err)
	}
	rows, older, newer, itemNext, ok := page.Items()
	if c.json {
		if err := json.NewEncoder(stdout).Encode(api.OrchestrationOK(page)); err != nil {
			return 1
		}
	} else if ok {
		for _, row := range rows {
			item, turn := row.Item()
			fmt.Fprintf(stdout, "item %s", displaytext.SingleLine(item))
			if turn != "" {
				fmt.Fprintf(stdout, " · turn %s", displaytext.SingleLine(turn))
			}
			fmt.Fprintln(stdout)
			if origin, role, body, streaming, found := row.Message(); found {
				source, _ := api.EncodeLifecycleReference(origin.Conversation)
				fmt.Fprintf(stdout, "%s · source %s", displaytext.SingleLine(role), source)
				if origin.Sender != nil {
					sender, _ := api.EncodeLifecycleReference(*origin.Sender)
					fmt.Fprintf(stdout, " · sender %s", sender)
				}
				if origin.Input != nil {
					input, _ := origin.Input.Ref()
					fmt.Fprintf(stdout, " · input %s", input)
				}
				if streaming {
					fmt.Fprint(stdout, " · streaming")
				}
				fmt.Fprintf(stdout, "\n%s\n", historyBody(body))
			} else if kind, body, found := row.Step(); found {
				fmt.Fprintf(stdout, "%s\n%s\n", displaytext.SingleLine(kind), historyBody(body))
			} else {
				fmt.Fprintf(stdout, "omitted · %s\n", displaytext.SingleLine(row.Omission()))
			}
		}
		for _, c := range []struct{ name, cursor string }{{"older", older}, {"newer", newer}, {"continue item", itemNext}} {
			if c.cursor != "" {
				fmt.Fprintf(stderr, "%s · --cursor %s\n", c.name, displaytext.SingleLine(c.cursor))
			}
		}
	} else if reason, restart, found := page.Gap(); found {
		fmt.Fprintf(stderr, "history gap · %s\n", displaytext.SingleLine(reason))
		if restart != "" {
			fmt.Fprintf(stderr, "restart · --cursor %s\n", displaytext.SingleLine(restart))
		}
	}
	if !ok {
		return 1
	}
	return 0
}

func historyBody(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && displaytext.ReplacedOnDisplay(r) {
			return ' '
		}
		return r
	}, s)
}

func (c *command) parseSend(args []string, values optionValues) error {
	if len(args) < 1 || len(args) > 2 || c.screenStatus || len(c.request.AdditionalDirectories) != 0 || c.request.WorktreeRepositories != nil {
		return errors.New("select one saved conversation and supply text, stdin or attachments")
	}
	for flag := range values {
		if !slices.Contains([]string{"--json", "--config", "--stdin", "--id", "--steer", "--return", "--wait", "--timeout", "--use-selected-login"}, flag) {
			return fmt.Errorf("send does not take %s", flag)
		}
	}
	ref, err := api.DecodeLifecycleReference(args[0])
	saved, ok := ref.(api.SavedAddress)
	if err != nil || !ok {
		return errors.New("send requires the saved conversation reference")
	}
	c.saved = &saved
	if values.has("--id") {
		key, valid := api.ParseOperationKey(values["--id"])
		if !valid {
			return errors.New("--id requires the original scoped operation key")
		}
		subject := api.InputSubject(saved, key)
		c.subject, c.controlKey = &subject, key
	}
	if values.has("--steer") {
		turn, err := api.ParseOrchestrationTurn(values["--steer"])
		if err != nil || turn.Conversation != saved {
			return errors.New("--steer requires the exact turn in the selected conversation")
		}
		c.steer = &turn
	}
	if len(args) == 2 {
		if c.stdin || !api.ValidPromptText(args[1]) {
			return errors.New("choose positional text or --stdin")
		}
		c.request.Text = args[1]
	}
	for _, attachment := range c.attachments {
		if attachment.kind == "queue-part" {
			return errors.New("--queue-part requires editing an existing queued message")
		}
	}
	if !c.stdin && api.TrimPromptText(c.request.Text) == "" && len(c.attachments) == 0 && len(c.request.ThreadReferences) == 0 && len(c.request.PullRequests) == 0 {
		return errors.New("send needs text or context")
	}
	c.wantReturn, c.waitAfterSend = values.has("--return"), values.has("--wait")
	if values.has("--timeout") && !c.waitAfterSend {
		return errors.New("--timeout requires --wait")
	}
	c.immediateWait = values.has("--timeout") && c.request.WaitTimeout == 0
	c.request.Interactive = values.has("--use-selected-login")
	return nil
}

func submitInput(ctx context.Context, client *fleetclient.Client, c command, stdout, stderr io.Writer) int {
	if !c.controlKey.Valid() {
		address := c.saved
		if address == nil {
			address = new(c.subject.Address())
		}
		bounded, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		caps, err := client.LifecycleCapabilities(bounded, address.Host)
		cancel()
		if err != nil {
			return orchestrationFailure(c, stdout, stderr, err)
		}
		if caps.Enrollment != address.Enrollment {
			return orchestrationFailure(c, stdout, stderr, fleetclient.Failed("machine_enrollment_changed", "not_sent").Error)
		}
		c.controlKey = api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
	}
	var receipt api.OrchestrationReceipt
	var err error
	if c.request.Operation == "reply" {
		ref, _ := c.subject.Ref()
		fmt.Fprintf(stderr, "reply to %s · id %s\n", ref, c.controlKey.String())
		receipt, err = client.ReplyOrchestration(ctx, *c.subject, c.controlKey, c.request.Text)
	} else {
		c.subject = new(api.InputSubject(*c.saved, c.controlKey))
		ref, _ := c.subject.Ref()
		fmt.Fprintf(stderr, "input %s\n", ref)
		receipt, err = client.SubmitOrchestration(ctx, *c.subject, c.steer, c.wantReturn, c.request)
	}
	if err != nil {
		return orchestrationFailure(c, stdout, stderr, err)
	}
	if c.waitAfterSend {
		ref, _ := receipt.Subject.Ref()
		fmt.Fprintf(stderr, "%s · %s\n", receipt.Admission.Kind(), ref)
		printAdmissionDetails(stderr, receipt.Admission)
		c.subject, c.request.Operation = &receipt.Subject, "wait"
		return runSubject(ctx, client, c, stdout, stderr)
	}
	return renderAdmission(c, receipt, stdout, stderr)
}

func (c *command) parseControl(args []string, values optionValues) error {
	op := c.request.Operation
	if len(args) != 1 || c.screenStatus || len(c.request.ThreadReferences) != 0 || len(c.request.PullRequests) != 0 ||
		len(c.request.AdditionalDirectories) != 0 || c.request.WorktreeRepositories != nil {
		return fmt.Errorf("%s requires the exact target reference", op)
	}
	allowed := []string{"--json", "--id", "--config"}
	if op == "answer" {
		allowed = append(allowed, "--stdin", "--use-selected-login")
	}
	for flag := range values {
		if !slices.Contains(allowed, flag) {
			return fmt.Errorf("%s does not take %s", op, flag)
		}
	}
	key, ok := api.ParseOperationKey(values["--id"])
	if !ok {
		return fmt.Errorf("%s requires a scoped operation key", op)
	}
	c.controlRef, c.controlKey = args[0], key
	if op == "answer" {
		q, err := api.ParseOrchestrationQuestion(args[0])
		if err != nil || !c.stdin {
			return errors.New("answer requires the exact question reference and --stdin")
		}
		if len(c.attachments) > api.QuestionAttachmentCount {
			return errors.New("too many question attachments")
		}
		for _, part := range c.attachments {
			if part.kind == "queue-part" {
				return errors.New("a queued message part cannot answer a question")
			}
		}
		c.question = &q
		c.request.Interactive = values.has("--use-selected-login")
		return nil
	}
	if len(c.attachments) != 0 {
		return errors.New("stop takes no attachments")
	}
	var scope api.OrchestrationStopScope
	if subject, err := api.ParseOrchestrationSubject(args[0]); err == nil {
		switch subject.Kind() {
		case "input":
			scope = api.StopInput(subject)
		case "task":
			scope = api.StopTask(subject)
		}
	} else if turn, err := api.ParseOrchestrationTurn(args[0]); err == nil {
		scope = api.StopTurn(turn)
	} else {
		ref, err := api.DecodeLifecycleReference(args[0])
		live, ok := ref.(api.LiveTarget)
		if err != nil || !ok {
			return errors.New("stop requires an input, task, turn or live managed session")
		}
		if _, managed := live.Binding.(api.ManagedBinding); !managed {
			return errors.New("use terminal stop for an ordinary terminal or native agent")
		}
		scope = api.StopSession(live)
	}
	c.stopScope = &scope
	return nil
}

func runControl(ctx context.Context, client *fleetclient.Client, c command, stdout, stderr io.Writer) int {
	if c.question != nil {
		receipt, err := client.AnswerOrchestration(ctx, *c.question, c.controlKey, c.request)
		if err != nil {
			return orchestrationFailure(c, stdout, stderr, err)
		}
		if c.json {
			if err := json.NewEncoder(stdout).Encode(api.OrchestrationOK(receipt)); err != nil {
				return 1
			}
		} else {
			fmt.Fprintf(stderr, "answer %s · %s\n", displaytext.SingleLine(receipt.State), c.controlRef)
			if receipt.Reason != "" {
				fmt.Fprintln(stderr, displaytext.SingleLine(receipt.Reason))
			}
		}
		return (fleetclient.Result{OK: true, Value: receipt}).ExitCode("answer")
	}
	receipt, err := client.StopOrchestration(ctx, *c.stopScope, c.controlKey)
	if err != nil {
		return orchestrationFailure(c, stdout, stderr, err)
	}
	if c.json {
		if err := json.NewEncoder(stdout).Encode(api.OrchestrationOK(receipt)); err != nil {
			return 1
		}
	} else {
		fmt.Fprintf(stderr, "stop %s · %s\n", receipt.Kind(), c.controlRef)
		printStopDetails(stderr, receipt)
	}
	switch receipt.Kind() {
	case "confirmed", "already_ended":
		return 0
	default:
		return 1
	}
}

func printStopDetails(w io.Writer, receipt api.OrchestrationStop) {
	switch receipt.Kind() {
	case "refused":
		reason, offered, _ := receipt.Refusal()
		fmt.Fprintln(w, displaytext.SingleLine(reason))
		if offered != nil {
			ref, _ := offered.Ref()
			fmt.Fprintln(w, "offered scope", ref)
		}
	case "requested":
		_, scope, _ := receipt.Request()
		ref, _ := scope.Ref()
		fmt.Fprintln(w, "requested scope", ref)
	case "confirmed":
		_, affected, _ := receipt.Confirmed()
		for _, scope := range affected {
			ref, _ := scope.Ref()
			fmt.Fprintln(w, "affected", ref)
		}
	case "already_ended":
		outcome, _ := receipt.Ended()
		fmt.Fprintln(w, outcome.Kind(), displaytext.SingleLine(outcome.Reason()))
	case "partial":
		for _, member := range receipt.Partial() {
			ref, _ := member.Scope.Ref()
			fmt.Fprintf(w, "%s · %s\n", member.Receipt.Kind(), ref)
			printStopDetails(w, member.Receipt)
		}
	case "unresolved":
		_, reason, _ := receipt.Unresolved()
		fmt.Fprintln(w, displaytext.SingleLine(reason))
	}
}

func printAdmissionDetails(w io.Writer, admission api.OrchestrationAdmission) {
	if id := admission.QueueID(); id != "" {
		fmt.Fprintln(w, "queue", displaytext.SingleLine(id))
	}
	if b, ok := admission.Binding(); ok {
		turn, _ := (api.OrchestrationTurn{Conversation: b.Conversation, WriterEpoch: b.WriterEpoch, ReceivingTurn: b.ReceivingTurn}).Ref()
		fmt.Fprintf(w, "item %s · turn %s\n", displaytext.SingleLine(b.AcceptedItem), turn)
	}
	if reason := admission.Reason(); reason != "" {
		fmt.Fprintln(w, displaytext.SingleLine(reason))
	}
}

func renderAdmission(c command, receipt api.OrchestrationReceipt, stdout, stderr io.Writer) int {
	if c.json {
		if err := json.NewEncoder(stdout).Encode(api.OrchestrationOK(receipt)); err != nil {
			return 1
		}
	} else {
		ref, _ := receipt.Subject.Ref()
		fmt.Fprintln(stderr, receipt.Admission.Kind())
		printAdmissionDetails(stderr, receipt.Admission)
		fmt.Fprintln(stdout, ref)
	}
	switch receipt.Admission.Kind() {
	case "accepted", "steered", "queued":
		return 0
	default:
		return 1
	}
}
