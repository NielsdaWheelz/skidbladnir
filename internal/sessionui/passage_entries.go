package sessionui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func elapsedLabel(d time.Duration) string {
	s := int(d / time.Second)
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
	case s >= 60:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func mainBlock(b api.ReviewBlock) bool {
	s := b.Source
	return s.NativeThread == "" && (b.WorkID == "" || s.Provider == "codex" && b.WorkID == s.Turn)
}
func isStrip(b api.ReviewBlock) bool { return mainBlock(b) && b.Source.IsPrompt() }
func reply(b api.ReviewBlock) bool {
	return mainBlock(b) && b.Step == nil && (b.Source.IsReply() || b.Source.ItemKind == "plan" || b.Source.ItemKind == "proposed_plan")
}

// Only the native producer can identify bookkeeping; ordinary pane text is opaque.
func progressRoot(b api.ReviewBlock) string {
	if b.Warning || b.Source.NativeThread != "" {
		return ""
	}
	switch {
	case b.Source.Kind == "pane-output" && b.Source.Provider == "codex" && (b.ProgressKind == "usage" || b.ProgressKind == "diff"):
		return b.WorkID
	case b.Source.Kind == "item" && b.Source.Provider == "claude" && b.Source.ItemKind == "usage" && mainBlock(b):
		return b.Source.Turn
	}
	return ""
}

type stepFacts struct {
	api.ReviewStep
	first     int
	files     []string
	lineCount int
}
type entry struct {
	step                *stepFacts
	stretch             int
	over, work, changes bool
	fold, detail        string
}

func phrase(n int, verb, noun string) string {
	if n != 1 {
		if strings.HasSuffix(noun, "search") {
			noun += "es"
		} else {
			noun += "s"
		}
	}
	return fmt.Sprintf("%s %d %s", verb, n, noun)
}

// Entries keep native order. Each call and its independently placed results
// point to the same facts; body extents always belong to the individual block.
func entries(page api.ReviewPage) []entry {
	blocks := page.Blocks
	out := make([]entry, len(blocks))
	steps := make(map[string]*stepFacts)
	edited := make(map[api.ReviewWork]bool)
	for i, b := range blocks {
		if b.IsNativeEdit() {
			if turn, ok := recordedTurn(page, b); ok && !edited[turn] {
				out[i].changes = true
				edited[turn] = true
			}
		}
		s := b.Step
		if s == nil || s.ID == "" {
			continue
		}
		f := steps[s.ID]
		if f == nil {
			f = &stepFacts{ReviewStep: *s, first: i}
			steps[s.ID] = f
		}
		if s.Verb != "" {
			f.Verb = s.Verb
		}
		if s.Object != "" {
			f.Object = s.Object
			if page.WorkspaceCWD != "" && (f.Verb == "read" || f.Verb == "edit" || f.Verb == "write") {
				f.Object = strings.TrimPrefix(f.Object, strings.TrimSuffix(page.WorkspaceCWD, "/")+"/")
			}
		}
		if s.State != "" {
			f.State = s.State
		}
		if s.Exit != nil {
			f.Exit = s.Exit
		}
		if s.Added != nil {
			f.Added = s.Added
		}
		if s.Removed != nil {
			f.Removed = s.Removed
		}
		for _, path := range s.Paths {
			if !slices.Contains(f.files, path) {
				f.files = append(f.files, path)
			}
		}
		for _, path := range b.EditFiles {
			if !slices.Contains(f.files, path) {
				f.files = append(f.files, path)
			}
		}
		for _, cf := range b.CodeFiles {
			if cf.Path != "" && !slices.Contains(f.files, cf.Path) {
				f.files = append(f.files, cf.Path)
			}
		}
		if body := s.Body; body != nil && body.StartByte >= b.StartByte && body.EndByte > b.StartByte && body.EndByte <= b.StartByte+len(b.VisibleText) && body.EndByte > body.StartByte {
			text := b.VisibleText[body.StartByte-b.StartByte : body.EndByte-b.StartByte]
			f.lineCount += strings.Count(text, "\n")
			if !strings.HasSuffix(text, "\n") {
				f.lineCount++
			}
		}
		out[i].step = f
	}
	turns := make(map[string]api.ReviewTurn)
	for _, t := range page.Turns {
		turns[t.ID] = t
	}
	// Pane progress may arrive after several native turns. Attach it by its
	// native root, even when a newer user message is closer on screen.
	type root struct{ provider, thread, turn string }
	type fold struct {
		first, header int
	}
	completed := make(map[root]fold)
	for first := 0; first < len(blocks); {
		end := first + 1
		for end < len(blocks) && !isStrip(blocks[end]) {
			end++
		}
		turn, found := turns[blocks[first].Source.Turn]
		over := end < len(blocks) || found && turn.State != "running" || !found && page.CurrentRoot == ""
		// The trailing run of replies survives only if no step follows it.
		workEnd := end
		if over {
			for i := end - 1; i >= first; i-- {
				if out[i].step != nil || isStrip(blocks[i]) {
					break
				}
				if reply(blocks[i]) {
					workEnd = i
					for workEnd > first && reply(blocks[workEnd-1]) {
						workEnd--
					}
					break
				}
			}
		}
		foldAt := -1
		counts := make(map[string]int)
		files := make(map[string]bool)
		added, removed := 0, 0
		hasDiff := false
		for i := first; i < end; i++ {
			b, e := blocks[i], &out[i]
			e.stretch, e.over = first, over
			if progressRoot(b) != "" {
				continue
			}
			f := e.step
			failure := f != nil && (f.State == "failed" || f.State == "declined")
			warning := b.Warning || b.Source.ItemKind == "warning" || b.Source.ItemKind == "error"
			e.work = i < workEnd && !isStrip(b) && !failure && !warning && (b.MessageQuestion == nil || b.MessageQuestion.Status != "")
			if i < workEnd && !isStrip(b) && foldAt < 0 {
				foldAt = i
			}
			if f != nil && i == f.first {
				counts[f.Verb]++
				if (f.Verb == "edit" || f.Verb == "write") && f.State == "done" {

					paths := f.files
					if len(paths) == 0 && f.Object != "" {
						paths = []string{f.Object}
					}
					for _, path := range paths {
						if page.WorkspaceCWD != "" {
							path = strings.TrimPrefix(path, strings.TrimSuffix(page.WorkspaceCWD, "/")+"/")
						}
						files[path] = true
					}
				}
				if f.Added != nil {
					added += *f.Added
					hasDiff = true
				}
				if f.Removed != nil {
					removed += *f.Removed
					hasDiff = true
				}
			}
		}
		if over && foldAt >= 0 {
			e := &out[foldAt]
			if !isStrip(blocks[first]) {
				e.fold = "earlier work"
			} else {
				e.fold = "worked"
				last := end == len(blocks) || blocks[end].Source.Turn != turn.ID
				if last {
					switch turn.State {
					case "stopped":
						e.fold = "■ stopped"
					case "failed":
						e.fold = "! failed"
					}
					a, err1 := time.Parse(time.RFC3339Nano, turn.StartedAt)
					z, err2 := time.Parse(time.RFC3339Nano, turn.EndedAt)
					if err1 == nil && err2 == nil && !z.Before(a) {
						if turn.State == "failed" || turn.State == "stopped" {
							e.fold += " after"
						}
						e.fold += " " + elapsedLabel(z.Sub(a))
					}
				}
				var desc []string
				for _, kind := range []struct{ verb, word, noun string }{{"run", "ran", "command"}, {"read", "read", "file"}, {"search", "ran", "search"}, {"web", "ran", "web search"}, {"fetch", "fetched", "resource"}, {"ask", "asked", "agent"}, {"plan", "updated", "plan"}, {"call", "called", "tool"}} {
					if n := counts[kind.verb]; n != 0 {
						desc = append(desc, phrase(n, kind.word, kind.noun))
					}
				}
				if len(files) > 0 {
					desc = append(desc, phrase(len(files), "changed", "file"))
				}
				if len(desc) > 0 {
					e.fold += " · " + strings.Join(desc, ", ")
				}
				if hasDiff {
					e.detail = fmt.Sprintf("+%d −%d", added, removed)
					if len(files) == 1 {
						for path := range files {
							e.detail = displaytext.SingleLine(filepath.Base(path)) + " " + e.detail
						}
					}
				}
			}
		}
		b := blocks[first]
		if over && b.Source.Kind == "item" && mainBlock(b) && b.Source.Turn != "" && b.Source.Turn != page.CurrentRoot && (!found || turn.State != "running") {
			// A retained page may begin at the final answer, with its prompt on
			// the previous page. The native item still identifies the same root.
			header := foldAt
			if header < 0 && workEnd < end && reply(blocks[workEnd]) && blocks[workEnd].Source.Turn == b.Source.Turn {
				header = workEnd
			}
			completed[root{b.Source.Provider, b.Source.Thread, b.Source.Turn}] = fold{first, header}
		}
		first = end
	}
	for i, b := range blocks {
		turn := progressRoot(b)
		if turn == "" {
			continue
		}
		key := root{b.Source.Provider, b.Source.Thread, turn}
		f, ok := completed[key]
		if !ok {
			continue
		}
		e := &out[i]
		e.stretch, e.over, e.work = f.first, true, true
		if f.header < 0 {
			f.header = i
			completed[key] = f
		}
		if out[f.header].fold == "" {
			out[f.header].fold = "turn details"
		}
	}
	return out
}

func (e entry) state() string {
	if e.step.Verb == "think" {
		return ""
	}
	state := e.step.State
	if state == "" || state == "running" {
		if e.over {
			return "stopped"
		}
		return "running"
	}
	return state
}

func (e entry) heading() (line, string) {
	s := e.step
	verb, object := span{text: fmt.Sprintf("%-6s ", s.Verb), role: quietRole}, span{text: s.Object, role: quietRole}
	outcome := ""
	switch state := e.state(); state {
	case "running":
		verb.role, object.role = frostRole, inkRole
	case "failed":
		verb.role, object.role = emberRole, inkRole
		outcome = "failed"
		if s.Exit != nil {
			outcome = fmt.Sprintf("exit %d", *s.Exit)
		}
	case "declined":
		object.strike = true
		outcome = "declined"
	case "stopped":
		outcome = "stopped"
	case "done":
		if s.Added != nil && s.Removed != nil {
			outcome = fmt.Sprintf("+%d −%d", *s.Added, *s.Removed)
		} else if s.lineCount > 0 {
			outcome = fmt.Sprint(s.lineCount, " line")
			if s.lineCount != 1 {
				outcome += "s"
			}
		}
	}
	return line{verb, object}, outcome
}
