package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) EditManaged(ctx context.Context, id string, in api.ReviewEditorEdit) (api.ReviewEditorResult, error) {
	var out api.ReviewEditorResult
	path := "/v1/sessions/" + url.PathEscape(in.Target.Session.TmuxID) + "/managed/editor/" + url.PathEscape(id)
	err := client.Review(ctx, in.Target.Session.Machine, http.MethodPut, path, in, &out)
	var failed *Failure
	if errors.As(err, &failed) && failed.ReviewEditor != nil {
		return *failed.ReviewEditor, nil
	}
	return out, err
}
