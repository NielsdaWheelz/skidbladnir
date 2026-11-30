package gateway

import (
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/terminalcontext"
)

func (gateway *Gateway) readTerminalContext(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("connectionId")
	if !terminalcontext.ValidConnectionID(id) || request.ContentLength != 0 {
		writeError(writer, errorInvalidRequest)
		return
	}
	result, err := gateway.sessions.TerminalContext(id)
	if err != nil {
		writeError(writer, errorTerminalContextUnavailable)
		return
	}
	writeJSON(writer, http.StatusOK, result, &errorInternal)
}
