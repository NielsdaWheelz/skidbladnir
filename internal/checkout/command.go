package checkout

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func runCommand(ctx context.Context, command *exec.Cmd) error {
	var stderr outputTail
	command.Stderr = &stderr
	if command.Stdout == nil {
		command.Stdout = &stderr
	}
	startErr, waitErr := process.RunGroup(command)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("timed out.")
	case startErr != nil:
		return fmt.Errorf("could not start %s.", command.Args[0])
	case waitErr != nil:
		if line := lastLine(strings.ToValidUTF8(string(stderr.bytes), "�")); line != "" {
			return errors.New(line)
		}
		return errors.New("the command failed.")
	}
	return nil
}

func lastLine(text string) string {
	text = strings.TrimSpace(text)
	return strings.TrimSpace(text[strings.LastIndexByte(text, '\n')+1:])
}

type outputTail struct{ bytes []byte }

func (tail *outputTail) Write(data []byte) (int, error) {
	n := len(data)
	const keep = 2048
	if n >= keep {
		tail.bytes = append(tail.bytes[:0], data[n-keep:]...)
		return n, nil
	}
	if over := len(tail.bytes) + n - keep; over > 0 {
		tail.bytes = tail.bytes[:copy(tail.bytes, tail.bytes[over:])]
	}
	tail.bytes = append(tail.bytes, data...)
	return n, nil
}
