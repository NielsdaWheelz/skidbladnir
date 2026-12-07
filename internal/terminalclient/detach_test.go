package terminalclient

import "testing"

func TestVisitChords(t *testing.T) {
	tests := []struct {
		name    string
		stage   bool
		reads   []string
		sent    string
		command byte
	}{
		{"close", false, []string{"before\x02xafter"}, "before", 'x'},
		{"stage close across reads", true, []string{"before\x02", "xafter"}, "before", 'x'},
		{"kitty close", true, []string{"\x1b[98;5u", "\x1b[120u"}, "", 'x'},
		{"explicit kitty modifiers", false, []string{"\x02\x1b[120;1u"}, "", 'x'},
		{"modify-other-keys close", false, []string{"\x1b[27;5;98~\x1b[27;1;120~"}, "", 'x'},
		{"detach", true, []string{"\x02dafter"}, "", 'd'},
		{"alternate detach", false, []string{"\x1b[93;5u\x1b[100u"}, "", 'd'},
		{"alternate prefix x", false, []string{"\x1dx"}, "\x1dx", 0},
		{"literal prefix", false, []string{"\x02\x02x"}, "\x02x", 0},
		{"unrelated key", true, []string{"\x1b[98;5ua"}, "\x1b[98;5ua", 0},
		{"split paste markers", true, []string{"\x1b[2", "00~\x02x\x1b[98;5u\x1b[120u\x1b[20", "1~\x02x"}, pasteStart + "\x02x\x1b[98;5u\x1b[120u" + pasteEnd, 'x'},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var keys visitKeys
			var sent []byte
			for i, read := range tt.reads {
				out, command := keys.read([]byte(read), tt.stage)
				sent = append(sent, out...)
				if i < len(tt.reads)-1 && command != 0 {
					t.Fatalf("early command %q on read %d", command, i)
				}
				if i == len(tt.reads)-1 && command != tt.command {
					t.Errorf("command = %q, want %q", command, tt.command)
				}
			}
			if string(sent) != tt.sent {
				t.Errorf("forwarded %q, want %q", sent, tt.sent)
			}
		})
	}
}
