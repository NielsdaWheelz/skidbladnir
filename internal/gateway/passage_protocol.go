package gateway

import (
	"net/http"
	"sync"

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
	configured := g.sessions.Profiles()
	profiles := make([]api.Profile, len(configured))
	for i, profile := range configured {
		profiles[i] = apiProfile(profile)
	}
	support := api.PassageSupport{Gateway: api.PassageProtocol, AgentLaunch: api.AgentLaunchProtocol,
		ManagedGateway: api.ManagedSessionProtocol, Profiles: profiles}
	var checks sync.WaitGroup
	checks.Go(func() { support.Worker = g.sessions.InstalledPassageProtocol(r.Context()) })
	support.ManagedWorker = g.sessions.InstalledSessionProtocol(r.Context())
	checks.Wait()
	reviewResult(w, support, nil)
}
