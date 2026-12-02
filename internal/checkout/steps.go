package checkout

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

var (
	ErrChanged = errors.New("the checkout changed. read it and try again.")
	ErrBusy    = errors.New("this checkout is already running a step.")
)

type Running struct {
	Step  string    `json:"step"`
	Since time.Time `json:"since"`
}

type Last struct {
	At           time.Time    `json:"at"`
	Steps        []string     `json:"steps"`
	Failed       *Failure     `json:"failed,omitempty"`
	reviewTarget reviewTarget // scope a PR receipt to the forge target it concerns
}

type Failure struct {
	Step string `json:"step"`
	Line string `json:"line"`
}

// Actions owns one transient run and its last outcome per worktree. A finished
// run stays visible on reads until replaced or until the host restarts.
type Actions struct {
	mu   sync.Mutex
	runs map[string]run
}

type run struct {
	running    *Running
	last       *Last
	observed   *retainedReview // last forge observation for busy or overlapping reads
	observedAt time.Time
	created    *retainedReview // last submitted PR until the forge reconciles it
}

func supportsMessage(profile agentruntime.Profile) bool {
	return profile.Home != "" && (profile.Provider == agentruntime.ProviderClaude || profile.Provider == agentruntime.ProviderCodex)
}

// Read adds the current action state and the next valid request to a checkout
// report. A forge lookup can enrich the read, and never holds the run lock.
func (actions *Actions) Read(ctx context.Context, service *Service, report *Report, profile agentruntime.Profile) {
	repo := report.Repository
	if repo == nil {
		return
	}
	actions.mu.Lock()
	current := actions.runs[repo.gitDir]
	actions.mu.Unlock()
	report.Running, report.Last = current.running, current.last
	stale := current.last != nil && !current.last.At.Before(report.ObservedAt)
	actions.readReview(ctx, service, report, profile, current, stale)
	if target := report.reviewTarget; target.origin != "" {
		// Neither Git refs nor GitHub repository names can contain a newline.
		report.PullRequestTarget = target.origin + "\n" + target.base + "\n" + target.head
	}
	if stale {
		report.BlockActions("checking checkout")
		return
	}
	if current.last != nil && current.last.reviewTarget.origin != "" && current.last.reviewTarget != report.reviewTarget {
		report.Last = nil
	}
	report.Next = nil
	if step := nextStep(repo, profile); step != "" {
		report.Next = []string{step}
	}
}

// BlockActions keeps publication visible while preventing checkout actions.
func (report *Report) BlockActions(reason string) {
	report.Next = nil
	report.CanCreatePullRequest = false
	if report.Push != nil {
		report.Push = &PushOffer{Reason: reason}
	}
}

func nextStep(repo *Repository, profile agentruntime.Profile) string {
	if repo.Conflicts > 0 {
		if profile.Key != "" {
			return "resolve"
		}
		return ""
	}
	if repo.Branch == "" || repo.Operation != "" {
		return ""
	}
	ahead, behind := 0, 0
	if repo.Upstream != nil {
		ahead, behind = repo.Upstream.Ahead, repo.Upstream.Behind
	}
	switch {
	case ahead > 0 && behind > 0, repo.OldCopies > 0:
	case repo.Changed == 0 && behind > 0:
		return "pull"
	case repo.Changed > 0:
		if supportsMessage(profile) {
			return "commit"
		}
	}
	return ""
}

// Start admits one offered action from a freshly read report and returns before
// doing the work. The report must come from Actions.Read on this host.
func (actions *Actions) Start(ctx context.Context, service *Service, report Report, profile agentruntime.Profile, step string) error {
	if report.Repository == nil {
		return ErrChanged
	}
	key := report.Repository.gitDir
	actions.mu.Lock()
	defer actions.mu.Unlock()
	current := actions.runs[key]
	if current.running != nil {
		return ErrBusy
	}
	allowed := len(report.Next) == 1 && report.Next[0] == step && step != "resolve"
	if step == "pr" {
		allowed = report.CanCreatePullRequest
	} else if step == "push" {
		allowed = report.Push != nil && report.Push.Ready
	}
	if !allowed || current.last != nil && !current.last.At.Before(report.ObservedAt) {
		return ErrChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	phase := step
	if step == "commit" {
		phase = "message"
	}
	if actions.runs == nil {
		actions.runs = make(map[string]run)
	}
	current.running = &Running{Step: phase, Since: time.Now().UTC()}
	actions.runs[key] = current
	go actions.run(service, report, profile, step)
	return nil
}

func (actions *Actions) run(service *Service, report Report, profile agentruntime.Profile, step string) {
	key := report.Repository.gitDir
	var err error
	var created *retainedReview
	switch step {
	case "commit":
		err = service.commit(report, profile, func(phase string) {
			actions.mu.Lock()
			current := actions.runs[key]
			current.running = &Running{Step: phase, Since: time.Now().UTC()}
			actions.runs[key] = current
			actions.mu.Unlock()
		})
	case "push", "pull":
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		err = service.requireBranch(ctx, report)
		if err == nil {
			args := []string{"pull", "--ff-only"}
			if step == "push" {
				args = []string{"push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no"}
				if report.Repository.Upstream == nil {
					args = append(args, "-u")
				}
				args = append(args, "--", report.Push.remote, "refs/heads/"+report.Repository.Branch+":"+report.Push.ref)
			}
			err = service.runGit(ctx, report.Folder, nil, args...)
		}
		cancel()
	case "pr":
		created, err = service.createPullRequest(report, profile)
	}
	result := &Last{At: time.Now().UTC(), Steps: []string{step}}
	if err != nil {
		result.Failed = &Failure{Step: step, Line: err.Error()}
	}
	actions.mu.Lock()
	current := actions.runs[key]
	current.running, current.last = nil, result
	if step == "pr" {
		result.reviewTarget = report.reviewTarget
		current.created = created
	}
	actions.runs[key] = current
	actions.mu.Unlock()
}

func (service *Service) requireBranch(ctx context.Context, report Report) error {
	fresh, _, err := service.status(ctx, report.Folder, nil)
	if err != nil {
		return err
	}
	initial, current := report.Repository, fresh.Repository
	if current == nil || current.gitDir != initial.gitDir || current.Branch != initial.Branch ||
		current.baseOID != initial.baseOID || current.Conflicts != 0 || current.Operation != "" {
		return ErrChanged
	}
	return nil
}

func (service *Service) runGit(ctx context.Context, folder string, extraEnv []string, args ...string) error {
	command := service.gitCommand(ctx, folder, args...)
	command.Env = slices.Concat(command.Env, []string{"GIT_SSH_COMMAND=ssh -o BatchMode=yes"}, extraEnv)
	if args[0] != "push" {
		return runCommand(ctx, command)
	}
	var status outputTail
	command.Stdout = &status
	err := runCommand(ctx, command)
	if err != nil && ctx.Err() == nil {
		// Porcelain gives the rejected ref's reason separately from the
		// generic command failure and hints on stderr.
		for _, line := range strings.Split(strings.ToValidUTF8(string(status.bytes), "�"), "\n") {
			if fields := strings.SplitN(line, "\t", 3); len(fields) == 3 && fields[0] == "!" {
				if _, reason, ok := strings.Cut(fields[2], " ("); ok && strings.HasSuffix(reason, ")") {
					return errors.New(strings.TrimSuffix(reason, ")"))
				}
				return errors.New(fields[2])
			}
		}
	}
	return err
}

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
