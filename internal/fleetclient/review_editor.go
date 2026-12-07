package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) EditManaged(ctx context.Context, id string, in api.ReviewEditorEdit) (api.ReviewEditorResult, error) {
	return client.managedEdit(ctx, id, in, false)
}

// ObserveManagedEdit checks the original worker receipt without applying a missing edit.
func (client *Client) ObserveManagedEdit(ctx context.Context, id string, in api.ReviewEditorEdit) (api.ReviewEditorResult, error) {
	return client.managedEdit(ctx, id, in, true)
}

func (client *Client) managedEdit(ctx context.Context, id string, in api.ReviewEditorEdit, observe bool) (api.ReviewEditorResult, error) {
	var out api.ReviewEditorResult
	path := "/v1/sessions/" + url.PathEscape(in.Target.Session.Address()) + "/managed/editor/" + url.PathEscape(id)
	method := http.MethodPut
	if observe {
		method = http.MethodPost
		path += "/receipt"
	}
	err := client.Review(ctx, in.Target.Session.Machine, method, path, in, &out)
	var failed *Failure
	if errors.As(err, &failed) && failed.ReviewEditor != nil {
		return *failed.ReviewEditor, nil
	}
	return out, err
}
