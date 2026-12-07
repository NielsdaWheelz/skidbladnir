package sessionui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/workspacehtml"
)

type passageAppClosed struct {
	statusOperation
	view *passageView
	err  error
}

func localAppViewerAvailable() bool {
	if runtime.GOOS == "linux" && (os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_CLIENT") != "" || os.Getenv("SSH_TTY") != "") {
		return false
	}
	return (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && visualDesktopAvailable()
}

func (p *passageView) selectedApp() *api.ReviewMCPApp {
	// The offer belongs to the displayed bytes and survives closure of its writer.
	index := p.book.caret.block
	if p.window.WorkInspection != nil || index != p.book.anchor.block || index < 0 || index >= len(p.book.page.Blocks) {
		return nil
	}
	block := &p.book.page.Blocks[index]
	if block.MCPApp == nil || !api.ValidUUID(block.MCPApp.Thread) || !api.ValidSHA256(block.MCPApp.ID) {
		return nil
	}
	return block.MCPApp
}

func (p *passageView) openMCPApp() tea.Cmd {
	if p.appViewer != nil {
		p.appViewer()
		return nil
	}
	app := p.selectedApp()
	if app == nil {
		return nil
	}
	if !localAppViewerAvailable() {
		p.fail("this terminal has no supported app viewer")
		return nil
	}
	offer, machine := *app, p.ref.Machine
	ctx, cancel := context.WithCancel(p.ctx)
	p.appViewer = cancel
	operation := p.browser.status.begin()
	return func() tea.Msg {
		defer cancel()
		err := viewMCPApp(ctx, p.client, machine, offer)
		if ctx.Err() != nil {
			err = nil
		}
		if err != nil {
			err = fmt.Errorf("%s · %s · %s", machine, displaytext.SingleLine(offer.Title), reviewError(err))
		}
		return passageAppClosed{operation, p, err}
	}
}

func viewMCPApp(ctx context.Context, client *fleetclient.Client, machine string, app api.ReviewMCPApp) error {
	route := api.AppConversationsPath + app.Thread + "/mcp-apps/" + app.ID
	request := func(ctx context.Context, method string, params any, result any) error {
		read, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return client.Review(read, machine, "POST", route, map[string]any{"method": method, "params": params}, result)
	}
	var snapshot json.RawMessage
	if err := request(ctx, "open", map[string]any{}, &snapshot); err != nil {
		return err
	}
	var doc struct {
		Title                 string
		Size                  int
		SHA256                string
		Arguments, ToolResult map[string]json.RawMessage
	}
	if json.Unmarshal(snapshot, &doc) != nil || doc.Size <= 0 || doc.Size > 5<<20 || !api.ValidSHA256(doc.SHA256) || doc.Title != app.Title || doc.Arguments == nil || doc.ToolResult == nil {
		return errors.New("invalid app snapshot")
	}
	// This scope is for the trusted receiving shell. It is never part of the app’s tool result.
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(snapshot, &manifest); err != nil {
		return err
	}
	scope, err := json.Marshal(map[string]string{"machine": machine, "thread": app.Thread, "appId": app.ID})
	if err != nil {
		return err
	}
	manifest["scope"] = scope
	var files linuxAppFiles
	if runtime.GOOS == "linux" {
		files.chooser = linuxAppSaveChooser()
		manifest["linuxBrowser"], err = json.Marshal(map[string]bool{"save": files.chooser != ""})
		if err != nil {
			return err
		}
	}
	snapshot, err = json.Marshal(manifest)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "skid-app-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "app.html")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	digest := sha256.New()
	for offset := 0; offset < doc.Size; {
		var chunk struct{ Data []byte }
		if err = request(ctx, "document", map[string]int{"offset": offset}, &chunk); err != nil {
			file.Close()
			return err
		}
		if len(chunk.Data) == 0 || len(chunk.Data) > 48<<10 || len(chunk.Data) > doc.Size-offset {
			file.Close()
			return errors.New("incomplete app document")
		}
		if _, err = file.Write(chunk.Data); err != nil {
			file.Close()
			return err
		}
		digest.Write(chunk.Data)
		offset += len(chunk.Data)
	}
	if err = file.Close(); err != nil {
		return err
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != doc.SHA256 {
		return errors.New("app document changed")
	}
	url, closePage, err := workspacehtml.OpenApp(ctx, "app.html", path, func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		if method == "open" {
			return snapshot, nil
		}
		if method == "client/choose-file" || method == "client/commit-file" {
			return files.handle(ctx, method, params, func() error {
				var reply json.RawMessage
				return request(ctx, "app/authorize", map[string]any{}, &reply)
			})
		}
		var result json.RawMessage
		err := request(ctx, method, params, &result)
		return result, err
	})
	if err != nil {
		return err
	}
	defer closePage()
	if runtime.GOOS == "linux" {
		path = url // xdg opens only the trusted loopback shell.
	}
	return openLocalVisual(ctx, "mcp-app", displaytext.SingleLine(doc.Title), path, url)
}
