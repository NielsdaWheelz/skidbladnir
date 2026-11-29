package checkout

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maximumOutputBytes = 64 * 1024
	maximumFiles       = 32
	maximumPathBytes   = 8 * 1024
)

// git runs one git child in folder and reports its exit status. The child has its
// own process group, killed on ctx's end and again after Wait for descendants of a
// leader that exited. Its failure to start is ErrNoGit; ctx's deadline is ErrSlow.
// quota's claudeCommand kills the same way.
func (service *Service) git(ctx context.Context, folder string, stdout, stderr io.Writer, arguments ...string) (int, error) {
	command := exec.CommandContext(ctx, service.gitPath, append([]string{"-C", folder, "-c", "core.fsmonitor=false"}, arguments...)...)
	command.Env = service.environment
	command.Stdout, command.Stderr = stdout, stderr
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	command.WaitDelay = 100 * time.Millisecond
	startErr := command.Start()
	var waitErr error
	if startErr == nil {
		waitErr = command.Wait()
		_ = command.Cancel() // no caller can act on a group that will not die
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 0, ErrSlow
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case startErr != nil:
		return 0, ErrNoGit
	case errors.As(waitErr, &exit):
		return exit.ExitCode(), nil
	case waitErr != nil:
		return 0, ErrGit // its output was not taken whole, as when a descendant held stdout past WaitDelay
	}
	return 0, nil
}

// output runs git for a stdout of at most maximumOutputBytes; more is ErrGit.
func (service *Service) output(ctx context.Context, folder string, stderr io.Writer, arguments ...string) (string, int, error) {
	var stdout capped
	exit, err := service.git(ctx, folder, &stdout, stderr, arguments...)
	if err == nil && stdout.over {
		err = ErrGit
	}
	return stdout.buffer.String(), exit, err
}

// capped keeps at most maximumOutputBytes. Refusing a write closes the pipe, so git stops.
// The buffer is a field, not embedded: its ReadFrom would let io.Copy bypass Write.
type capped struct {
	buffer bytes.Buffer
	over   bool
}

func (output *capped) Write(chunk []byte) (int, error) {
	if len(chunk) > maximumOutputBytes-output.buffer.Len() {
		output.over = true
		return 0, errors.New("git output exceeds limit")
	}
	return output.buffer.Write(chunk)
}

// statusStream reads `status --porcelain=v2 --branch -z` as git writes it, never
// whole: the headers into repository, the first files and a count of records.
type statusStream struct {
	repository *Repository
	field      []byte // the NUL-ended field being received
	renamed    string // a rename's new path, whose old path is the next field
	pathBytes  int
	full       bool // a file did not fit: files are the first records only
	malformed  bool
}

func (stream *statusStream) Write(chunk []byte) (int, error) {
	written := len(chunk)
	for {
		end := bytes.IndexByte(chunk, 0)
		if end < 0 {
			stream.field = append(stream.field, chunk...)
			return written, nil
		}
		stream.field = append(stream.field, chunk[:end]...)
		chunk = chunk[end+1:]
		if !stream.take(string(stream.field)) {
			stream.malformed = true
			return 0, errors.New("git status record cannot be parsed")
		}
		stream.field = stream.field[:0]
	}
}

// take reads one field and reports whether it parsed.
func (stream *statusStream) take(field string) bool {
	repository := stream.repository
	if stream.renamed != "" {
		stream.add(File{Code: "R", Path: stream.renamed, From: field})
		stream.renamed = ""
		return true
	}
	if header, ok := strings.CutPrefix(field, "# "); ok {
		key, value, _ := strings.Cut(header, " ")
		switch key {
		case "branch.oid":
			if value != "(initial)" {
				if len(value) < 7 {
					return false
				}
				repository.baseOID = value
				repository.Head = value[:7]
			}
		case "branch.head":
			if value != "(detached)" {
				repository.Branch = value
			}
		case "branch.ab":
			var upstream Upstream
			ahead, behind, _ := strings.Cut(value, " ")
			ahead, aheadSigned := strings.CutPrefix(ahead, "+")
			behind, behindSigned := strings.CutPrefix(behind, "-")
			var aheadErr, behindErr error
			upstream.Ahead, aheadErr = strconv.Atoi(ahead)
			upstream.Behind, behindErr = strconv.Atoi(behind)
			if !aheadSigned || !behindSigned || aheadErr != nil || behindErr != nil {
				return false
			}
			repository.Upstream = &upstream
		}
		return true
	}
	kind, rest, _ := strings.Cut(field, " ")
	// Each kind's path follows a fixed number of space-separated fields; the path may hold spaces.
	switch kind {
	case "?":
		stream.add(File{Code: "N", Path: rest})
	case "u":
		fields := strings.SplitN(rest, " ", 10)
		if len(fields) != 10 {
			return false
		}
		stream.add(File{Code: "U", Path: fields[9]})
	case "1":
		fields := strings.SplitN(rest, " ", 8)
		if len(fields) != 8 || len(fields[0]) != 2 {
			return false
		}
		code := "M"
		if strings.Contains(fields[0], "D") {
			code = "D"
		} else if strings.Contains(fields[0], "A") {
			code = "A"
		}
		stream.add(File{Code: code, Path: fields[7]})
	case "2":
		fields := strings.SplitN(rest, " ", 9)
		if len(fields) != 9 || fields[8] == "" {
			return false
		}
		stream.renamed = fields[8]
	default:
		return false
	}
	return true
}

// add counts a record and lists it while the list has room. A path that is not
// UTF-8 is counted and never listed.
func (stream *statusStream) add(file File) {
	repository := stream.repository
	repository.Changed++
	if !utf8.ValidString(file.Path) || !utf8.ValidString(file.From) {
		return
	}
	size := len(file.Path) + len(file.From)
	if len(repository.Files) == maximumFiles || stream.pathBytes+size > maximumPathBytes {
		stream.full = true
	}
	if stream.full {
		return
	}
	stream.pathBytes += size
	repository.Files = append(repository.Files, file)
}

// diffOutput retains a bounded prefix. Drain the pipe so git can distinguish
// its own failure from the reader reaching a display limit.
type diffOutput struct {
	text    []byte
	clipped bool
}

func (o *diffOutput) Write(p []byte) (int, error) {
	n := min(len(p), (1<<20)-len(o.text)) // a frozen diff may span several 64 KiB wire pages
	o.text = append(o.text, p[:n]...)
	o.clipped = o.clipped || n < len(p)
	return len(p), nil
}
