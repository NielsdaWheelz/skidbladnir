package agentcli

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/macnotifications"
)

func runNotifications(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if slices.Contains(args, "-h") || slices.Contains(args, "--help") {
		return Help("notifications").Print(stdout)
	}
	if len(args) != 1 || args[0] != "setup" {
		Help("notifications").Print(stderr)
		return 2
	}
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(stderr, "notification setup is available only on macos")
		return 2
	}
	stopStatus := waitStatus(stdout, stderr, "waiting for the notification app to respond...")
	err := macnotifications.Setup(ctx)
	stopStatus()
	if err != nil {
		fmt.Fprintln(stderr, "notification setup unavailable")
		return 1
	}
	return 0
}
