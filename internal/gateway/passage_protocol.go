package gateway

import (
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var errorPassageClientMismatch = apiError{
	api.Error{Code: "PassageProtocolMismatch", Message: "update the app or desktop client to use passages on this host."},
	http.StatusConflict,
}

var errorPassageWorkerMismatch = apiError{
	api.Error{Code: "PassageWorkerMismatch", Message: "update the managed worker on this host before using passages."},
	http.StatusConflict,
}

func (g *Gateway) passageProtocol(w http.ResponseWriter, r *http.Request) {
	reviewResult(w, api.PassageSupport{
		Gateway: api.PassageProtocol, Worker: g.sessions.InstalledPassageProtocol(r.Context()),
		AgentLaunch: api.AgentLaunchProtocol, ManagedGateway: api.ManagedSessionProtocol, ManagedWorker: g.sessions.InstalledSessionProtocol(r.Context()),
	}, nil)
}
