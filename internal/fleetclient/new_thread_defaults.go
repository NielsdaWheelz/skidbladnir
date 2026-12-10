package fleetclient

import (
	"context"
	"net/http"
	"net/url"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

const newThreadDefaultsPath = "/v1/new-thread-defaults"
const claudeCompactionPath = "/v1/claude-compaction-window"

func (c *Client) ReadNewThreadDefaults(ctx context.Context, host api.HostIdentity, route, cwd string) (api.NewThreadDefaults, error) {
	var out api.NewThreadDefaults
	query := url.Values{"cwd": {cwd}}
	err := c.reviewSettings(ctx, host, route, http.MethodGet, newThreadDefaultsPath+"?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) SetNewThreadDefaults(ctx context.Context, host api.HostIdentity, route, cwd string, prefs api.NewThreadPreferences) error {
	body := struct {
		CWD string `json:"cwd"`
		api.NewThreadPreferences
	}{cwd, prefs}
	var reply struct{}
	return c.reviewSettings(ctx, host, route, http.MethodPut, newThreadDefaultsPath, body, &reply)
}

func (c *Client) ReadClaudeCompaction(ctx context.Context, host api.HostIdentity, route, profile, account string) (api.ClaudeCompactionWindow, error) {
	var out api.ClaudeCompactionWindow
	query := url.Values{"profile": {profile}, "account": {account}}
	err := c.reviewSettings(ctx, host, route, http.MethodGet, claudeCompactionPath+"?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) SetClaudeCompaction(ctx context.Context, host api.HostIdentity, route string, edit api.ClaudeCompactionEdit) (api.ClaudeCompactionWindow, error) {
	var out api.ClaudeCompactionWindow
	err := c.reviewSettings(ctx, host, route, http.MethodPut, claudeCompactionPath, edit, &out)
	return out, err
}

func (c *Client) reviewSettings(ctx context.Context, host api.HostIdentity, route, method, path string, in, out any) error {
	target, failure := c.enrolledRoute(host, route)
	if failure != nil {
		return failure
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	return c.reviewAt(ctx, target, method, path, in, out)
}
