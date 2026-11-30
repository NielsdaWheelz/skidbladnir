package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrInputInvalid  = errors.New("invalid terminal input")
	ErrTargetChanged = errors.New("terminal target changed")
	ErrUnavailable   = errors.New("terminal unavailable")
	ErrWriteUnknown  = errors.New("terminal input delivery is unknown")
)

const (
	inputWrittenMarker     = "SKIDBLADNIR_INPUT_WRITTEN"
	inputUnavailableMarker = "SKIDBLADNIR_INPUT_UNAVAILABLE"
)

type PaneTarget struct {
	SessionID string
	PaneID    string
	Server    ServerIdentity
}

type Capture struct {
	Text      string
	Alternate bool
	Truncated bool
}

func (target PaneTarget) condition() string {
	return andFormatConditions(append(sessionLifetimeConditions(target.SessionID, target.Server), "#{==:#{pane_id},"+formatLiteral(target.PaneID)+"}"))
}

// refusal is the else branch of a guard that extends target.condition(). It
// prints marker when the target still holds, so only the extension failed, and
// identityMismatchMarker when the target itself changed.
func (target PaneTarget) refusal(marker string) string {
	return commandText("if-shell", "-F", "-t", target.SessionID, target.condition(),
		commandText("display-message", "-p", "-l", marker), commandText("display-message", "-p", "-l", identityMismatchMarker))
}

// CapturePane is the public plain-text read: the retained tail, at most
// maxBytes, or the visible screen of an alternate-screen program, under the
// exact target guard. The gateway bounds maxBytes.
func (client Client) CapturePane(ctx context.Context, target PaneTarget, maxBytes int) (Capture, error) {
	pane := commandToken(target.PaneID)
	branch := "display-message -p -t " + pane + " '#{alternate_on} #{history_size} #{?history_collected,1,0}' ; " + commandText("if-shell", "-F", "-t", target.PaneID, "#{alternate_on}",
		"capture-pane -p -J -t "+pane, "capture-pane -p -J -t "+pane+" -S -"+strconv.Itoa(maxBytes))
	tail := captureTail{limit: maxBytes}
	output := captureOutput{body: &tail}
	command := client.command(ctx, nil, "if-shell", "-F", "-t", target.SessionID, target.condition(), branch, "display-message -p -l '"+identityMismatchMarker+"'")
	command.Stdout = &output
	if err := command.Run(); err != nil {
		return Capture{}, ErrUnavailable
	}
	if output.header == identityMismatchMarker {
		return Capture{}, ErrTargetChanged
	}
	// The pane's retained row count cannot reveal prior ring eviction.
	// tmux reports such eviction through its history_collected counter.
	fields := strings.Fields(output.header)
	if len(fields) != 3 {
		return Capture{}, ErrUnavailable
	}
	mode, rows, discarded := fields[0], fields[1], fields[2]
	historyRows, err := strconv.Atoi(rows)
	if err != nil || historyRows < 0 || mode != "0" && mode != "1" || discarded != "0" && discarded != "1" {
		return Capture{}, ErrUnavailable
	}
	text := strings.TrimSuffix(string(tail.bytes), "\n")
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return Capture{Text: text, Alternate: mode == "1", Truncated: tail.truncated || mode == "0" && (historyRows > maxBytes || discarded == "1")}, nil
}

// Paste stages a unique buffer before the caller's final foreground check.
// Both paste and submit are inside one successful lifetime/active-pane branch.
// The gateway bounds text.
func (client Client) Paste(ctx context.Context, target PaneTarget, text string, revalidate func() error) error {
	return client.withPasteBuffer(ctx, target, text, func(paste string) error {
		if err := revalidate(); err != nil {
			return err
		}
		return client.write(ctx, target, paste+" ; "+commandText("send-keys", "-t", target.PaneID, "Enter"))
	})
}

// PasteEditor sends only the bracketed paste. The frame proving focus and
// caret must still be current when tmux writes the buffer.
func (client Client) PasteEditor(ctx context.Context, target PaneTarget, text string, inspect func() (EditorState, error)) error {
	return client.withPasteBuffer(ctx, target, text, func(paste string) error {
		state, err := inspect()
		if err != nil {
			return err
		}
		return client.write(ctx, target, paste, "#{==:"+editorFormat+","+formatLiteral(state.stamp)+"}")
	})
}

func (client Client) withPasteBuffer(ctx context.Context, target PaneTarget, text string, send func(string) error) error {
	var entropy [16]byte
	rand.Read(entropy[:]) // never fails since go 1.24
	name := "skid-input-" + hex.EncodeToString(entropy[:])
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = client.Run(cleanup, "clear-terminal-input", "delete-buffer", "-b", name) // justify-ignore-error: bounded cleanup only removes this operation's transient buffer; tmux may already be unavailable.
	}()
	load := client.command(ctx, nil, "load-buffer", "-b", name, "-")
	load.Stdin = strings.NewReader(text)
	if err := load.Run(); err != nil {
		return ErrUnavailable
	}
	return send(commandText("paste-buffer", "-p", "-r", "-d", "-b", name, "-t", target.PaneID))
}

// Keys sends named keys; an unknown name is ErrInputInvalid. The gateway
// bounds their count.
func (client Client) Keys(ctx context.Context, target PaneTarget, keys []string) error {
	encoded := make([]string, 0, len(keys))
	for _, key := range keys {
		switch key {
		case "enter":
			encoded = append(encoded, "Enter")
		case "escape":
			encoded = append(encoded, "Escape")
		case "ctrl-c":
			encoded = append(encoded, "C-c")
		case "up":
			encoded = append(encoded, "Up")
		case "down":
			encoded = append(encoded, "Down")
		case "left":
			encoded = append(encoded, "Left")
		case "right":
			encoded = append(encoded, "Right")
		case "tab":
			encoded = append(encoded, "Tab")
		case "backspace":
			encoded = append(encoded, "BSpace")
		case "page-up":
			encoded = append(encoded, "PPage")
		case "page-down":
			encoded = append(encoded, "NPage")
		default:
			return ErrInputInvalid
		}
	}
	return client.write(ctx, target, "send-keys -t "+commandToken(target.PaneID)+" "+strings.Join(encoded, " "))
}

func (client Client) write(ctx context.Context, target PaneTarget, branch string, conditions ...string) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	// A dead pane is positively unavailable; a different active pane/lifetime is stale.
	condition := andFormatConditions(append([]string{target.condition(), "#{==:#{pane_dead},0}"}, conditions...))
	var output strings.Builder
	command := client.command(ctx, nil, "if-shell", "-F", "-t", target.SessionID, condition, branch+" ; display-message -p -l '"+inputWrittenMarker+"'", target.refusal(inputUnavailableMarker))
	command.Stdout = &output
	if err := command.Start(); err != nil {
		return ErrUnavailable
	}
	if err := command.Wait(); err != nil {
		return ErrWriteUnknown
	}
	switch strings.TrimSuffix(output.String(), "\n") {
	case inputWrittenMarker:
		return nil
	case identityMismatchMarker:
		return ErrTargetChanged
	case inputUnavailableMarker:
		return ErrUnavailable
	default:
		return ErrWriteUnknown
	}
}

// captureOutput keeps the small protocol header separate from the bounded body.
type captureOutput struct {
	header     string
	headerDone bool
	body       io.Writer
}

func (output *captureOutput) Write(contents []byte) (int, error) {
	count := len(contents)
	if !output.headerDone {
		header, rest, found := strings.Cut(string(contents), "\n")
		output.header += header
		if len(output.header) > 128 {
			return 0, errors.New("invalid capture header")
		}
		if !found {
			return count, nil
		}
		output.headerDone = true
		contents = []byte(rest)
	}
	_, err := output.body.Write(contents)
	return count, err
}

// captureTail bounds memory while tmux emits a potentially large retained tail.
type captureTail struct {
	bytes     []byte
	limit     int
	truncated bool
}

func (tail *captureTail) Write(contents []byte) (int, error) {
	count := len(contents)
	if len(tail.bytes)+count > tail.limit {
		tail.truncated = true
	}
	if count >= tail.limit {
		tail.bytes = append(tail.bytes[:0], contents[count-tail.limit:]...)
		return count, nil
	}
	if overflow := len(tail.bytes) + count - tail.limit; overflow > 0 {
		tail.bytes = tail.bytes[overflow:]
	}
	tail.bytes = append(tail.bytes, contents...)
	return count, nil
}
