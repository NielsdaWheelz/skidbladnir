package terminalclient

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestVisitChords(t *testing.T) {
	tests := []struct {
		name    string
		reads   []string
		sent    string
		command string
	}{
		{"app chord", []string{"before\x02xafter"}, "before\x02xafter", ""},
		{"detach across reads", []string{"before\x1d", "dafter"}, "before", "detach"},
		{"kitty detach split", []string{"\x1b[93;", "5u\x1b", "[100u"}, "", "detach"},
		{"modify-other-keys detach", []string{"\x1b[27;5;93~\x1b[27;1;100~"}, "", "detach"},
		{"close", []string{"\x1dx"}, "", "close"},
		{"new with tail", []string{"before\x1dn\rafter"}, "before", "new"},
		{"clone across reads", []string{"\x1b[93;5u\x1b[9", "9;1u\r"}, "", "clone"},
		{"draft repeat and release", []string{"\x1d\x1b[110;1:2u\x1b[110;1:3u"}, "", ""},
		{"draft letters in work", []string{"nc\r"}, "nc\r", ""},
		{"literal prefix", []string{"\x1d\x1dx"}, "\x1dx", ""},
		{"unrelated key", []string{"\x1b[93;5ua"}, "", ""},
		{"unicode suffix split", []string{"a\x1d\xe7", "\x95\x8cb"}, "ab", ""},
		{"alt unicode suffix", []string{"a\x1d\x1béb"}, "ab", ""},
		{"split paste markers", []string{"\x1b[2", "00~\x1dd\x1dn\x1dc\x1b[93;5u\x1b[100u\x1b[20", "1~\x1dd"}, pasteStart + "\x1dd\x1dn\x1dc\x1b[93;5u\x1b[100u" + pasteEnd, "detach"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var keys visitKeys
			var route stageNavigation
			var sent []byte
			var command string
			for _, read := range tt.reads {
				if command != "" {
					t.Fatalf("early %s", command)
				}
				detach, err := route.read(&keys, []byte(read), false, func(data []byte) error {
					sent = append(sent, data...)
					return nil
				})
				draft, requested := errors.AsType[DraftRequested](err)
				switch {
				case errors.Is(err, ErrCloseRequested):
					command = "close"
				case requested && draft.Clone:
					command = "clone"
				case requested:
					command = "new"
				case err != nil:
					t.Fatal(err)
				case detach:
					command = "detach"
				}
			}
			if command != tt.command || string(sent) != tt.sent {
				t.Errorf("command %q, guest %q; want %q, %q", command, sent, tt.command, tt.sent)
			}
		})
	}
}

func TestParkDiscardOwnsSplitPasteAndBlur(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	if _, err := write.WriteString("\x1b[O\x1b[I\x1b[20"); err != nil {
		t.Fatal(err)
	}
	var input ReviewInput
	park, err := input.Park(context.Background(), read, []byte("\r"))
	if err != nil || !park.Ignored || !park.Blurred {
		t.Fatalf("park = %+v, %v; want ignored input and a blur", park, err)
	}
	work := input.ReturnToWork()
	if got := work([]byte("0~\x1dc\r" + pasteEnd + "new")); string(got) != "new" {
		t.Fatalf("new reader got %q, want only new", got)
	}
}

// A review and its restored reader may each split a paste across physical
// reads. Only the reader that received the opener owns its continuation.
func TestReviewReturnFraming(t *testing.T) {
	var input ReviewInput
	input.Track([]byte("\x1b[20"))
	work := input.ReturnToWork()
	for _, step := range []struct{ in, want string }{
		{"0~y\r\x1b[20", ""},
		{"1~a\x1b[20", "a\x1b[20"},
		{"0~new", "0~new"},
	} {
		got := work([]byte(step.in))
		if string(got) != step.want {
			t.Fatalf("restored input %q, want %q", got, step.want)
		}
		input.Track(got)
	}
	if !input.keys.pasting {
		t.Fatal("restored reader lost its own paste")
	}
}

func TestReopenReviewDuringReturnPaste(t *testing.T) {
	var input ReviewInput
	input.Track([]byte(pasteStart + "early"))
	work := input.ReturnToWork()
	if got := work([]byte("still pasted")); len(got) != 0 {
		t.Fatalf("restored work got %q", got)
	}
	input.question = 1
	var keys string
	input.scan([]byte("y"+pasteEnd+"n"), 1, func(s ReviewStroke) { keys += s.Key })
	if keys != "n" {
		t.Fatalf("second review got %q, want the fresh n", keys)
	}
}
