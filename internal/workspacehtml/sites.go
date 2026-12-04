package workspacehtml

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

//go:embed assets/working-site-host.html
var siteHost []byte

//go:embed assets/working-file-sites.html
var siteReporter []byte

//go:embed assets/working-connection-check.html
var connectionCheck []byte

// Keep the document in its original layout mode. The viewer observer runs
// before the author's meta policy, which still applies to every authored resource.
var workingPreamble = regexp.MustCompile(`(?is)^\x{feff}?(?:[ \t\n\f\r]+|<!--.*?-->|<!doctype\b[^>]*>)*`)

// Each receiving viewer owns exactly one record, shared by the shell and all
// resources in the selected document. Closing the broker drops the decisions.
type visitSites struct {
	mu               sync.Mutex
	allowed, blocked []string
}

func (v *visitSites) sources() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.Join(v.allowed, " ")
}

func validSite(site string) bool {
	if len(site) > 300 {
		return false
	}
	u, err := url.Parse(site)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" || site != u.Scheme+"://"+u.Host {
		return false
	}
	host := u.Hostname()
	if host == "" || host != strings.ToLower(host) {
		return false
	}
	if strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" || host != ip.String() {
			return false
		}
	} else {
		for _, c := range host {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
				return false
			}
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port ||
			u.Scheme == "http" && n == 80 || u.Scheme == "https" && n == 443 {
			return false
		}
	}
	return !strings.HasSuffix(u.Host, ":")
}

func (v *visitSites) serve(w http.ResponseWriter, r *http.Request, origin string) {
	if r.Header.Get("X-Skid-Preview") != "sites" {
		http.Error(w, "Preview controls required", http.StatusForbidden)
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		site, decision := r.Header.Get("X-Skid-Preview-Site"), r.Header.Get("X-Skid-Preview-Decision")
		if r.Header.Get("Origin") != origin || site == origin || !validSite(site) || (decision != "allow" && decision != "block") {
			http.Error(w, "Invalid site decision", http.StatusForbidden)
			return
		}
		if !slices.Contains(v.allowed, site) && !slices.Contains(v.blocked, site) {
			if decision == "allow" {
				v.allowed = append(v.allowed, site)
			} else {
				v.blocked = append(v.blocked, site)
			}
		}
	default:
		http.Error(w, "Method unavailable", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Allowed []string `json:"allowed"`
		Blocked []string `json:"blocked"`
	}{v.allowed, v.blocked})
}
