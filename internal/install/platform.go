package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

func platform(ctx context.Context) error {
	if host := runtime.GOOS + "-" + runtime.GOARCH; host != "darwin-arm64" && host != "linux-amd64" {
		return errors.New("supported hosts: macos 26+ arm64, ubuntu 24.04+ amd64, arch amd64 with systemd")
	}
	if runtime.GOOS == "darwin" {
		b, e := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output()
		if e != nil {
			return e
		}
		major, e := strconv.Atoi(strings.Split(strings.TrimSpace(string(b)), ".")[0])
		if e != nil || major < 26 {
			return errors.New("macos 26 or later is required")
		}
		return nil
	}
	values, e := linuxRelease()
	if e != nil {
		return e
	}
	switch linuxFamily(values) {
	case "ubuntu":
		if values["VERSION_ID"] < "24.04" {
			return errors.New("ubuntu 24.04 or later is required")
		}
	case "arch":
	default:
		return errors.New("linux installation supports ubuntu 24.04+ and arch with systemd")
	}
	if _, e = exec.LookPath("systemctl"); e != nil {
		return errors.New("systemd user services are required")
	}
	return nil
}
func linuxRelease() (map[string]string, error) {
	b, e := os.ReadFile("/etc/os-release")
	if e != nil {
		return nil, e
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[key] = strings.Trim(value, "\"'")
		}
	}
	return values, nil
}

func linuxFamily(values map[string]string) string {
	family := values["ID"]
	if family != "ubuntu" && slices.Contains(strings.Fields(values["ID_LIKE"]), "arch") {
		family = "arch"
	}
	return family
}

// TailscalePath prefers the user's CLI and also supports the official mac app,
// whose installer does not promise a separate command on PATH.
func TailscalePath() (string, error) {
	if path, e := exec.LookPath("tailscale"); e == nil {
		return path, nil
	}
	if runtime.GOOS == "darwin" {
		if path, e := exec.LookPath("/Applications/Tailscale.app/Contents/MacOS/Tailscale"); e == nil {
			return path, nil
		}
	}
	return "", errors.New("tailscale is unavailable; run skid install")
}

func (i *installer) dependencies(ctx context.Context) error {
	if _, err := exec.LookPath("tmux"); err != nil {
		return errors.New("stage and activate the fleet's pinned tmux before installing skid")
	}
	if _, err := TailscalePath(); err == nil {
		return nil
	}
	fmt.Fprintln(i.stdout, "installing tailscale. native package tools may request administrator permission")
	if runtime.GOOS == "darwin" {
		if err := command(ctx, i.stdout, i.stderr, "brew", "install", "--cask", "tailscale-app"); err != nil {
			return err
		}
		fmt.Fprintln(i.stdout, "approve the tailscale system extension and sign in when remote access is needed")
		return nil
	}
	values, err := linuxRelease()
	if err != nil {
		return err
	}
	if linuxFamily(values) == "arch" {
		tty, err := os.Open("/dev/tty")
		if err != nil {
			return errors.New("pacman needs a terminal to confirm. run sudo pacman -S --needed tailscale, then rerun the installer")
		}
		pacman := exec.CommandContext(ctx, "sudo", "pacman", "-S", "--needed", "tailscale")
		pacman.Stdin, pacman.Stdout, pacman.Stderr = tty, i.stdout, i.stderr
		return errors.Join(pacman.Run(), tty.Close())
	}
	// The official installer configures the distribution-specific signed apt repository.
	scratch, err := os.MkdirTemp("", "skid-tailscale-")
	if err != nil {
		return err
	}
	path := filepath.Join(scratch, "install.sh")
	if err = download(ctx, "https://tailscale.com/install.sh", path); err == nil {
		err = command(ctx, i.stdout, i.stderr, "sh", path)
	}
	return errors.Join(err, os.RemoveAll(scratch))
}
