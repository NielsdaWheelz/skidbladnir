package gateway

import (
	"context"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

func (g *Gateway) nativeFirstInput(w http.ResponseWriter, r *http.Request) {
	key, ok := api.ParseOperationKey(r.PathValue("op"))
	refs := r.Header.Values(terminal.TargetHeader)
	if !ok || len(refs) != 1 {
		writeError(w, errorInvalidRequest)
		return
	}
	ref, err := api.DecodeLifecycleReference(refs[0])
	target, live := ref.(api.LiveTarget)
	if err != nil || !live || string(target.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	svc := lifecycle.NativeFirstInputService{Store: g.lifecycle, Runtime: g.sessions}
	owner := g.lifecycleOwner(r)
	if r.Method == http.MethodGet {
		if r.ContentLength != 0 {
			writeError(w, errorInvalidRequest)
			return
		}
		receipt, err := svc.Get(ctx, owner, key, target)
		replyLifecycle(w, receipt, err)
		return
	}
	input, ok := decodeJSON[struct {
		Text string `json:"text"`
	}](w, r)
	if ok {
		receipt, err := svc.Put(ctx, owner, key, target, input.Text)
		replyLifecycle(w, receipt, err)
	}
}
