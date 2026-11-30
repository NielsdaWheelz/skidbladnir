package agentcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// ErrNativePasteUnverifiable is a pre-effect refusal of an opaque successor.
var ErrNativePasteUnverifiable = errors.New("the native prompt cannot display this paste in full")

// NativeReviewEditor returns a positive revision only for an ordinary stock
// composer with a witnessed caret. A draft can hide Codex's idle indicator.
func (service *Service) NativeReviewEditor(ctx context.Context, session sessions.Session) (api.Activity, int64, error) {
	if session.Agent == nil || session.Connection != nil || session.Agent.WorkerSocket != "" {
		return api.ActivityUnknown, 0, nil
	}
	frame, err := service.sessions.ObservePane(ctx, session)
	if err != nil {
		return api.ActivityUnknown, 0, err
	}
	activity, draft, ok := nativeEditor(session.Agent.Provider, frame)
	if !ok {
		return activity, 0, nil
	}
	return activity, draft.revision(), nil
}

// NativeReviewInsert stages one paste, checks the exact preimage and waits
// for the native editor to display the literal splice with its new caret.
// After dispatch, only that postimage can turn an unknown into inserted.
func (service *Service) NativeReviewInsert(ctx context.Context, session sessions.Session, revision int64, text string) error {
	if session.Agent == nil || session.Connection != nil || session.Agent.WorkerSocket != "" || revision <= 0 {
		return sessions.ErrTerminalScreenChanged
	}
	// Only LF has a literal, verifiable presentation among terminal controls.
	if text == "" || !utf8.ValidString(text) {
		return ErrInvalidInput
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) {
		return ErrNativePasteUnverifiable
	}
	provider := session.Agent.Provider
	var want editorText
	var generation uint64
	err := service.sessions.PasteTerminalEditor(ctx, session, text, func(frame tmuxclient.PaneObservation) error {
		_, draft, ok := nativeEditor(provider, frame)
		if !ok || draft.revision() != revision {
			return sessions.ErrTerminalScreenChanged
		}
		generation = frame.Editor.Generation
		want = editorText{before: draft.before + text, after: draft.after}
		// Stock Codex and Claude fold these pastes into opaque references.
		if provider == agentruntime.ProviderCodex && utf8.RuneCountInString(text) > 1000 ||
			provider == agentruntime.ProviderClaude && strings.Count(text, "\n") >= 3 {
			return ErrNativePasteUnverifiable
		}
		// An extra wrap or a scrolled-out row hides a literal line boundary.
		lines := strings.Split(want.before+want.after, "\n")
		if len(lines) > frame.Height-3 || want.folded() {
			return ErrNativePasteUnverifiable
		}
		for _, line := range lines {
			if ansi.StringWidth(line) >= frame.Width-2 {
				return ErrNativePasteUnverifiable
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// tmux acknowledges the write before the provider paints. Reobserve for
	// up to one second, at 25 ms intervals, without writing another byte.
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		frame, err := service.sessions.ObservePane(ctx, session)
		if err != nil {
			return sessions.ErrTerminalWriteUnknown
		}
		if frame.Editor != nil && frame.Editor.Generation != generation {
			if _, got, ok := nativeEditor(provider, frame); ok && got == want {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return sessions.ErrTerminalWriteUnknown
		case <-tick.C:
		}
	}
}

// editorText holds the ordinary editor's displayed rows on each side of its
// caret. No history, footer, placeholder or painted cursor enters the splice.
type editorText struct{ before, after string }

func (draft editorText) folded() bool {
	value := draft.before + draft.after
	return strings.Contains(value, "[Pasted ") || strings.Contains(value, "[Image #")
}

func (draft editorText) revision() int64 {
	// A repaint of the footer can advance tmux's generation without changing
	// the draft. NUL cannot occur in captured editor text. Keep the digest a
	// positive integer that every JSON client can return exactly.
	digest := sha256.Sum256([]byte(draft.before + "\x00" + draft.after))
	return 1 + int64(binary.BigEndian.Uint64(digest[:])>>12)
}

func nativeEditor(provider agentruntime.Provider, frame tmuxclient.PaneObservation) (api.Activity, editorText, bool) {
	screen := parseScreen(frame)
	read := readProvider(provider, screen)
	cursor := frame.Editor
	if cursor == nil || read.interaction != api.InteractionNone || cursor.Y < read.inputFirst || cursor.Y >= read.inputEnd ||
		cursor.X < 2 || cursor.X >= frame.Width || screen.rows[cursor.Y].presence != rowParsed ||
		(read.composer != composerEmpty && read.composer != composerDraft) {
		return read.activity, editorText{}, false
	}
	claude := provider == agentruntime.ProviderClaude
	at := screen.rows[cursor.Y].cell(cursor.X)
	if at.text == "" || (claude && !at.style.reverse) || (!claude && !cursor.Visible) {
		return read.activity, editorText{}, false
	}
	if read.composer == composerEmpty {
		return read.activity, editorText{}, cursor.X == 2 && cursor.Y == read.inputFirst && read.inputEnd == read.inputFirst+1
	}
	var text strings.Builder
	var caret int
	for r := read.inputFirst; r < read.inputEnd; r++ {
		row := screen.rows[r]
		if row.presence != rowParsed {
			return read.activity, editorText{}, false
		}
		if r > read.inputFirst {
			text.WriteByte('\n')
		}
		end := len(row.cells)
		if r == cursor.Y {
			// tmux drops unpainted trailing spaces. The terminal cursor still
			// measures every space to its left. Claude paints one inverse blank
			// at the end of a line.
			end = max(end, cursor.X)
			if claude && end == cursor.X+1 && at.text == " " {
				end--
			}
		}
		for x := 2; x < end; x++ {
			c := row.cell(x)
			if c.style.bold || c.style.dim || c.style.fg.kind != colorDefault ||
				(c.style.reverse && !(claude && r == cursor.Y && (x == cursor.X || c.text == ""))) {
				return read.activity, editorText{}, false
			}
			if r == cursor.Y && x == cursor.X {
				caret = text.Len()
			}
			text.WriteString(c.text)
		}
		if r == cursor.Y && end == cursor.X {
			caret = text.Len()
		}
	}
	value := text.String()
	draft := editorText{before: value[:caret], after: value[caret:]}
	return read.activity, draft, !draft.folded()
}
