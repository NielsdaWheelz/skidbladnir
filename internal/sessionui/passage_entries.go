package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/charmbracelet/x/ansi"
)

func elapsedLabel(d time.Duration) string {
	s := int(d / time.Second)
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
	case s >= 60:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	case d > 0 && d < 10*time.Second && d%time.Second != 0:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", d.Seconds()), "0"), ".") + "s"
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func mainBlock(b api.ReviewBlock) bool { return b.Source.NativeThread == "" }
func isStrip(b api.ReviewBlock) bool   { return b.Role == "prompt" }
func reply(b api.ReviewBlock) bool     { return b.Role == "reply" }

type stepFacts struct {
	api.ReviewStep
	key     stepKey
	first   int
	files   []string
	hasBody bool
}

type ledgerTurnKey struct {
	origin api.ReviewConversation
	id     string
}

type stepKey struct {
	turn     ledgerTurnKey
	work, id string
	unplaced bool
}

type ledgerDepth uint8

const (
	depthOutline ledgerDepth = iota + 1
	depthTalk
	depthWork
	depthAll
)

type ledgerTurn struct {
	api.ReviewTurn
	key                   ledgerTurnKey
	header                int
	steps                 int
	added, removed        int
	changed, live, active bool
	tally, author         string
	millis                int64
	ticks                 []*stepFacts
}

type entry struct {
	step    *stepFacts
	turn    *ledgerTurn
	prompt  int
	changes bool
}

func (e entry) state() string {
	if state := string(e.step.State); state != "" && (state != "running" || e.turn == nil || e.turn.live) {
		return state
	}
	return "unknown"
}

func (e entry) essential() bool {
	if e.step == nil {
		return false
	}
	return e.step.RequestID != "" || e.state() == "running" || e.state() == "failed"
}

func entries(page api.ReviewPage) []entry {
	out := make([]entry, len(page.Blocks))
	steps := make(map[stepKey]*stepFacts)
	turns := make(map[ledgerTurnKey]*ledgerTurn, len(page.Turns))
	for _, turn := range page.Turns {
		key := ledgerTurnKey{id: turn.ID}
		if turn.Origin != nil {
			key.origin = *turn.Origin
		}
		turns[key] = &ledgerTurn{ReviewTurn: turn, key: key, header: -1, live: turn.Origin == nil && turn.State == "running"}
	}
	workspace := strings.TrimSuffix(page.WorkspaceCWD, "/") + "/"
	edited := make(map[api.ReviewWork]bool)
	var chronological []*ledgerTurn
	last := &ledgerTurn{header: -1}
	prompts := 0
	for i, b := range page.Blocks {
		turn := last
		if id := b.Source.Turn; id != "" && (page.WorkID != "" || mainBlock(b)) {
			key := ledgerTurnKey{id: id}
			if origin := b.Source.OriginThread; origin != "" {
				key.origin = api.ReviewConversation{Provider: b.Source.Provider, Account: b.Source.Account, Thread: origin}
			}
			turn = turns[key]
			if turn == nil {
				turn = &ledgerTurn{key: key, header: -1, live: b.Source.OriginThread == "" && id == page.CurrentRoot}
				turns[key] = turn
			}
			last = turn
		}
		out[i].turn = turn
		if !turn.active {
			turn.active = true
			chronological = append(chronological, turn)
		}
		if isStrip(b) {
			if !page.ClippedBefore && !page.OmittedBefore {
				prompts++
				out[i].prompt = prompts
			}
			continue
		}
		if turn.header < 0 {
			turn.header = i
		}
		if reply(b) {
			if b.Step != nil && b.Step.Actor != nil && b.Step.Actor.Name != "" {
				turn.author = displaytext.SingleLine(b.Step.Actor.Name)
			}
			continue
		}
		s := b.Step
		if s == nil {
			continue
		}
		key := stepKey{turn.key, b.Source.NativeThread, s.ID, b.Unplaced}
		f := steps[key]
		if f == nil {
			f = &stepFacts{ReviewStep: *s, key: key, first: i}
			steps[key] = f
			turn.ticks = append(turn.ticks, f)
		}
		// A result can identify its call without knowing the original verb or object.
		genericResult := s.Verb == api.ReviewCall && f.Verb != "" && f.Verb != api.ReviewCall
		if s.Verb != "" && !genericResult {
			f.Verb = s.Verb
		}
		if s.Object != "" && !genericResult {
			f.Object = displaytext.SingleLine(s.Object)
			if page.WorkspaceCWD != "" && (f.Verb == "read" || f.Verb == "edit" || f.Verb == "write") {
				f.Object = strings.TrimPrefix(f.Object, workspace)
			}
		}
		if s.State != "" {
			f.State = s.State
		}
		if s.Exit != nil {
			f.Exit = s.Exit
		}
		if s.Count != nil {
			f.Count = s.Count
		}
		if s.Plan != nil {
			f.Plan = s.Plan
		}
		if s.Took != nil {
			f.Took = nil
			if s.Took.Millis >= 0 && s.Took.Millis <= int64((1<<63-1)/time.Millisecond) {
				f.Took = s.Took
			}
		}
		if s.Added != nil {
			f.Added = s.Added
		}
		if s.Removed != nil {
			f.Removed = s.Removed
		}
		if s.RequestID != "" {
			f.RequestID = s.RequestID
		}
		if s.Child != "" {
			f.Child = s.Child
		}
		for _, path := range slices.Concat(s.Paths, b.EditFiles) {
			if !slices.Contains(f.files, path) {
				f.files = append(f.files, path)
			}
		}
		f.hasBody = f.hasBody || s.Body != nil
		out[i].step = f
		if s.Verb == "edit" || s.Verb == "write" {
			if work, ok := recordedTurn(page, b); ok && !edited[work] {
				out[i].changes = true
				edited[work] = true
			}
		}
	}
	var previousModel string
	for _, turn := range chronological {
		model := ""
		if turn.Model != "" && turn.Model != previousModel {
			model, previousModel = turn.Model, turn.Model
		}
		switch c := page.Conversation; {
		case turn.author == "" && c != nil && model != "":
			turn.author = identity.Model(c.Provider, model).Mark()
		case turn.author == "" && c != nil:
			turn.author = identity.Provider(c.Provider).Mark()
		// A named actor, or a page without a conversation, has no provider to mark.
		case model != "":
			turn.author = cmp.Or(turn.author, displaytext.SingleLine(page.TabLabel)) + " · " + displaytext.SingleLine(model)
		default:
			turn.author = cmp.Or(turn.author, displaytext.SingleLine(page.TabLabel))
		}
		counts := make(map[string]int)
		var verbs []string
		for _, f := range turn.ticks {
			verb := string(f.Verb)
			if counts[verb] == 0 {
				verbs = append(verbs, verb)
			}
			counts[verb]++
			if f.Added != nil {
				turn.added += *f.Added
				turn.changed = true
			}
			if f.Removed != nil {
				turn.removed += *f.Removed
				turn.changed = true
			}
			if f.Took != nil {
				turn.millis += f.Took.Millis
			}
		}
		turn.steps = len(turn.ticks)
		var words []string
		for _, verb := range verbs {
			words = append(words, fmt.Sprintf("%s %d", verb, counts[verb]))
		}
		turn.tally = strings.Join(words, " · ")
	}
	return out
}

func (e entry) heading() (line, string) {
	s := e.step
	word := ansi.Truncate(displaytext.SingleLine(string(s.Verb)), 6, "…")
	verb := span{text: word + strings.Repeat(" ", 7-ansi.StringWidth(word)), role: quietRole}
	object := span{text: s.Object, role: quietRole}
	figure := []string{}
	switch e.state() {
	case "running":
		verb.role, object.role = frostRole, inkRole
		figure = append(figure, "running")
	case "failed":
		verb.role, object.role = emberRole, inkRole
		if s.Exit == nil {
			figure = append(figure, "failed")
		}
	case "declined", "stopped", "unknown":
		figure = append(figure, e.state())
	}
	if s.RequestID != "" {
		verb.role = emberRole
		return line{verb, object}, "needs you"
	}
	if s.Verb == api.ReviewAllow || s.Verb == api.ReviewDeny || s.Verb == api.ReviewAnswer {
		return line{verb, object}, voiceFigure(&s.ReviewStep)
	}
	if s.Exit != nil {
		if *s.Exit != 0 || e.state() == "failed" {
			figure = append(figure, fmt.Sprintf("exit %d", *s.Exit))
		} else {
			figure = append(figure, "ok")
		}
	}
	if s.Added != nil {
		figure = append(figure, fmt.Sprintf("+%d", *s.Added))
	}
	if s.Removed != nil {
		figure = append(figure, fmt.Sprintf("−%d", *s.Removed))
	}
	if s.Count != nil {
		figure = append(figure, fmt.Sprintf("%d %s", s.Count.Value, s.Count.Unit))
	}
	if s.Plan != nil {
		figure = append(figure, fmt.Sprintf("%d of %d", s.Plan.Current, s.Plan.Total))
	}
	if s.Took != nil {
		figure = append(figure, elapsedLabel(time.Duration(s.Took.Millis)*time.Millisecond))
	}
	return line{verb, object}, strings.Join(figure, " · ")
}
