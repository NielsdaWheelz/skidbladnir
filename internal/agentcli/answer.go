package agentcli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

type answerMode interface{ isAnswerMode() }

type listAnswers struct{}
type sendRequestAnswer struct {
	key           api.OperationKey
	handle        string
	selectedLogin bool
	input         requestAnswerInput
}
type observeRequestAnswer struct {
	key    api.OperationKey
	handle string
}
type sendQuestionAnswer struct {
	key   api.OperationKey
	ref   api.MessageQuestionRef
	paths []string
}
type observeQuestionAnswer struct {
	key api.OperationKey
	ref api.MessageQuestionRef
}

func (listAnswers) isAnswerMode()           {}
func (sendRequestAnswer) isAnswerMode()     {}
func (observeRequestAnswer) isAnswerMode()  {}
func (sendQuestionAnswer) isAnswerMode()    {}
func (observeQuestionAnswer) isAnswerMode() {}

type requestAnswerInput interface{ isRequestAnswerInput() }
type optionAnswer api.OptionAnswer
type fieldAnswerFiles map[string][]string

func (optionAnswer) isRequestAnswerInput()     {}
func (fieldAnswerFiles) isRequestAnswerInput() {}

type answerCommand struct {
	address api.SavedAddress
	ref     string
	mode    answerMode
}

func parseAnswer(c command, args []string, values optionValues) (answerCommand, error) {
	var parsed answerCommand
	badRef := errors.New("answer requires one reference: SESSION_REF, REQUEST_REF or QUESTION_REF")
	if len(args) != 1 {
		return parsed, badRef
	}
	parsed.ref = args[0]
	for flag := range values {
		if !slices.Contains([]string{"--json", "--config", "--id", "--stdin", "--observe", "--option", "--note", "--use-selected-login"}, flag) {
			return parsed, fmt.Errorf("answer does not take %s", flag)
		}
	}
	if c.screenStatus || len(c.request.ThreadReferences) != 0 || len(c.request.PullRequests) != 0 ||
		len(c.request.AdditionalDirectories) != 0 || c.request.WorktreeRepositories != nil {
		return parsed, errors.New("use only the documented answer options")
	}
	if strings.HasPrefix(parsed.ref, "s2.") {
		address, err := api.DecodeLifecycleReference(parsed.ref)
		saved, ok := address.(api.SavedAddress)
		if err != nil || !ok {
			return parsed, badRef
		}
		if len(values) != boolCount(c.json, values.has("--config")) || len(c.attachments) != 0 {
			return parsed, errors.New("a session listing takes only --json")
		}
		parsed.address, parsed.mode = saved, listAnswers{}
		return parsed, nil
	}
	stdin, observe, option := values.has("--stdin"), values.has("--observe"), values.has("--option")
	if boolCount(stdin, observe, option) != 1 {
		return parsed, errors.New("answer takes exactly one of --option, --stdin or --observe")
	}
	selectedLogin := values.has("--use-selected-login")
	if values.has("--note") && !option {
		return parsed, errors.New("--note requires --option")
	}
	var key api.OperationKey
	if values.has("--id") {
		var ok bool
		key, ok = api.ParseOperationKey(values["--id"])
		if !ok {
			return parsed, errors.New("--id takes a scoped key: STORE_INCARNATION.UUID")
		}
	} else if observe {
		return parsed, errors.New("--observe requires --id")
	} else if c.json {
		return parsed, errors.New("--json on a send requires --id")
	}
	if len(c.attachments) > api.QuestionAttachmentCount {
		return parsed, fmt.Errorf("at most %d files per answer", api.QuestionAttachmentCount)
	}
	for _, part := range c.attachments {
		if part.kind != "attach" || !stdin {
			return parsed, errors.New("answer takes files by --stdin --attach")
		}
	}
	switch {
	case strings.HasPrefix(parsed.ref, "request/"):
		ref, err := api.ParseRequestRef(parsed.ref)
		if err != nil {
			return parsed, badRef
		}
		parsed.address = ref.Conversation
		switch {
		case observe:
			if selectedLogin {
				return parsed, errors.New("--use-selected-login requires a request send")
			}
			parsed.mode = observeRequestAnswer{key: key, handle: ref.Handle}
		case option:
			parsed.mode = sendRequestAnswer{key, ref.Handle, selectedLogin, optionAnswer{ID: values["--option"], Note: values["--note"]}}
		case stdin:
			paths := make(fieldAnswerFiles)
			for _, part := range c.attachments {
				field, path, ok := strings.Cut(part.path, "=")
				if !ok || field == "" || path == "" {
					return parsed, errors.New("--attach takes FIELD=PATH for a request")
				}
				paths[field] = append(paths[field], path)
			}
			parsed.mode = sendRequestAnswer{key, ref.Handle, selectedLogin, paths}
		}
	case strings.HasPrefix(parsed.ref, "question/"):
		ref, err := api.ParseMessageQuestionRef(parsed.ref)
		if err != nil {
			return parsed, badRef
		}
		if option || selectedLogin {
			return parsed, errors.New("a message question takes --stdin or --observe")
		}
		parsed.address = ref.Conversation
		if observe {
			parsed.mode = observeQuestionAnswer{key, ref}
		} else {
			paths := make([]string, 0, len(c.attachments))
			for _, part := range c.attachments {
				paths = append(paths, part.path)
			}
			parsed.mode = sendQuestionAnswer{key, ref, paths}
		}
	default:
		return parsed, badRef
	}
	return parsed, nil
}

func boolCount(values ...bool) int {
	count := 0
	for _, value := range values {
		if value {
			count++
		}
	}
	return count
}

type answerOutput struct {
	mode     answerMode
	json     bool
	ref      string
	saved    string
	host     string
	provider string
	stdout   io.Writer
	stderr   io.Writer
}

func invalidAnswer(c command, stdout, stderr io.Writer, err error) int {
	if c.json {
		_ = json.NewEncoder(stdout).Encode(api.OrchestrationFailure[any]("invalid_input", "not_sent", c.answer.ref))
	} else {
		fmt.Fprintf(stderr, "invalid input · %s\nsee skid help answer\n", err)
	}
	return 1
}

func invalidAnswerInput(message string) error {
	return &fleetclient.Failure{Code: "invalid_input", Dispatch: "not_sent", Message: message}
}

// Page and upload failures precede dispatch even when their own reply was lost.
func answerNotSent(err error) error {
	if failure, ok := errors.AsType[*fleetclient.Failure](err); ok {
		result := *failure
		result.Dispatch = "not_sent"
		return &result
	}
	return fleetclient.Failed("unavailable", "not_sent").Error
}

func (o answerOutput) failure(err error, key api.OperationKey) int {
	failure, ok := errors.AsType[*fleetclient.Failure](err)
	if !ok {
		failure = fleetclient.Failed("unavailable", "not_sent").Error
	}
	if o.json {
		_ = json.NewEncoder(o.stdout).Encode(api.OrchestrationFailure[any](failure.Code, failure.Dispatch, o.ref))
		return 1
	}
	prefix, observing := "not sent", false
	switch o.mode.(type) {
	case listAnswers:
		prefix = "can't list"
	case observeRequestAnswer, observeQuestionAnswer:
		prefix, observing = "can't observe", true
	}
	fmt.Fprintf(o.stderr, "%s · %s · %s\n", displaytext.SingleLine(failure.Code), failure.Dispatch, o.ref)
	if failure.Dispatch == "unknown" && key.Valid() {
		fmt.Fprintln(o.stderr, fleetclient.RequestReplyLostWords(o.provider, observing))
		o.observe(key)
		return 1
	}
	if failure.Message != "" {
		fmt.Fprintf(o.stderr, "%s · %s\n", prefix, displaytext.SingleLine(failure.Message))
	}
	if failure.Code == api.RequestWriterUnavailable {
		fmt.Fprintln(o.stderr, "check with: skid list")
	}
	if failure.Code == api.RequestReused && key.Valid() {
		o.observe(key)
	}
	return 1
}

func (o answerOutput) observe(key api.OperationKey) {
	fmt.Fprintf(o.stderr, "observe with: skid answer %s --observe --id %s\n", o.ref, key.String())
}

func (o answerOutput) sendKey(store api.StoreIncarnation, key api.OperationKey) api.OperationKey {
	if !key.Valid() {
		key = api.OperationKey{Incarnation: store, ID: api.NewUUID()}
		o.observe(key)
	}
	if !o.json {
		fmt.Fprintln(o.stderr, "preparing answer…")
	}
	return key
}

func (o answerOutput) result(value any, exit int) int {
	encoder := json.NewEncoder(o.stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(api.OrchestrationOK(value)); err != nil {
		return 1
	}
	return exit
}

func (o answerOutput) receipt(receipt api.Receipt, key api.OperationKey, label string) int {
	exit := 1
	if receipt.State == api.ReceiptResponded {
		exit = 0
	}
	if o.json {
		return o.result(receipt, exit)
	}
	fmt.Fprintln(o.stderr, fleetclient.RequestReceiptWords(receipt, o.provider, label))
	switch receipt.State {
	case api.ReceiptRecorded, api.ReceiptWriting:
		o.observe(key)
	case api.ReceiptUnknown:
		fmt.Fprintf(o.stderr, "see what ran with: skid read %s --view activity\n", o.saved)
	case api.ReceiptVoid, api.ReceiptClosed, api.ReceiptRefused:
		if receipt.Reason != api.ReasonSettled {
			fmt.Fprintln(o.stderr, "list with: skid answer", o.saved)
		}
	}
	return exit
}

func (o answerOutput) message(receipt api.MessageQuestionReceipt) int {
	exit := 1
	switch receipt.State {
	case api.MessageQuestionSent, api.MessageQuestionQueued, api.MessageQuestionDismissed, api.MessageQuestionSuperseded, api.MessageQuestionRemoved:
		exit = 0
	}
	if o.json {
		return o.result(receipt, exit)
	}
	fmt.Fprintf(o.stderr, "answer %s · %s\n", receipt.State, o.ref)
	if receipt.Reason != "" {
		fmt.Fprintln(o.stderr, displaytext.SingleLine(receipt.Reason))
	}
	return exit
}

func (o answerOutput) openSession(ctx context.Context, config string, address api.SavedAddress) (*fleetclient.Client, fleetclient.AnswerSession, error) {
	if !o.json && terminalFile(o.stderr) != nil {
		// Clear the temporary status before printing the durable observe command.
		fmt.Fprint(o.stderr, "checking answer host…")
		defer fmt.Fprint(o.stderr, "\r\x1b[K")
	}
	_, client, err := openFleet(config)
	if err != nil {
		return nil, fleetclient.AnswerSession{}, fleetclient.Failed("configuration_invalid", "not_sent").Error
	}
	session, err := client.OpenAnswerSession(ctx, address)
	return client, session, err
}

func runAnswer(ctx context.Context, c command, stdin io.Reader, stdout, stderr io.Writer) int {
	answer := c.answer
	saved, _ := api.EncodeLifecycleReference(answer.address)
	out := answerOutput{mode: answer.mode, json: c.json, ref: answer.ref, saved: saved,
		provider: strings.ToLower(displaytext.SingleLine(answer.address.Conversation.Provider)), stdout: stdout, stderr: stderr}
	client, session, err := out.openSession(ctx, c.config, answer.address)
	if err != nil {
		return out.failure(answerNotSent(err), api.OperationKey{})
	}
	out.host = answerHostName(client, answer.address.Host)
	switch mode := answer.mode.(type) {
	case listAnswers:
		list, err := session.List(ctx)
		if err != nil {
			return out.failure(answerNotSent(err), api.OperationKey{})
		}
		if c.json {
			return out.result(list, 0)
		}
		printAnswerListing(out, list, session.Store)
		return 0
	case sendRequestAnswer:
		return runRequestAnswer(ctx, client, session, out, answer.address, mode, stdin)
	case observeRequestAnswer:
		ref := api.RequestRef{Conversation: answer.address, Handle: mode.handle}
		receipt, err := session.ObserveRequest(ctx, ref, mode.key, cliAnswerOrigin(ctx, client, out.ref, false))
		if err != nil {
			return out.failure(err, mode.key)
		}
		return out.receipt(receipt, mode.key, "")
	case sendQuestionAnswer:
		key := out.sendKey(session.Store, mode.key)
		if key.Incarnation != session.Store {
			return out.failure(wrongAnswerKey(), key)
		}
		data, err := readAnswerInput(stdin)
		if err != nil {
			return out.failure(err, key)
		}
		page, err := session.ReadPage(ctx, false)
		if err != nil {
			return out.failure(answerNotSent(err), key)
		}
		receipt, err := sendMessageQuestion(ctx, client, session, page, mode.ref, key, mode.paths, data)
		if err != nil {
			return out.failure(err, key)
		}
		return out.message(receipt)
	case observeQuestionAnswer:
		page, err := session.ReadPage(ctx, false)
		if err != nil {
			return out.failure(answerNotSent(err), mode.key)
		}
		receipt, err := session.ObserveMessageQuestion(ctx, mode.ref, mode.key, *page.Target)
		if err != nil {
			return out.failure(err, mode.key)
		}
		return out.message(receipt)
	default:
		panic("unhandled answer mode")
	}
}

func runRequestAnswer(ctx context.Context, client *fleetclient.Client, session fleetclient.AnswerSession, out answerOutput, address api.SavedAddress, mode sendRequestAnswer, stdin io.Reader) int {
	key := out.sendKey(session.Store, mode.key)
	if key.Incarnation != session.Store {
		return out.failure(wrongAnswerKey(), key)
	}
	page, err := session.ReadPage(ctx, true)
	if err != nil {
		return out.failure(answerNotSent(err), key)
	}
	answer := api.Answer{Action: key.ID, Handle: mode.handle}
	label := "answers"
	fieldsOnly := false
	switch input := mode.input.(type) {
	case optionAnswer:
		answer.Kind = api.AnswerOption
		answer.Option = &api.OptionAnswer{ID: input.ID}
		if !answer.Valid() {
			return out.failure(invalidAnswerInput("--option takes an option id from the listing"), key)
		}
		answer.Option.Note = input.Note
		if !answer.Valid() {
			return out.failure(invalidAnswerInput("--note takes bounded text"), key)
		}
		label = ""
		if i := slices.IndexFunc(page.Awaiting.Requests, func(request api.Request) bool { return request.Handle == mode.handle }); i >= 0 {
			options := requestOptions(page.Awaiting.Requests[i])
			fieldsOnly = len(options) == 0
			if j := slices.IndexFunc(options, func(option api.Option) bool { return option.ID == input.ID }); j >= 0 {
				label = options[j].Label
			}
		}
	case fieldAnswerFiles:
		raw, err := readAnswerInput(stdin)
		if err != nil {
			return out.failure(err, key)
		}
		var fields api.FieldAnswers
		if strictjson.Decode(raw, &fields) != nil || fields == nil {
			return out.failure(invalidAnswerInput("stdin must be {field id: answer} · see skid help answer"), key)
		}
		answer.Kind, answer.Fields = api.AnswerFields, &fields
		if err := stageAnswerFields(ctx, client, input, page, answer); err != nil {
			return out.failure(err, key)
		}
	default:
		panic("unhandled request answer input")
	}
	ref := api.RequestRef{Conversation: address, Handle: mode.handle}
	receipt, err := session.AnswerRequest(ctx, ref, key, answer, cliAnswerOrigin(ctx, client, out.ref, mode.selectedLogin))
	if err != nil {
		return out.failure(err, key)
	}
	exit := out.receipt(receipt, key, label)
	if !out.json && fieldsOnly && receipt.Reason == api.ReasonInvalid {
		fmt.Fprintln(out.stderr, "this request takes --stdin")
	}
	return exit
}

func wrongAnswerKey() error {
	return &fleetclient.Failure{Code: "authority_changed", Dispatch: "not_sent", Message: "this key was minted for another machine · omit --id to mint one here"}
}

func readAnswerInput(stdin io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(stdin, api.QuestionAnswerWireLimit+1))
	if err != nil {
		return nil, fleetclient.Failed("input_unavailable", "not_sent").Error
	}
	if len(raw) > api.QuestionAnswerWireLimit {
		return nil, fleetclient.Failed("input_limit", "not_sent").Error
	}
	return raw, nil
}

func cliAnswerOrigin(ctx context.Context, client *fleetclient.Client, ref string, selectedLogin bool) api.AnswerOrigin {
	ctx, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	origin := api.AnswerOrigin{Kind: api.OriginCLI, CLI: &api.CLIOrigin{SelectedLogin: selectedLogin}}
	caller := fleetclient.Request{Operation: "send", Text: ref}
	preparePeer(ctx, &caller, client)
	if source := caller.PeerSource; source.Foreground != nil {
		origin.CLI.Peer = &api.ReviewPeerOrigin{Session: source.SessionRef(), PaneID: source.PaneID, Foreground: *source.Foreground}
	}
	return origin
}

func answerHostName(client *fleetclient.Client, host string) string {
	for _, machine := range client.Machines() {
		if machine.Handle == host {
			return displaytext.SingleLine(cmp.Or(machine.Label, host))
		}
	}
	return displaytext.SingleLine(host)
}

func requestOptions(request api.Request) []api.Option {
	switch request.Kind {
	case api.RequestApproval:
		return request.Approval.Options
	case api.RequestQuestion:
		return request.Question.Exits
	default:
		panic("unhandled request kind")
	}
}

func optionWords(request api.Request) string {
	var words []string
	if q := request.Question; q != nil {
		for _, field := range q.Fields {
			label := field.ID + ":" + string(field.Kind)
			if field.Required {
				label += "*"
			}
			if field.Choice != nil && field.Choice.Attachments || field.Text != nil && field.Text.Attachments {
				label += "+files"
			}
			words = append(words, label)
		}
	}
	for _, option := range requestOptions(request) {
		label := "[" + option.ID + "] " + option.Label
		if option.Note {
			label += " (takes --note)"
		}
		words = append(words, label)
	}
	return strings.Join(words, "  ")
}

func printAnswerListing(out answerOutput, list api.AnswerListing, store api.StoreIncarnation) {
	width := 0
	if terminal := terminalFile(out.stdout); terminal != nil {
		width, _, _ = term.GetSize(int(terminal.Fd()))
	}
	for _, offer := range list.Offers {
		var ref, requester, summary, options string
		var link string
		switch offer.Kind {
		case api.OfferRequest:
			p := offer.Request
			ref, _ = p.Ref.Ref()
			requester, summary, options = p.Request.Requester.Label, p.Request.Display.Summary, optionWords(p.Request)
			if a := p.Request.Approval; a != nil && a.Operation.URL != nil {
				link = a.Operation.URL.URL
			}
		case api.OfferMessageQuestion:
			p := offer.MessageQuestion
			ref, _ = p.Ref.Ref()
			line, _, _ := strings.Cut(p.Question.Message, "\n")
			requester, summary = "message question", displaytext.SingleLine(line)
			options = fmt.Sprintf("%d fields", len(p.Question.Fields))
		}
		prefix := strings.Join([]string{ref, out.host, out.provider, requester}, "  ")
		room := 80
		if width > 0 {
			room = max(12, width-ansi.StringWidth(prefix)-ansi.StringWidth(options)-4)
		}
		summary = ansi.Truncate(summary, room, "…")
		if link != "" {
			summary = "open " + link
		}
		fmt.Fprintf(out.stdout, "%s  %s  %s\n", prefix, summary, options)
	}
	if list.Unshown > 0 {
		fmt.Fprintf(out.stderr, "a request can't be shown · skid here or on %s may be out of date\n", out.host)
		key := api.OperationKey{Incarnation: store, ID: api.NewUUID()}
		fmt.Fprintf(out.stderr, "stop its turn with: skid stop LIVE_MANAGED_REF --id %s · get the live ref from skid list --json\n", key.String())
	} else if len(list.Offers) == 0 {
		fmt.Fprintln(out.stderr, "nothing awaits an answer")
	}
}

func printWaitAnswer(w io.Writer, offer api.AnswerOffer) {
	var ref string
	var saved api.SavedAddress
	flag := "--stdin"
	switch offer.Kind {
	case api.OfferRequest:
		p := offer.Request
		ref, _ = p.Ref.Ref()
		saved = p.Ref.Conversation
		summary := p.Request.Display.Summary
		if a := p.Request.Approval; a != nil && a.Operation.URL != nil {
			summary = "open " + a.Operation.URL.URL
		}
		fmt.Fprintln(w, summary, " ", optionWords(p.Request))
		for _, line := range append([]string{p.Request.Display.Context}, p.Request.Display.Preview...) {
			if line != "" {
				fmt.Fprintln(w, "  "+line)
			}
		}
		if p.Request.Kind == api.RequestApproval {
			flag = "--option ID"
		}
	case api.OfferMessageQuestion:
		p := offer.MessageQuestion
		ref, _ = p.Ref.Ref()
		saved = p.Ref.Conversation
		line, rest, multiline := strings.Cut(strings.TrimSuffix(p.Question.Message, "\n"), "\n")
		fmt.Fprintln(w, displaytext.SingleLine(line))
		if multiline {
			n := strings.Count(rest, "\n") + 1
			noun := "lines"
			if n == 1 {
				noun = "line"
			}
			fmt.Fprintf(w, "  … %d more %s\n", n, noun)
		}
	}
	if flag == "--stdin" {
		address, _ := api.EncodeLifecycleReference(saved)
		fmt.Fprintf(w, "see its fields with: skid answer %s --json\n", address)
	}
	fmt.Fprintf(w, "answer with: skid answer %s %s\n", ref, flag)
	if offer.Kind == api.OfferRequest && offer.Request.Request.Kind == api.RequestQuestion {
		for _, option := range offer.Request.Request.Question.Exits {
			fmt.Fprintf(w, "or %s with: skid answer %s --option %s\n", option.Label, ref, option.ID)
		}
	}
}
func stageAnswerFields(ctx context.Context, client *fleetclient.Client, paths map[string][]string, page fleetclient.ManagedView, answer api.Answer) error {
	fields := *answer.Fields
	invalid := invalidAnswerInput("the answer is malformed")
	for _, field := range fields {
		if field.Text != nil && field.Text.Attachments != nil || field.Choice != nil && field.Choice.Attachments != nil {
			return invalid
		}
	}
	for id := range paths {
		if _, ok := fields[id]; !ok {
			return invalidAnswerInput("stdin doesn't answer field " + displaytext.SingleLine(id))
		}
	}
	type answerFile struct {
		field string
		file  *fleetclient.ReviewAttachmentFile
	}
	var staged []answerFile
	for _, id := range slices.Sorted(maps.Keys(paths)) {
		field := fields[id]
		var attachments *[]api.ReviewAttachment
		switch {
		case field.Kind == api.FieldChoice && field.Choice != nil:
			attachments = &field.Choice.Attachments
		case field.Kind == api.FieldText && field.Text != nil:
			attachments = &field.Text.Attachments
		default:
			return invalid
		}
		for _, path := range paths[id] {
			file, err := fleetclient.OpenQuestionAttachment(path)
			if err != nil {
				return fleetclient.Failed("invalid_attachment", "not_sent").Error
			}
			defer file.Close()
			*attachments = append(*attachments, file.Descriptor)
			staged = append(staged, answerFile{field: id, file: file})
		}
	}
	if !answer.Valid() {
		return invalid
	}
	for index, part := range staged {
		question := api.AttachmentQuestion{Kind: api.AttachmentRequest, Request: &api.RequestFile{Handle: answer.Handle, Field: part.field}}
		if err := client.UploadAnswerAttachment(ctx, *page.Target, page.Epoch, answer.Action, index, question, part.file); err != nil {
			return answerNotSent(err)
		}
	}
	return nil
}

func sendMessageQuestion(ctx context.Context, client *fleetclient.Client, session fleetclient.AnswerSession, page fleetclient.ManagedView, ref api.MessageQuestionRef, key api.OperationKey, paths []string, data []byte) (api.MessageQuestionReceipt, error) {
	var receipt api.MessageQuestionReceipt
	var form struct {
		Decision api.MessageQuestionDecision `json:"decision" required:"true"`
		Mode     api.MessageQuestionMode     `json:"mode,omitempty"`
		Fields   []struct {
			Ordinal         int      `json:"ordinal" required:"true"`
			Values          []string `json:"values" required:"true"`
			AttachmentCount int      `json:"attachmentCount,omitempty"`
		} `json:"fields,omitempty"`
	}
	invalid := fleetclient.Failed("invalid_input", "not_sent").Error
	if strictjson.Decode(data, &form) != nil {
		return receipt, invalid
	}
	in := api.MessageQuestionAnswer{ActionID: key.ID, Epoch: ref.WriterEpoch,
		SessionProtocol: api.ManagedSessionProtocol, Target: *page.Target, Decision: form.Decision, Mode: form.Mode}
	op := api.ReviewAttachmentOperation(string(form.Mode), page.CurrentRoot, false)
	if form.Mode == api.MessageQuestionDirect && !slices.Contains(page.Modes, "direct") {
		op = "queue"
	}
	routes := []fleetclient.AttachmentRoute{{Provider: in.Target.Foreground.Provider, Operation: op, Types: page.AttachmentTypes[op]}}
	if op == "steer" && slices.Contains(page.Modes, "queue") {
		routes = append(routes, fleetclient.AttachmentRoute{Provider: in.Target.Foreground.Provider, Operation: "queue", Types: page.AttachmentTypes["queue"]})
	}
	var files []*fleetclient.ReviewAttachmentFile
	var parts []api.ReviewAttachment
	for _, field := range form.Fields {
		if field.AttachmentCount < 0 || field.AttachmentCount > len(paths)-len(files) {
			return receipt, invalid
		}
		answer := api.ReviewQuestionAnswer{Ordinal: field.Ordinal, Values: field.Values}
		for range field.AttachmentCount {
			file, err := fleetclient.PrepareReviewAttachment(ctx, paths[len(files)], routes, parts)
			if err != nil {
				return receipt, fleetclient.Failed("invalid_attachment", "not_sent").Error
			}
			defer file.Close()
			files = append(files, file)
			parts = append(parts, file.Descriptor)
			answer.Attachments = append(answer.Attachments, file.Descriptor)
		}
		in.Fields = append(in.Fields, answer)
	}
	if len(files) != len(paths) || !in.Valid() {
		return receipt, invalid
	}
	question := api.AttachmentQuestion{Kind: api.AttachmentMessageQuestion, MessageQuestion: &api.MessageQuestionFile{ID: ref.QuestionID}}
	for i, file := range files {
		if err := client.UploadAnswerAttachment(ctx, in.Target, in.Epoch, in.ActionID, i, question, file); err != nil {
			return receipt, answerNotSent(err)
		}
	}
	return session.AnswerMessageQuestion(ctx, ref, key, in)
}
