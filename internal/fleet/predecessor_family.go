package fleet

import (
	"context"
	"errors"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

const predecessorFamilyPath = "/v1/fleet/predecessor-family"

func FetchPredecessorPublication(ctx context.Context, l Local, host string) (api.PredecessorPublication, error) {
	var p api.PredecessorPublication
	e := hubCall(ctx, l.Target(host), http.MethodGet, predecessorFamilyPath, nil, &p)
	c := p.Snapshot.Capabilities
	if e == nil && (host == l.Machine || l.Computer(host) == "" || p.Snapshot.Fleet != l.FleetID || c.Host != host || c.Enrollment != l.Computer(host) || c.Protocol != api.LifecycleProtocol || !api.ValidUUID(string(c.StoreIncarnation)) || !api.ValidUUID(p.Snapshot.Generation) || !api.ValidSHA256(p.Snapshot.Ledger) || !api.ValidSHA256(p.SnapshotDigest)) {
		e = errors.New("peer predecessor identity changed")
	}
	return p, e
}
