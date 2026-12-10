package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type helpPlace []line

func (h helpPlace) content() pageContent   { return pageContent{title: "keys", rows: h} }
func (helpPlace) keys(*model, *page) []key { return nil }

func (m *model) openHelp() tea.Cmd {
	var rows []line
	for _, k := range visibleBindings(append(m.tableKeys(), m.visitKeys()...)) {
		rows = append(rows, appendHint(nil, k))
	}
	for _, entry := range []struct {
		sign  api.StatusSign
		label string
	}{
		{api.SignRequest, "request"}, {api.SignError, "error"}, {api.SignReady, "ready"},
		{api.SignWorking, "working"}, {api.SignIdle, "idle"}, {api.SignUnknown, "unknown"}, {api.SignTerminal, "terminal"},
	} {
		rows = append(rows, line{signSpan(entry.sign), {text: " " + entry.label, role: quietRole}})
	}
	rows = append(rows, line{{text: "double underline · work continues", role: quietRole}})
	if note := m.ground.note; note != "" {
		rows = append(rows, line{{text: note, role: quietRole}})
	}
	return m.openPage(&page{place: helpPlace(rows)})
}
