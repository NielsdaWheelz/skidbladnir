package checkout

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

const (
	maximumOutputBytes = 64 * 1024
	maximumFiles       = 32
	maximumPathBytes   = 8 * 1024
)

// git runs one git child in folder and reports its exit status. The child has its
// own process group, killed on ctx's end and again after Wait for descendants of a
// leader that exited. Its failure to start is ErrNoGit; ctx's deadline is ErrSlow.
func (service *Service) git(ctx context.Context, folder string, stdout, stderr io.Writer, arguments ...string) (int, error) {
	command := service.gitCommand(ctx, folder, arguments...)
	command.Stdout, command.Stderr = stdout, stderr
	startErr, waitErr := process.RunGroup(command)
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

func (service *Service) gitCommand(ctx context.Context, folder string, arguments ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, service.gitPath, append([]string{"-c", "core.fsmonitor=false"}, arguments...)...)
	command.Dir, command.Env = folder, service.environment
	return command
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
	limit  int // zero uses the ordinary Git command limit
	buffer bytes.Buffer
	over   bool
}

func (output *capped) Write(chunk []byte) (int, error) {
	limit := output.limit
	if limit == 0 {
		limit = maximumOutputBytes
	}
	if len(chunk) > limit-output.buffer.Len() {
		output.over = true
		return 0, errors.New("git output exceeds limit")
	}
	return output.buffer.Write(chunk)
}

// gitFields splits NUL-delimited Git output across pipe writes.
type gitFields struct {
	pending []byte
	take    func(string) bool
}

func (fields *gitFields) Write(chunk []byte) (int, error) {
	written := len(chunk)
	for {
		end := bytes.IndexByte(chunk, 0)
		if end < 0 {
			fields.pending = append(fields.pending, chunk...)
			return written, nil
		}
		fields.pending = append(fields.pending, chunk[:end]...)
		chunk = chunk[end+1:]
		if !fields.take(string(fields.pending)) {
			return 0, ErrGit
		}
		fields.pending = fields.pending[:0]
	}
}

type statusFile struct {
	File
	lineCountReason string
	xy              string // Git's index and worktree status columns
	listed          int    // position in Repository.Files, or -1
}

// statusStream retains one status record at a time for file admission. The
// size read additionally keeps each record's paths to match Git's numstat.
type statusStream struct {
	repository *Repository
	files      *[]statusFile
	renamed    statusFile // rename's source is the next field
	pathBytes  int
	full       bool
}

// take reads one field and reports whether it parsed.
func (stream *statusStream) take(field string) bool {
	repository := stream.repository
	if stream.renamed.Path != "" {
		stream.renamed.From = field
		stream.add(stream.renamed)
		stream.renamed = statusFile{}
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
		case "branch.upstream":
			repository.Upstream = &Upstream{Name: value}
			repository.RemoteGone = true
		case "branch.ab":
			upstream := repository.Upstream
			if upstream == nil {
				return false
			}
			ahead, behind, _ := strings.Cut(value, " ")
			ahead, aheadSigned := strings.CutPrefix(ahead, "+")
			behind, behindSigned := strings.CutPrefix(behind, "-")
			var aheadErr, behindErr error
			upstream.Ahead, aheadErr = strconv.Atoi(ahead)
			upstream.Behind, behindErr = strconv.Atoi(behind)
			if !aheadSigned || !behindSigned || aheadErr != nil || behindErr != nil {
				return false
			}
			repository.RemoteGone = false
		}
		return true
	}
	kind, rest, _ := strings.Cut(field, " ")
	// Each kind's path follows a fixed number of space-separated fields; the path may hold spaces.
	switch kind {
	case "?":
		stream.add(statusFile{File: File{Code: "N", Path: rest}})
	case "u":
		fields := strings.SplitN(rest, " ", 10)
		if len(fields) != 10 {
			return false
		}
		repository.Conflicts++
		stream.add(statusFile{File: File{Code: "U", Path: fields[9]}, lineCountReason: "conflict"})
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
		stream.add(statusFile{
			File:            File{Code: code, Path: fields[7]},
			lineCountReason: gitlinkReason(fields[2], fields[4]),
			xy:              fields[0],
		})
	case "2":
		fields := strings.SplitN(rest, " ", 9)
		if len(fields) != 9 || len(fields[0]) != 2 || fields[8] == "" {
			return false
		}
		stream.renamed = statusFile{
			File: File{Code: "R", Path: fields[8]}, xy: fields[0],
			lineCountReason: gitlinkReason(fields[2], fields[4]),
		}
	default:
		return false
	}
	return true
}

// Git counts a synthetic "Subproject commit" line when a gitlink changes.
// A transition between a blob and a gitlink mixes that line with real text.
func gitlinkReason(base, worktree string) string {
	if base != "160000" && worktree != "160000" {
		return ""
	}
	if (base == "160000" || base == "000000") && (worktree == "160000" || worktree == "000000") {
		return "submodule"
	}
	return "unmeasured"
}

// add counts a record and lists it while the list has room. A path that is not
// UTF-8 is counted and never listed.
func (stream *statusStream) add(file statusFile) {
	repository := stream.repository
	repository.Changed++
	file.listed = -1
	if utf8.ValidString(file.Path) && utf8.ValidString(file.From) {
		size := len(file.Path) + len(file.From)
		stream.full = stream.full || len(repository.Files) == maximumFiles || stream.pathBytes+size > maximumPathBytes
		if !stream.full {
			file.listed = len(repository.Files)
			stream.pathBytes += size
			repository.Files = append(repository.Files, SizedFile{Code: file.Code, Path: file.Path, From: file.From})
		}
	}
	if stream.files != nil {
		*stream.files = append(*stream.files, file)
	}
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
