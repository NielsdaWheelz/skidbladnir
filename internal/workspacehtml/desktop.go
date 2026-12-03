// Package workspacehtml serves the selected working document to a local browser.
package workspacehtml

import (
	"bytes"
	"context"
	_ "embed"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
	"golang.org/x/sync/singleflight"
)

//go:embed assets/working-file.html
var viewer []byte

//go:embed assets/working-file-links.html
var linkActions []byte

//go:embed assets/working-file-policy.txt
var documentPolicy string

type localHTMLResource struct{ path, mediaType string }

// Only the receiving browser gets this short-lived origin. The gateway bearer
// remains in the fleet client. Each dependency is verified and frozen on its first read.
// The caller keeps file immutable and removes its private directory after closing the view.
// A nil readDependency serves only that snapshot.
func Open(ctx context.Context, name, file string, readDependency func(context.Context, string, io.Writer) (string, error)) (string, func(), error) {
	return open(ctx, name, file, readDependency, nil)
}

func open(ctx context.Context, name, file string, readDependency func(context.Context, string, io.Writer) (string, error), app AppRequest) (string, func(), error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", nil, fs.ErrInvalid
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	authority := listener.Addr().String()
	origin := "http://" + authority
	prefix := "/" + api.NewUUID() + "/"
	var sites *visitSites
	if readDependency != nil && app == nil {
		sites = &visitSites{allowed: []string{}, blocked: []string{}}
	}
	entry := name
	var cached sync.Map
	var reads singleflight.Group
	cached.Store(entry, localHTMLResource{file, "text/html"})
	resource := func(name string) (localHTMLResource, error) {
		result, err, _ := reads.Do(name, func() (any, error) {
			if found, ok := cached.Load(name); ok {
				return found, nil
			}
			target, err := os.CreateTemp(filepath.Dir(file), "resource-*")
			if err != nil {
				return nil, err
			}
			read, finish := context.WithTimeout(ctx, 2*time.Minute)
			defer finish()
			mimeType, readErr := readDependency(read, name, target)
			closeErr := target.Close()
			if readErr != nil || closeErr != nil {
				os.Remove(target.Name())
				if readErr != nil {
					return nil, readErr
				}
				return nil, closeErr
			}
			r := localHTMLResource{target.Name(), mimeType}
			cached.Store(name, r)
			return r, nil
		})
		if err != nil {
			return localHTMLResource{}, err
		}
		return result.(localHTMLResource), nil
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	if app != nil {
		server.BaseContext = func(net.Listener) context.Context { return ctx }
	}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok || r.Host != authority {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-DNS-Prefetch-Control", "off")
		permissions := "camera=(), microphone=(), geolocation=(), display-capture=(), clipboard-read=()"
		if app != nil {
			permissions += appClipboardPolicy(path)
		}
		h.Set("Permissions-Policy", permissions)
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if app != nil && path == "rpc" {
			serveAppRPC(r.Context(), w, r, origin, app)
			return
		}
		if sites != nil && path == "site" {
			sites.serve(w, r, origin)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			http.NotFound(w, r)
			return
		}
		if sites != nil {
			switch path {
			case "connection-check":
				h.Set("Content-Type", "text/html; charset=utf-8")
				h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'self'")
				// Only the local ReportingObserver consumes this group; no reporting URL is registered.
				h.Set("Connection-Allowlist", "("+strconv.Quote(origin+prefix+"connection-check/ok")+"); report-to=skid-preview-check")
				_, _ = w.Write(connectionCheck)
				return
			case "connection-check/ok", "connection-check/blocked":
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if path == "" {
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-src 'self'; base-uri 'none'")
			if app != nil {
				h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-src 'self'; connect-src 'self'; base-uri 'none'")
				_, _ = w.Write(appShell())
			} else if sites != nil {
				h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-src 'self'; connect-src 'self'; base-uri 'none'")
				_, _ = w.Write(bytes.Replace(viewer, []byte("<!-- site-access -->"), siteHost, 1))
			} else {
				_, _ = w.Write(viewer)
			}
			return
		}
		item := localHTMLResource{file, "text/plain; charset=utf-8"}
		name := entry
		if path == "source" && sites != nil {
			selected := r.URL.Query().Get("file")
			if selected != "" && selected != entry {
				if workdir.HTMLAssetType(selected) != "text/html" {
					http.NotFound(w, r)
					return
				}
				original, err := resource(selected)
				if err != nil || original.mediaType != "text/html" {
					http.NotFound(w, r)
					return
				}
				item.path = original.path
			}
		}
		if path != "source" {
			name, ok = strings.CutPrefix(path, "files/")
			if !ok || name != entry && (readDependency == nil || workdir.HTMLAssetType(name) == "") {
				http.NotFound(w, r)
				return
			}
			var err error
			item, err = resource(name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			// Modules, fonts and same-preview fetches originate in the sandbox's opaque origin.
			if r.Header.Get("Origin") == "null" {
				h.Set("Access-Control-Allow-Origin", "null")
			}
			allowed := ""
			if sites != nil {
				allowed = sites.sources()
				connections := []string{"response-origin"}
				for site := range strings.FieldsSeq(allowed) {
					connections = append(connections, strconv.Quote(site))
				}
				// A linked file may itself be opened as a document.
				h.Set("Connection-Allowlist", "("+strings.Join(connections, " ")+")")
			}
			if item.mediaType == "text/html" {
				// Direct browser navigation also goes through the trusted viewer first.
				if sites != nil && r.Header.Get("Sec-Fetch-Dest") == "document" {
					http.Redirect(w, r, prefix+"?file="+url.QueryEscape(name)+"&siteAccess", http.StatusSeeOther)
					return
				}
				h.Set("Content-Security-Policy", strings.NewReplacer("{origin}", origin, "{sites}", allowed).Replace(strings.TrimSpace(documentPolicy)))
			} else if item.mediaType == "image/svg+xml" {
				h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
			}
		}
		output, err := os.Open(item.path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer output.Close()
		h.Set("Content-Type", item.mediaType)
		if item.mediaType == "text/html" {
			if app != nil {
				h.Set("Content-Security-Policy", strings.TrimSpace(appPolicy))
				if r.Method == http.MethodGet {
					raw, err := io.ReadAll(output)
					if err != nil {
						http.Error(w, "app document unavailable", 500)
						return
					}
					_, _ = w.Write(appDocument(raw))
				}
				return
			}
			info, err := output.Stat()
			if err != nil {
				http.NotFound(w, r)
				return
			}
			size := info.Size() + int64(len(linkActions))
			if sites != nil {
				size += int64(len(siteReporter))
			}
			h.Set("Content-Length", strconv.FormatInt(size, 10))
			if r.Method == http.MethodGet {
				if sites != nil {
					raw, err := io.ReadAll(output)
					if err != nil {
						http.Error(w, "Working file unavailable", 500)
						return
					}
					prefix := workingPreamble.FindIndex(raw)[1]
					_, _ = w.Write(raw[:prefix])
					_, _ = w.Write(siteReporter)
					_, _ = w.Write(linkActions)
					_, _ = w.Write(raw[prefix:])
					return
				}
				if _, err := io.Copy(w, output); err == nil {
					_, _ = w.Write(linkActions)
				}
			}
			return
		}
		http.ServeContent(w, r, name, time.Time{}, output)
	})
	go func() { _ = server.Serve(listener) }()
	query := "?file=" + url.QueryEscape(entry)
	if sites != nil {
		query += "&siteAccess"
	}
	return origin + prefix + query, func() {
		cancel()
		grace, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		if server.Shutdown(grace) != nil {
			_ = server.Close()
		}
	}, nil
}
