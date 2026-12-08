package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
)

// The service label belongs to the user, independently of the installer's XDG
// selection. Never stop a different installation under the same label.
func (i *installer) checkGatewayBinding(ctx context.Context) error {
	service := i.gatewayServices()[0]
	path := service.path
	registered := false
	if runtime.GOOS == "darwin" {
		target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + service.name
		out, err := exec.CommandContext(ctx, "launchctl", "print", target).Output()
		var exit *exec.ExitError
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 113) {
			return fmt.Errorf("inspect installed gateway service: %w", err)
		}
		registered = err == nil
		if registered {
			// print has no stable schema. An unfamiliar job or origin must hold
			// installation; the caller's HOME cannot identify a registered job.
			first, rest, _ := strings.Cut(string(out), "\n")
			path = ""
			if first == target+" = {" {
				for line := range strings.SplitSeq(rest, "\n") {
					if origin, ok := strings.CutPrefix(line, "\tpath = "); ok {
						if path != "" || !filepath.IsAbs(origin) {
							return &ActionRequired{errors.New("cannot verify the registered launchd gateway plist path")}
						}
						path = origin
					}
				}
			}
			if path == "" {
				return &ActionRequired{errors.New("cannot verify the registered launchd gateway plist path")}
			}
		}
	} else {
		out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "--property=LoadState", "--property=FragmentPath", service.name).Output()
		properties := make(map[string]string)
		for line := range strings.SplitSeq(string(out), "\n") {
			name, value, ok := strings.Cut(line, "=")
			if ok {
				properties[name] = value
			}
		}
		switch properties["LoadState"] {
		case "not-found":
		case "loaded":
			registered = true
			path = properties["FragmentPath"]
			if err != nil || !filepath.IsAbs(path) {
				return errors.New("installed gateway unit has no verifiable fragment path")
			}
		default:
			return errors.New("cannot verify the installed gateway unit with systemctl --user show")
		}
	}
	definition, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		_, currentErr := os.Lstat(filepath.Join(i.dirs.Data, "current"))
		if !registered && errors.Is(currentErr, os.ErrNotExist) {
			return nil
		}
		return &ActionRequired{fmt.Errorf("cannot verify the installed gateway at %s; restore its original definition and rerun from its home and XDG directories", path)}
	}
	if err != nil {
		return err
	}
	roots, err := gatewayRoots(ctx, path)
	if err != nil {
		return &ActionRequired{fmt.Errorf("cannot verify the installed gateway directories in %s: %w", path, err)}
	}
	selected, _ := os.Stat(service.path)
	same := selected != nil && os.SameFile(definition, selected)
	var exports []string
	for _, entry := range i.environment(false) {
		switch entry[0] {
		case "HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME":
			value := roots[entry[0]]
			if !filepath.IsAbs(value) {
				return &ActionRequired{fmt.Errorf("installed gateway definition %s lacks an absolute %s", path, entry[0])}
			}
			same = same && value == entry[1]
			exports = append(exports, entry[0]+"="+shellQuote(value))
		}
	}
	if !same {
		return &ActionRequired{fmt.Errorf("gateway at %s belongs to different directories; run `export %s` and retry the same installer command", path, strings.Join(exports, " "))}
	}
	if registered {
		process, running, err := terminalservice.GatewayProcess(ctx)
		if err != nil {
			return err
		}
		if running {
			expected, err := os.Stat(filepath.Join(i.dirs.Data, "current", "skidbladnir"))
			actual, liveErr := os.Stat(process.Executable)
			if err != nil || liveErr != nil || !os.SameFile(actual, expected) {
				return &ActionRequired{fmt.Errorf("running gateway does not match the executable in %s; inspect its original installation before retrying", path)}
			}
		}
	}
	return nil
}

func gatewayRoots(ctx context.Context, path string) (map[string]string, error) {
	if runtime.GOOS == "darwin" {
		out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "EnvironmentVariables", "json", "-o", "-", path).Output()
		if err != nil {
			return nil, err
		}
		var roots map[string]string
		err = json.Unmarshal(out, &roots)
		return roots, err
	}
	// Read the Environment= strings emitted by both installed gateway releases.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	roots := make(map[string]string)
	for line := range strings.SplitSeq(string(data), "\n") {
		field, ok := strings.CutPrefix(line, "Environment=")
		if !ok || len(field) < 2 || field[0] != '"' || field[len(field)-1] != '"' {
			continue
		}
		text := strings.NewReplacer(`\\`, `\`, `\"`, `"`, "%%", "%").Replace(field[1 : len(field)-1])
		name, value, ok := strings.Cut(text, "=")
		if ok && systemdQuote(text) == field {
			roots[name] = value
		}
	}
	return roots, nil
}
