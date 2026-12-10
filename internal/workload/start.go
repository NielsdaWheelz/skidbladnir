package workload

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Start records whether an automatic payload is waiting or has entered its unit.
// Provider startup time begins after systemd admits the payload.
type Start struct {
	Missing     bool // an enrolled manager reports that this unit does not exist
	Registering bool // the terminal anchor already names its expected unit
	Queued      bool
	JobID       uint32 // exact pending activation sampled from the user manager
	Entered     time.Time
}

func AutomaticStart(ctx context.Context, kind Kind, generation string) (Start, error) {
	configured, err := Configured()
	if err != nil || !configured {
		return Start{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "--timestamp=unix",
		"--property=LoadState,Slice,Job,ActiveState,ActiveEnterTimestamp", "--", kind.Unit(generation)).Output()
	if err != nil {
		return Start{}, err
	}
	fields := make(map[string]string, 5)
	for line := range strings.SplitSeq(string(output), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			fields[key] = value
		}
	}
	if fields["LoadState"] == "not-found" {
		return Start{Missing: true}, nil
	}
	if fields["Slice"] != AutomaticSlice {
		return Start{}, nil
	}
	switch fields["ActiveState"] {
	case "inactive", "activating":
		if fields["Job"] == "" {
			return Start{}, nil
		}
		job, err := strconv.ParseUint(fields["Job"], 10, 32)
		return Start{Queued: job != 0, JobID: uint32(job)}, err
	case "active":
		seconds, err := strconv.ParseInt(strings.TrimPrefix(fields["ActiveEnterTimestamp"], "@"), 10, 64)
		if err != nil {
			return Start{}, err
		}
		return Start{Entered: time.Unix(seconds, 0)}, nil
	}
	return Start{}, nil
}
