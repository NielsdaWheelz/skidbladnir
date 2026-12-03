package workspacehtml

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"runtime"
)

//go:embed assets/mcp-app-host.js
var appHost []byte

//go:embed assets/mcp-app-local.js
var appLocal []byte

//go:embed assets/mcp-app-bootstrap.html
var documentBootstrap []byte

//go:embed assets/mcp-app-policy.txt
var appPolicy string

// Preserve a leading document policy (and thus its control over scripts).
var documentPrefix = regexp.MustCompile(`(?is)^(?:\x{FEFF}?\s*<!doctype[^>]*>\s*)?(?:<meta http-equiv="Content-Security-Policy" content="[^"]*">)?`)

type AppRequest func(context.Context, string, json.RawMessage) (json.RawMessage, error)

// OpenApp grants its trusted shell access to one originating tool call.
func OpenApp(ctx context.Context, name, file string, call AppRequest) (string, func(), error) {
	if call == nil {
		return "", nil, errors.New("missing app call")
	}
	return open(ctx, name, file, nil, call)
}

func appClipboardPolicy(path string) string {
	if runtime.GOOS == "linux" && path == "" {
		return ", clipboard-write=(self)"
	}
	return ", clipboard-write=()"
}

func serveAppRPC(ctx context.Context, w http.ResponseWriter, r *http.Request, origin string, call AppRequest) {
	if r.Method != http.MethodPost || r.Header.Get("Origin") != origin || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "app request refused", http.StatusForbidden)
		return
	}
	limit := int64(256 << 10)
	chooseFile := runtime.GOOS == "linux" && r.URL.RawQuery == "choose-file"
	if chooseFile {
		// Only reviewed file bytes use this larger envelope (base64 plus the suggested name).
		limit = ((25<<20)+2)/3*4 + 4096
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err != nil || json.Unmarshal(data, &req) != nil || chooseFile != (req.Method == "client/choose-file") {
		http.Error(w, "invalid app request", 400)
		return
	}
	switch req.Method {
	case "client/choose-file", "client/commit-file":
		if runtime.GOOS != "linux" {
			http.Error(w, "method unavailable", 400)
			return
		}
	case "open", "resources/read", "tools/info", "tools/call", "app/authorize", "ui/message", "ui/update-model-context":
	default:
		http.Error(w, "method unavailable", 400)
		return
	}
	result, err := call(ctx, req.Method, req.Params)
	if err != nil {
		http.Error(w, "App request unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(result)
}

func appShell() []byte {
	return bytes.Replace(viewer, []byte("<!-- app-host -->"), []byte("<script>"+string(appLocal)+"\n"+string(appHost)+"</script>"), 1)
}

func appDocument(raw []byte) []byte {
	prefix := documentPrefix.FindIndex(raw)[1]
	return bytes.Join([][]byte{raw[:prefix], documentBootstrap, raw[prefix:]}, nil)
}
