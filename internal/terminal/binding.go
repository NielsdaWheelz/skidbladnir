package terminal

import (
	"net/http"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

const (
	PaneProtocol   = "skid.terminal.pane.v1"
	TouchProtocol  = "skid.terminal.touch.v1"
	PaneHeader     = "Skidbladnir-Pane-Id"
	ownedHeader    = "Skidbladnir-Pane-Generation"
	importedHeader = "Skidbladnir-Pane-Process"
)

// Binding is either a skid-owned shell generation or an imported process
// root. The authenticated workspace and exact pane travel separately.
type Binding interface{ header() (string, string) }

type OwnedBinding string
type ImportedBinding string

func (generation OwnedBinding) header() (string, string) { return ownedHeader, string(generation) }
func (root ImportedBinding) header() (string, string)    { return importedHeader, string(root) }

func ReadBinding(headers http.Header) Binding {
	generations := headers.Values(ownedHeader)
	roots := headers.Values(importedHeader)
	switch {
	case len(roots) == 0 && len(generations) == 1 && api.ValidUUID(generations[0]):
		return OwnedBinding(generations[0])
	case len(generations) == 0 && len(roots) == 1 && roots[0] != "":
		return ImportedBinding(roots[0])
	default:
		return nil
	}
}

func SetBinding(headers http.Header, binding Binding) {
	key, value := binding.header()
	headers.Set(key, value)
}

func ConfirmsBinding(headers http.Header, pane string, binding Binding) bool {
	return slices.Equal(headers.Values(PaneHeader), []string{pane}) && ReadBinding(headers) == binding
}
