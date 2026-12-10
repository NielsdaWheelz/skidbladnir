package hostconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/nfc"
	"go.yaml.in/yaml/v3"
	"golang.org/x/text/cases"
)

const DefaultYAML = `version: 1
profiles: []
# shell: /bin/zsh
# terminal: apple-terminal
# new_thread_max_permission: supervised  # supervised, auto-accept-edits, auto or full-access
# auto_settle: {after_days: 7, on_merge: true, keep_pull_requests: false}
# usage_history_retention_days: 92  # positive number of days, or unlimited
# default_machine: laptop
# editor: 'code "$1"'  # runs on the computer showing skid; "$1" is the folder
# replace profiles: [] with:
#   - name: work2
#     label: work 2
#     command: codex-work2
#     provider: codex
#     home: ~/.codex-work2
`

type Profile struct {
	AccountEmail string `yaml:"account_email,omitempty" json:"accountEmail,omitempty"`
	Name         string `yaml:"name" json:"name"`
	Label        string `yaml:"label,omitempty" json:"label"`
	Command      string `yaml:"command" json:"command"`
	Provider     string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Home         string `yaml:"home,omitempty" json:"home,omitempty"`
}

// AndroidPush contains public Firebase client options, never sender credentials.
type AndroidPush struct {
	ProjectID     string `yaml:"project_id" json:"project_id"`
	ApplicationID string `yaml:"application_id" json:"application_id"`
	SenderID      string `yaml:"sender_id" json:"sender_id"`
	APIKey        string `yaml:"api_key" json:"api_key"`
}

func (p AndroidPush) ID() string {
	sum := sha256.Sum256([]byte("skidbladnir.android-push.v1\n" + p.ProjectID + "\n" + p.ApplicationID + "\n" + p.SenderID + "\n" + p.APIKey))
	return hex.EncodeToString(sum[:])
}

// Validate is the one check of these options. project_id also names the fcm send
// url, which fcmpush builds from it unchecked.
func (p AndroidPush) Validate() error {
	if !regexp.MustCompile(`^[a-z][a-z0-9-]{4,62}$`).MatchString(p.ProjectID) {
		return errors.New("android_push.project_id: expected a firebase project id: 5–63 lowercase letters, digits or hyphens, starting with a letter")
	}
	for _, field := range []struct{ name, value string }{
		{"application_id", p.ApplicationID}, {"sender_id", p.SenderID}, {"api_key", p.APIKey},
	} {
		valid := len(field.value) > 0 && len(field.value) <= 256
		for _, c := range []byte(field.value) {
			valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ':' || c == '_' || c == '.' || c == '-')
		}
		if !valid {
			return fmt.Errorf("android_push.%s: required 1–256 ascii identifier characters", field.name)
		}
	}
	return nil
}

// Config is config.yaml. Its json form is the fleet's accepted settings.
type Config struct {
	AutoSettle                *SettlementSettings `yaml:"auto_settle,omitempty" json:"auto_settle,omitempty"`
	NewThreadMaxPermission    string              `yaml:"new_thread_max_permission,omitempty" json:"new_thread_max_permission,omitempty"`
	UsageHistoryRetentionDays string              `yaml:"usage_history_retention_days,omitempty" json:"usage_history_retention_days,omitempty"`
	AndroidPush               *AndroidPush        `yaml:"android_push,omitempty" json:"android_push,omitempty"`
	Version                   int                 `yaml:"version" json:"version"`
	Profiles                  []Profile           `yaml:"profiles" json:"profiles"`
	Shell                     string              `yaml:"shell,omitempty" json:"shell,omitempty"`
	Terminal                  string              `yaml:"terminal,omitempty" json:"terminal,omitempty"`
	DefaultMachine            string              `yaml:"default_machine,omitempty" json:"default_machine,omitempty"`
	Editor                    string              `yaml:"editor,omitempty" json:"editor,omitempty"`
}

type Settings struct {
	AutoSettle                *SettlementSettings `json:"autoSettle,omitempty"`
	NewThreadMaxPermission    string              `json:"newThreadMaxPermission,omitempty"`
	UsageHistoryRetentionDays int                 `json:"usageHistoryRetentionDays,omitempty"`
	Shell                     string              `json:"shell"`
	Terminal                  string              `json:"terminal"`
	DefaultMachine            string              `json:"defaultMachine"`
	Editor                    string              `json:"editor"`
	NativeAntigravity         bool                `json:"nativeAntigravity,omitempty"`
	AntigravityObserverReason string              `json:"antigravityObserverReason,omitempty"`
	Profiles                  []Profile           `json:"profiles"`
}

// Parse admits config.yaml: at most 64 KiB, one yaml document decoded strictly
// into Config (unknown or duplicate keys and wrong value types are errors), then
// the rules the types cannot express. A scalar in a string field keeps its
// literal text, null or "" leaves a field unset, and aliases and merge keys expand.
func Parse(data []byte) (Config, error) {
	if len(data) > 64<<10 {
		return Config{}, errors.New("config: exceeds 64 kib")
	}
	var c Config
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	err := decoder.Decode(&c)
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		return Config{}, errors.New("config: " + strings.Join(typeErr.Errors, "; "))
	}
	if err != nil && !errors.Is(err, io.EOF) { // an empty file is an empty Config
		return Config{}, fmt.Errorf("config: %w", err)
	}
	if !errors.Is(decoder.Decode(new(yaml.Node)), io.EOF) {
		return Config{}, errors.New("config: expected one yaml document")
	}
	if err := validate(&c); err != nil {
		return Config{}, err
	}
	return c, nil
}

func validateNewThreadPermission(value string) error {
	if value != "" && value != "supervised" && api.PermissionLabel(value) == "" {
		return errors.New("new_thread_max_permission: expected supervised, auto-accept-edits, auto or full-access")
	}
	return nil
}

// validate holds the rules the types cannot express and fills each blank label
// with its profile name.
func validate(c *Config) error {
	if err := c.AutoSettle.validate(); err != nil {
		return err
	}
	if err := validateNewThreadPermission(c.NewThreadMaxPermission); err != nil {
		return err
	}
	if c.AndroidPush != nil {
		if err := c.AndroidPush.Validate(); err != nil {
			return err
		}
	}
	if _, err := retentionDays(c.UsageHistoryRetentionDays); err != nil {
		return err
	}
	if c.Version != 1 {
		return errors.New("version: required integer 1")
	}
	if c.Shell != "" && !supportedShell(c.Shell) {
		return errors.New("config.shell: expected absolute bash or zsh path")
	}
	if c.Terminal != "" && c.Terminal != "apple-terminal" && c.Terminal != "ghostty" {
		return errors.New("config.terminal: expected apple-terminal or ghostty")
	}
	if c.Editor != "" && (strings.TrimSpace(c.Editor) == "" || !utf8.ValidString(c.Editor) || strings.ContainsRune(c.Editor, 0)) {
		return errors.New("config.editor: expected nonblank command without nul bytes")
	}
	return validateProfiles(c.Profiles)
}

const defaultUsageHistoryDays = 92

func retentionDays(value string) (int, error) {
	switch value {
	case "":
		return defaultUsageHistoryDays, nil
	case "unlimited":
		return -1, nil
	}
	days, err := strconv.Atoi(value)
	if err != nil || days <= 0 {
		return 0, errors.New("usage_history_retention_days: expected positive days or unlimited")
	}
	return days, nil
}

// UsageHistoryCutoff includes the exact lower bound. Old applied fleet
// settings omit the field and receive the same default as an empty config.
func (s Settings) UsageHistoryCutoff(now time.Time) time.Time {
	days := s.UsageHistoryRetentionDays
	if days == 0 {
		days = defaultUsageHistoryDays
	}
	// Beyond the oldest representable native timestamp there is no cutoff.
	if days < 0 || days > 366*now.Year() {
		return time.Time{}
	}
	cutoff := now.UTC().AddDate(0, 0, -days)
	if cutoff.Before(time.Time{}) {
		return time.Time{}
	}
	return cutoff
}

// Both human YAML and saved desired settings pass these rules before they can become launch profiles.
func validateProfiles(profiles []Profile) error {
	if profiles == nil {
		return errors.New("profiles: required ordered list")
	}
	name := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	names := map[string]bool{}
	accounts := map[[2]string]int{} // (provider, folded label) to the profile that names it
	hasAGY := false
	for i := range profiles {
		p := &profiles[i]
		prefix := fmt.Sprintf("profiles[%d]", i)
		if !name.MatchString(p.Name) {
			return fmt.Errorf("%s.name: use 1–32 lowercase letters, digits, underscores or hyphens; start with a letter", prefix)
		}
		if names[p.Name] {
			return fmt.Errorf("%s.name: duplicate profile", prefix)
		}
		names[p.Name] = true
		labelPath := prefix + ".label"
		if p.Label == "" {
			p.Label = p.Name
			labelPath = prefix + ".name"
		}
		if !utf8.ValidString(p.Label) || utf8.RuneCountInString(p.Label) > 64 || strings.TrimSpace(p.Label) == "" || nfc.Normalize(p.Label) != p.Label ||
			strings.ContainsFunc(p.Label, displaytext.IsControl) {
			return fmt.Errorf("%s.label: use 1–64 visible nfc characters without display controls", prefix)
		}
		if strings.TrimSpace(p.Command) == "" || !utf8.ValidString(p.Command) || strings.ContainsRune(p.Command, 0) {
			return fmt.Errorf("%s.command: required command without nul bytes", prefix)
		}
		switch p.Provider {
		case "antigravity":
			email, err := mail.ParseAddress(p.AccountEmail)
			if err != nil || email.Address != p.AccountEmail || hasAGY {
				return fmt.Errorf("%s: antigravity requires one enrolled account_email per login", prefix)
			}
			hasAGY = true
		case "", "codex", "claude":
			if p.AccountEmail != "" {
				return fmt.Errorf("%s.account_email: only accepted for antigravity", prefix)
			}
		default:
			return fmt.Errorf("%s.provider: expected codex, claude or antigravity", prefix)
		}
		// Labels compare as they render. A provider-less label renders bare, so
		// `terminal` would read as the plain terminal choice; the state labels
		// would read as an unknown or unverified account in either form.
		label := cases.Fold().String(strings.TrimSpace(displaytext.SingleLine(p.Label)))
		if label == "terminal" && p.Provider == "" {
			return fmt.Errorf("%s: reserved for the plain terminal", labelPath)
		}
		switch label {
		case "unknown", "unverified", "account unknown", "account unverified":
			return fmt.Errorf("%s: reserved for an account state", labelPath)
		}
		account := [2]string{p.Provider, label}
		if j, seen := accounts[account]; seen {
			if p.Provider == "" {
				return fmt.Errorf("%s: same label as profiles[%d]", labelPath, j)
			}
			// One antigravity profile per fleet, so only codex and claude clash, and each is its own word.
			return fmt.Errorf("%s: same %s label as profiles[%d]", labelPath, p.Provider, j)
		}
		accounts[account] = i
		if p.Home != "" && p.Provider == "" {
			return fmt.Errorf("%s.home: requires provider", prefix)
		}
		if p.Home != "" && ((!filepath.IsAbs(p.Home) && !strings.HasPrefix(p.Home, "~/")) || !utf8.ValidString(p.Home) || strings.ContainsRune(p.Home, 0)) {
			return fmt.Errorf("%s.home: expected absolute path or ~/…", prefix)
		}
	}
	return nil
}

// supportedShell is the startup integration's rule: an absolute bash or zsh path.
func supportedShell(path string) bool {
	base := filepath.Base(path)
	return filepath.IsAbs(path) && (base == "bash" || base == "zsh") && !strings.ContainsRune(path, 0)
}

// ValidateMachines checks the config's one machine reference, default_machine,
// against the fleet's machine names with the fleet's case-insensitive rule.
func (c Config) ValidateMachines(names []string) error {
	if c.DefaultMachine != "" && !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, c.DefaultMachine) }) {
		return errors.New("default_machine: unknown machine")
	}
	return nil
}

// Resolve derives this host's settings: an empty shell is the login shell, an
// empty terminal apple-terminal, an empty default this host. It is the one check
// of the shell panes exec: a supported path to a regular file this user can
// execute ("" when there is no login shell fails it). Provider homes default and
// expand against home.
func Resolve(c Config, name, home, loginShell string) (Settings, error) {
	if err := validateNewThreadPermission(c.NewThreadMaxPermission); err != nil {
		return Settings{}, err
	}
	if err := c.AutoSettle.validate(); err != nil {
		return Settings{}, err
	}
	s := Settings{AutoSettle: c.AutoSettle, NewThreadMaxPermission: c.NewThreadMaxPermission, Shell: c.Shell, Terminal: c.Terminal, DefaultMachine: c.DefaultMachine, Editor: c.Editor, Profiles: slices.Clone(c.Profiles)}
	days, err := retentionDays(c.UsageHistoryRetentionDays)
	if err != nil {
		return Settings{}, err
	}
	s.UsageHistoryRetentionDays = days
	if err := validateProfiles(s.Profiles); err != nil {
		return Settings{}, err
	}
	if s.Shell == "" {
		s.Shell = loginShell
	}
	if s.Terminal == "" {
		s.Terminal = "apple-terminal"
	}
	if s.DefaultMachine == "" {
		s.DefaultMachine = name
	}
	info, err := os.Stat(s.Shell)
	if !supportedShell(s.Shell) || err != nil || !info.Mode().IsRegular() || syscall.Access(s.Shell, 1) != nil { // 1 is X_OK
		return Settings{}, errors.New("local.shell: no executable bash or zsh on this host")
	}
	for i := range s.Profiles {
		p := &s.Profiles[i]
		if p.Provider == "" {
			continue
		}
		if p.Home == "" {
			switch p.Provider {
			case "antigravity":
				p.Home = filepath.Join(home, ".gemini")
			case "codex":
				p.Home = filepath.Join(home, ".codex")
			case "claude":
				p.Home = filepath.Join(home, ".claude")
			}
		} else if strings.HasPrefix(p.Home, "~/") {
			p.Home = filepath.Join(home, p.Home[2:])
		}
		if !filepath.IsAbs(p.Home) {
			return Settings{}, fmt.Errorf("profiles[%d].home: destination home unavailable", i)
		}
	}
	return s, nil
}

// AntigravityEnrollment reports whether the owner login has opted into the
// fleet's configured subscriber. This file does not attest a provider login.
func AntigravityEnrollment(home, account string) string {
	email, err := os.ReadFile(filepath.Join(home, ".config", "dev-server", "skidbladnir-agy-account"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "enrollment_missing"
	case err != nil || !strings.EqualFold(strings.TrimSpace(string(email)), account):
		return "enrollment_mismatch"
	default:
		return ""
	}
}
