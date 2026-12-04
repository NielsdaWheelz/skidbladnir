package checkout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const commitPrompt = `You write the commit message for the staged change below.
Say what was changed and why.
Follow the pattern of this repository's previous commit messages, shown below.
Write slowly and briefly, in simple language, not jargon.
Return a JSON object with keys: subject, body.`

const prPrompt = `You write the pull request title and body for the change below.
Say what was changed and why.
Write slowly and briefly, in simple language, not jargon.
Return a JSON object with keys: subject, body.`

type message struct {
	Subject string `json:"subject" required:"true"`
	Body    string `json:"body" required:"true"`
}

func (service *Service) commit(report Report, profile agentruntime.Profile, progress func(string)) error {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	text, err := service.commitMessage(ctx, report, profile)
	cancel()
	if err != nil {
		return err
	}
	progress("commit")
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := service.requireBranch(ctx, report); err != nil {
		return err
	}
	if err := service.runGit(ctx, report.Folder, nil, "add", "-A"); err != nil {
		return err
	}
	args := []string{"commit", "-m", text.Subject}
	if text.Body != "" {
		args = append(args, "-m", text.Body)
	}
	return service.runGit(ctx, report.Folder, nil, args...)
}

func (service *Service) commitMessage(ctx context.Context, report Report, profile agentruntime.Profile) (message, error) {
	scratch, err := os.MkdirTemp("", "skid-message-")
	if err != nil {
		return message{}, err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	current, err := os.ReadFile(filepath.Join(report.Repository.gitDir, "index"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// An unborn checkout has no index. git add creates the scratch index.
	case err != nil:
		return message{}, err
	default:
		if err := os.WriteFile(index, current, 0o600); err != nil {
			return message{}, err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if err := service.runGit(ctx, report.Folder, env, "add", "-A"); err != nil {
		return message{}, err
	}
	rangeArgs := []string{"--cached"}
	if report.Repository.baseOID != "" {
		rangeArgs = append(rangeArgs, report.Repository.baseOID)
	}
	return service.writeMessage(ctx, report, profile, scratch, commitPrompt, env, rangeArgs)
}

// writeMessage takes the same name list, patch and prior messages for either
// the temporary index (commit) or the pushed branch relative to default (PR).
func (service *Service) writeMessage(ctx context.Context, report Report, profile agentruntime.Profile, scratch, instruction string, env, diffRange []string) (message, error) {
	var history bytes.Buffer
	repo := report.Repository
	if repo.baseOID != "" {
		status, err := service.git(ctx, report.Folder, &history, nil, "-c", "i18n.logOutputEncoding=UTF-8", "log", "-10", "--format=%B", repo.baseOID, "--")
		if err != nil {
			return message{}, err
		}
		if status != 0 {
			return message{}, ErrGit
		}
	}
	readDiff := func(format string, limit int) (string, error) {
		args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", format}
		args = append(args, diffRange...)
		args = append(args, "--")
		var output textPrefix
		output.limit = 4 * limit
		command := service.gitCommand(ctx, report.Folder, args...)
		command.Env = slices.Concat(command.Env, env)
		command.Stdout = &output
		if err := runCommand(ctx, command); err != nil {
			return "", err
		}
		text := []rune(string(output.bytes))
		return string(text[:min(len(text), limit)]), nil
	}
	files, err := readDiff("--name-status", 6000)
	if err != nil {
		return message{}, err
	}
	diffRange = append([]string{"--minimal"}, diffRange...)
	patch, err := readDiff("--patch", 40000)
	if err != nil {
		return message{}, err
	}
	prompt := fmt.Sprintf("%s\n\nPrevious messages:\n%s\nBranch: %s\n\nFiles:\n%s\n\nPatch:\n%s\n", instruction, history.String(), repo.Branch, files, patch)
	return service.generateMessage(ctx, report.Folder, profile, scratch, prompt)
}

type textPrefix struct {
	bytes []byte
	limit int
}

func (prefix *textPrefix) Write(data []byte) (int, error) {
	prefix.bytes = append(prefix.bytes, data[:min(prefix.limit-len(prefix.bytes), len(data))]...)
	return len(data), nil
}

const messageSchema = `{"type":"object","properties":{"subject":{"type":"string"},"body":{"type":"string"}},"required":["subject","body"],"additionalProperties":false}`

func (service *Service) generateMessage(ctx context.Context, folder string, profile agentruntime.Profile, scratch, prompt string) (message, error) {
	encoded, err := service.generateStructured(ctx, folder, profile, scratch, prompt, "", messageSchema)
	if err != nil {
		return message{}, err
	}

	var result message
	if strictjson.Decode(encoded, &result) != nil || strings.TrimSpace(result.Subject) == "" ||
		strings.ContainsRune(result.Subject, 0) || strings.ContainsRune(result.Body, 0) {
		return message{}, errors.New("the model returned an invalid message.")
	}
	return result, nil
}

// GenerateThreadTitle runs the enrolled native executable without opening a conversation writer.
func GenerateThreadTitle(ctx context.Context, home, executable string, profile agentruntime.Profile, prompt string) (string, error) {
	scratch, err := os.MkdirTemp("", "skid-title-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	const schema = `{"type":"object","properties":{"title":{"type":"string"}},"required":["title"],"additionalProperties":false}`
	encoded, err := New(home, "").generateStructured(ctx, scratch, profile, scratch, prompt, executable, schema)
	if err != nil {
		return "", err
	}
	var response struct {
		Title string `json:"title" required:"true"`
	}
	if err := strictjson.Decode(encoded, &response); err != nil {
		return "", errors.New("the model returned an invalid title.")
	}
	title := strings.TrimSpace(response.Title)
	if title == "" || len([]rune(title)) > 160 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return "", errors.New("the model returned an invalid title.")
	}
	return title, nil
}

func (service *Service) generateStructured(ctx context.Context, folder string, profile agentruntime.Profile, scratch, prompt, executable, schemaJSON string) ([]byte, error) {
	var command *exec.Cmd
	var wire capped
	var encoded []byte
	switch profile.Provider {
	case agentruntime.ProviderClaude:
		if executable == "" {
			executable = "claude"
		}
		account, err := user.Current()
		if err != nil {
			return nil, errors.New("the local account could not be read.")
		}
		command = exec.CommandContext(ctx, executable, "-p", "--output-format", "json", "--json-schema", schemaJSON,
			"--model", "claude-haiku-5-5", "--tools", "", "--no-session-persistence", "--strict-mcp-config",
			"--disable-slash-commands", "--permission-mode", "dontAsk", "--safe-mode", "--settings", `{"disableAllHooks":true}`)
		command.Env = slices.Concat(service.environment, []string{
			"USER=" + account.Username, "ENABLE_TOOL_SEARCH=false", "ENABLE_CLAUDEAI_MCP_SERVERS=false", "CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS=1",
		})
		if profile.ClaudeConfigDir != "" {
			command.Env = append(command.Env, "CLAUDE_CONFIG_DIR="+profile.ClaudeConfigDir)
		}
	case agentruntime.ProviderCodex:
		enrolled := executable != ""
		if !enrolled {
			executable = "codex"
		}
		schema := filepath.Join(scratch, "schema.json")
		if err := os.WriteFile(schema, []byte(schemaJSON), 0o600); err != nil {
			return nil, err
		}
		command = exec.CommandContext(ctx, executable, "exec", "--ephemeral", "-s", "read-only", "-m", "gpt-6-luna",
			"--ignore-rules", "-c", `model_reasoning_effort="low"`,
			"-c", `approval_policy="never"`, "-c", "project_doc_max_bytes=0", "-c", `web_search="disabled"`,
			"--disable", "hooks", "--disable", "shell_tool", "--disable", "view_image", "--disable", "image_generation",
			"--disable", "computer_use", "--disable", "browser_use", "--disable", "in_app_browser", "--disable", "apps",
			"--disable", "plugins", "--disable", "remote_plugin", "--disable", "multi_agent", "--disable", "multi_agent_v2",
			"--disable", "code_mode", "--disable", "code_mode_host", "--disable", "sleep_tool", "--disable", "goals",
			"--output-schema", schema, "--output-last-message", filepath.Join(scratch, "message.json"), "-")
		command.Env = slices.Concat(service.environment, []string{"CODEX_HOME=" + profile.Home})
		args := []string{"--ignore-user-config"}
		if enrolled {
			// The selected profile owns its model transport. Keep it, but disable its MCP tools.
			list := exec.CommandContext(ctx, executable, "mcp", "list", "--json")
			list.Env, list.Dir = command.Env, folder
			var output capped
			list.Stdout = &output
			var servers []struct {
				Name    string
				Enabled bool
			}
			if runCommand(ctx, list) != nil || json.Unmarshal(output.buffer.Bytes(), &servers) != nil {
				return nil, errors.New("could not verify the enrolled profile's tools.")
			}
			args = []string{"--skip-git-repo-check"}
			var entries []string
			for _, server := range servers {
				if !server.Enabled {
					continue
				}
				name, _ := json.Marshal(server.Name)
				entries = append(entries, string(name)+"={enabled=false}")
				if !strings.ContainsAny(server.Name, ".=") {
					args = append(args, "-c", "mcp_servers."+server.Name+".enabled=false")
				}
			}
			if len(entries) > 0 {
				args = append(args, "-c", "mcp_servers={"+strings.Join(entries, ",")+"}")
			}
		}
		command.Args = slices.Insert(command.Args, len(command.Args)-1, args...)
	default:
		return nil, errors.New("the agent profile cannot write a message.")
	}
	command.Dir, command.Stdin, command.Stdout = folder, strings.NewReader(prompt), &wire
	runErr := runCommand(ctx, command)
	if profile.Provider == agentruntime.ProviderCodex {
		if runErr != nil {
			return nil, runErr
		}
		file, err := os.Open(filepath.Join(scratch, "message.json"))
		if err != nil {
			return nil, errors.New("codex returned no message.")
		}
		defer file.Close()
		encoded, err = io.ReadAll(io.LimitReader(file, maximumOutputBytes+1))
		if err != nil || len(encoded) > maximumOutputBytes {
			return nil, errors.New("codex returned an unreadable message.")
		}
	} else {
		var reply struct {
			Error  bool            `json:"is_error"`
			Errors []string        `json:"errors"`
			Result string          `json:"result"`
			Value  json.RawMessage `json:"structured_output"`
		}
		if json.Unmarshal(wire.buffer.Bytes(), &reply) != nil {
			if runErr != nil {
				return nil, runErr
			}
			return nil, errors.New("claude returned an unreadable message.")
		}
		if reply.Error || runErr != nil {
			if reply.Error {
				detail := reply.Result
				if len(reply.Errors) != 0 {
					detail = reply.Errors[len(reply.Errors)-1]
				}
				detail = lastLine(detail)
				if detail != "" {
					return nil, errors.New(detail)
				}
			}
			if runErr != nil {
				return nil, runErr
			}
			return nil, errors.New("claude failed to write the message.")
		}
		encoded = reply.Value
	}
	return encoded, nil
}
