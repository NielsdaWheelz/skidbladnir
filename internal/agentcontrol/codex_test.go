package agentcontrol

import (
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestCodexComposerBorders(t *testing.T) {
	const width = 80
	rule := "\x1b[38;2;128;128;128m" + strings.Repeat("─", width)
	prompt := "\x1b[1;2m› \x1b[0mtest prompt"
	working := "\x1b[1m•\x1b[0m \x1b[2mWorking (12s • \x1b[0;1mesc\x1b[0;2m to interrupt)"
	completed := "\x1b[2m▸ Worked for 1m 21s • 09:27"
	empty := "\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything"
	draft := "\x1b[1m›\x1b[0m Ask Codex to do anything"
	for _, test := range []struct {
		name               string
		transcript         []string
		top, input, bottom string
		activity           api.Activity
		composer           composer
	}{
		{"working", []string{prompt, working}, rule, empty, rule, api.ActivityWorking, composerEmpty},
		{"completed", []string{prompt, completed}, rule, empty, rule, api.ActivityIdle, composerEmpty},
		{"expanded clock", []string{prompt, "\x1b[2m▾ Dec 6 at 9:27 PM"}, rule, empty, rule, api.ActivityIdle, composerEmpty},
		{"new prompt after completion", []string{completed, prompt}, rule, empty, rule, api.ActivityUnknown, composerEmpty},
		{"other disclosure", []string{prompt, "\x1b[2m▸ Worked for someone"}, rule, empty, rule, api.ActivityUnknown, composerEmpty},
		{"typed placeholder", []string{working}, rule, draft, rule, api.ActivityWorking, composerDraft},
		{"incomplete border", []string{working}, strings.TrimSuffix(rule, "─"), empty, rule, api.ActivityUnknown, composerUnknown},
		{"blank padding", []string{working}, "", empty, "", api.ActivityWorking, composerEmpty},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := append(test.transcript, test.top, test.input, test.bottom,
				"  model · directory", "  context used", "  \x1b[1m?\x1b[0m for shortcuts")
			frame := tmux.PaneObservation{Width: width, Height: len(rows), Regions: []tmux.PaneRegion{{Rows: rows}}}
			read := detectCodex(parseScreen(frame))
			if read.status().Activity != test.activity || read.composer != test.composer {
				t.Fatalf("got %s/%q, want %s/%q", read.status().Activity, read.composer, test.activity, test.composer)
			}
		})
	}
}
