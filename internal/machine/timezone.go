package machine

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TimeZone identifies the system's local IANA zone when it can be shared with a peer.
func TimeZone() *time.Location {
	zone, configured := os.LookupEnv("TZ")
	if !configured {
		path, _ := filepath.EvalSymlinks("/etc/localtime")
		_, zone, _ = strings.Cut(path, "/zoneinfo/")
	}
	if zone != "" {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc
		}
	}
	return time.Local
}
