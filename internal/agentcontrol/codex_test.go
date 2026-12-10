package agentcontrol

import (
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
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
		wire               string
		activity           api.Activity
		interaction        api.Interaction
		source             api.StatusSource
		composer           composer
	}{
		{"working row without report", []string{prompt, working}, rule, empty, rule, "", api.ActivityUnknown, api.InteractionNone, api.SourceScreen, composerEmpty},
		{"streaming below completed turn", []string{prompt, completed}, rule, empty, rule, "working,none", api.ActivityWorking, api.InteractionNone, api.SourceCodexPane, composerEmpty},
		{"clock without report", []string{prompt, "\x1b[2m▾ Dec 6 at 9:27 PM"}, rule, empty, rule, "", api.ActivityUnknown, api.InteractionNone, api.SourceScreen, composerEmpty},
		{"folded completion", []string{completed, prompt}, rule, empty, rule, "done,none", api.ActivityIdle, api.InteractionNone, api.SourceCodexPane, composerEmpty},
		{"other disclosure", []string{prompt, "\x1b[2m▸ Worked for someone"}, rule, empty, rule, "", api.ActivityUnknown, api.InteractionNone, api.SourceScreen, composerEmpty},
		{"typed placeholder", []string{working}, rule, draft, rule, "working,none", api.ActivityWorking, api.InteractionNone, api.SourceCodexPane, composerDraft},
		{"incomplete border", []string{working}, strings.TrimSuffix(rule, "─"), empty, rule, "idle", api.ActivityUnknown, api.InteractionUnknown, api.SourceScreen, composerUnknown},
		{"blank padding", []string{working}, "", empty, "", "working,none", api.ActivityWorking, api.InteractionNone, api.SourceCodexPane, composerEmpty},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := append(test.transcript, test.top, test.input, test.bottom,
				"  model · directory", "  context used", "  \x1b[1m?\x1b[0m for shortcuts")
			frame := tmux.PaneObservation{Width: width, Height: len(rows), Regions: []tmux.PaneRegion{{Rows: rows}}}
			frame.Codex = tmux.ParseCodexPaneStatus(tmux.PinnedVersion, test.wire)
			read := readProvider(agentruntime.ProviderCodex, frame)
			status := read.status()
			if !status.Valid() || status.Source != test.source || status.Activity != test.activity || status.Interaction != test.interaction || read.composer != test.composer {
				t.Fatalf("got %+v/%q, want %s/%s/%q", status, read.composer, test.activity, test.interaction, test.composer)
			}
		})
	}
}
