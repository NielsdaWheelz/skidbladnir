package terminalclient

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode"
)

// OpenDesktopURL runs the desktop opener for skid-owned links.
func OpenDesktopURL(ctx context.Context, raw string) error {
	return desktopURLCommand(ctx, raw).Run()
}

func applicationLink(ctx context.Context, raw string) *exec.Cmd {
	if os.Getenv("SSH_CLIENT") != "" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return nil
	}
	link, err := url.ParseRequestURI(raw)
	if err != nil || link.Hostname() == "" || link.Scheme != "http" && link.Scheme != "https" {
		return nil
	}
	if runtime.GOOS != "darwin" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	return desktopURLCommand(ctx, raw)
}

func desktopURLCommand(ctx context.Context, raw string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "/usr/bin/open", raw)
	}
	return exec.CommandContext(ctx, "xdg-open", raw)
}
