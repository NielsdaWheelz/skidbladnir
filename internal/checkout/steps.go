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
	At     time.Time `json:"at"`
	Steps  []string  `json:"steps"`
	Failed *Failure  `json:"failed,omitempty"`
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
	running *Running
	last    *Last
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
	var pr *PullRequest
	var offerPR bool
	if current.running == nil {
		pr, offerPR = service.readPullRequest(ctx, report, supportsMessage(profile))
	}
	report.PullRequest = pr
	report.Next = nextSteps(repo, profile, offerPR)
	report.Running, report.Last = current.running, current.last
}

func nextSteps(repo *Repository, profile agentruntime.Profile, offerPR bool) []string {
	if repo.Conflicts > 0 {
		if profile.Key != "" {
			return []string{"resolve"}
		}
		return nil
	}
	if repo.Branch == "" || repo.Operation != "" {
		return nil
	}
	ahead := repo.Committed != nil && repo.Committed.Count > 0
	behind := 0
	if repo.Upstream != nil {
		ahead = repo.Upstream.Ahead > 0 || repo.RemoteGone && ahead
		behind = repo.Upstream.Behind
	}
	switch {
	case ahead && behind > 0, repo.OldCopies > 0:
	case repo.Changed == 0 && behind > 0:
		return []string{"pull"}
	case repo.Changed > 0:
		if supportsMessage(profile) {
			if behind > 0 {
				return []string{"commit"}
			}
			return []string{"commit", "push"}
		}
	case ahead:
		return []string{"push"}
	case offerPR:
		return []string{"pr"}
	}
	return nil
}

// Start admits exactly the steps in a freshly read report and returns before
// doing the work. The report must come from Actions.Read on this host.
func (actions *Actions) Start(ctx context.Context, service *Service, report Report, profile agentruntime.Profile, steps []string) error {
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
	if len(steps) == 0 || steps[0] == "resolve" || !slices.Equal(steps, report.Next) ||
		current.last != nil && !current.last.At.Before(report.ObservedAt) {
		return ErrChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	first := steps[0]
	if first == "commit" {
		first = "message"
	}
	if actions.runs == nil {
		actions.runs = make(map[string]run)
	}
	actions.runs[key] = run{running: &Running{Step: first, Since: time.Now().UTC()}, last: current.last}
	go actions.run(service, report, profile, slices.Clone(steps))
	return nil
}

func (actions *Actions) run(service *Service, report Report, profile agentruntime.Profile, steps []string) {
	repo := report.Repository
	progress := func(step string) {
		actions.mu.Lock()
		current := actions.runs[repo.gitDir]
		if current.running.Step != step {
			current.running = &Running{Step: step, Since: time.Now().UTC()}
			actions.runs[repo.gitDir] = current
		}
		actions.mu.Unlock()
	}
	result := &Last{Steps: steps}
	for _, step := range steps {
		progressStep := step
		if step == "commit" {
			progressStep = "message"
		}
		progress(progressStep)
		var err error
		switch step {
		case "commit":
			err = service.commit(report, profile, progress)
		case "push", "pull":
			args := []string{"pull", "--ff-only"}
			if step == "push" {
				args = []string{"push"}
				if repo.Upstream == nil {
					args = append(args, "-u", "origin", repo.Branch)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			// A paired commit changes HEAD itself. Every step still belongs
			// to the original worktree and branch, even across hooks.
			err = service.requireBranch(ctx, report, step == steps[0])
			if err == nil {
				err = service.runGit(ctx, report.Folder, nil, args...)
			}
			cancel()
		case "pr":
			err = service.createPullRequest(report, profile)
		}
		if err != nil {
			result.Failed = &Failure{Step: step, Line: err.Error()}
			break
		}
	}
	actions.mu.Lock()
	result.At = time.Now().UTC()
	actions.runs[repo.gitDir] = run{last: result}
	actions.mu.Unlock()
}

func (service *Service) requireBranch(ctx context.Context, report Report, sameHead bool) error {
	fresh, _, err := service.status(ctx, report.Folder, nil)
	if err != nil {
		return err
	}
	initial, current := report.Repository, fresh.Repository
	if current == nil || current.gitDir != initial.gitDir || current.Branch != initial.Branch ||
		sameHead && current.baseOID != initial.baseOID || current.Conflicts != 0 || current.Operation != "" {
		return ErrChanged
	}
	return nil
}

func (service *Service) runGit(ctx context.Context, folder string, extraEnv []string, args ...string) error {
	command := service.gitCommand(ctx, folder, args...)
	command.Env = slices.Concat(command.Env, []string{"GIT_SSH_COMMAND=ssh -o BatchMode=yes"}, extraEnv)
	return runCommand(ctx, command)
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
