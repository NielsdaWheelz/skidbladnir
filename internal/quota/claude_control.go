package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"time"
)

// Keep stdin open during both requests. Claude finishes pending control work
// before exiting when it sees EOF after its last reply.
func claudeUsageExchange(stdin io.WriteCloser, stdout io.Reader, subscription string) error {
	const initialize = `{"type":"control_request","request_id":"init","request":{"subtype":"initialize"}}`
	const usage = `{"type":"control_request","request_id":"usage","request":{"subtype":"get_usage","skip_behaviors":true}}`
	if _, err := io.WriteString(stdin, initialize+"\n"); err != nil {
		return errClaudeFailed
	}
	expected := "init"
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(nil, claudeOutputLimit)
	for scanner.Scan() {
		var frame struct {
			Type     string
			Response struct {
				Subtype string
				ID      string          `json:"request_id"`
				Payload json.RawMessage `json:"response"`
			}
		}
		if json.Unmarshal(scanner.Bytes(), &frame) != nil {
			return errClaudeFailed
		}
		if frame.Type == "system" {
			continue
		}
		reply := frame.Response
		if frame.Type != "control_response" || reply.Subtype != "success" || reply.ID != expected ||
			expected == "" || len(reply.Payload) == 0 || reply.Payload[0] != '{' {
			return errClaudeFailed
		}
		if expected == "init" {
			if _, err := io.WriteString(stdin, usage+"\n"); err != nil {
				return errClaudeFailed
			}
			expected = "usage"
			continue
		}
		type meter struct{ Kind string }
		var read struct {
			Subscription string `json:"subscription_type"`
			Available    bool   `json:"rate_limits_available"`
			Limits       struct {
				Rows []meter `json:"limits"`
			} `json:"rate_limits"`
			Session struct {
				Cost   *float64                   `json:"total_cost_usd"`
				API    *int64                     `json:"total_api_duration_ms"`
				Models map[string]json.RawMessage `json:"model_usage"`
			}
		}
		if json.Unmarshal(reply.Payload, &read) != nil || read.Subscription != subscription || !read.Available ||
			!slices.ContainsFunc(read.Limits.Rows, func(m meter) bool { return m.Kind != "" }) ||
			read.Session.Cost == nil || *read.Session.Cost != 0 || read.Session.API == nil || *read.Session.API != 0 ||
			read.Session.Models == nil || len(read.Session.Models) != 0 {
			return errClaudeFailed
		}
		if err := stdin.Close(); err != nil {
			return errClaudeFailed
		}
		expected = ""
	}
	if scanner.Err() != nil || expected != "" {
		return errClaudeFailed
	}
	return nil
}

const claudeOutputLimit = 1 << 20

// Both the login check and the control exchange share the parent's deadline.
// Closing stdout on cancellation also releases a read held open by a descendant.
func claudeCommand(ctx context.Context, target string, env []string, exchange func(io.WriteCloser, io.Reader) error, args ...string) error {
	cmd := exec.CommandContext(ctx, target, args...)
	cmd.Dir = "/"
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	reader, stdin, err := os.Pipe()
	if err != nil {
		return errClaudeFailed
	}
	defer reader.Close()
	defer stdin.Close()
	cmd.Stdin = reader
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errClaudeFailed
	}
	defer stdout.Close()
	cmd.Cancel = func() error {
		stdout.Close()
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Start(); err != nil {
		return errClaudeFailed
	}
	reader.Close()
	out := &io.LimitedReader{R: stdout, N: claudeOutputLimit + 1}
	err = exchange(stdin, out)
	if err != nil || out.N == 0 {
		cmd.Cancel()
	}
	waitErr := cmd.Wait()
	stopErr := cmd.Cancel() // a descendant may outlive an otherwise successful command
	if err != nil || out.N == 0 || waitErr != nil || stopErr != nil && !errors.Is(stopErr, os.ErrProcessDone) {
		return errClaudeFailed
	}
	return nil
}
