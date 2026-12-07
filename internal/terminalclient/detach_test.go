package terminalclient

import (
	"testing"
	"time"
)

func TestVisitChords(t *testing.T) {
	tests := []struct {
		name    string
		reads   []string
		sent    string
		command bool
	}{
		{"app chord", []string{"before\x02xafter"}, "before\x02xafter", false},
		{"detach across reads", []string{"before\x1d", "dafter"}, "before", true},
		{"kitty detach split", []string{"\x1b[93;", "5u\x1b", "[100u"}, "", true},
		{"modify-other-keys detach", []string{"\x1b[27;5;93~\x1b[27;1;100~"}, "", true},
		{"alternate prefix x", []string{"\x1dx"}, "\x1dx", false},
		{"literal prefix", []string{"\x1d\x1dx"}, "\x1dx", false},
		{"unrelated key", []string{"\x1b[93;5ua"}, "\x1b[93;5ua", false},
		{"split paste markers", []string{"\x1b[2", "00~\x1dd\x1b[93;5u\x1b[100u\x1b[20", "1~\x1dd"}, pasteStart + "\x1dd\x1b[93;5u\x1b[100u" + pasteEnd, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var keys visitKeys
			var sent []byte
			for i, read := range tt.reads {
				out, command := keys.read([]byte(read), time.Now())
				sent = append(sent, out...)
				if i < len(tt.reads)-1 && command {
					t.Fatalf("early command %t on read %d", command, i)
				}
				if i == len(tt.reads)-1 && command != tt.command {
					t.Errorf("command = %t, want %t", command, tt.command)
				}
			}
			if string(sent) != tt.sent {
				t.Errorf("forwarded %q, want %q", sent, tt.sent)
			}
		})
	}
}
