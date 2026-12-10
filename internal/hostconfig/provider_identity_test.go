package hostconfig

import (
	"os"
	"path/filepath"
	"testing"
)

// Provider identity: (provider, case-folded label) names one account, and the
// labels that read as an identity state are reserved.
func TestProfileLabelsNameOneAccountPerProvider(t *testing.T) {
	profile := func(name, label, provider string) string {
		row := "  - name: " + name + "\n    command: " + name + "\n"
		if label != "" {
			row += "    label: \"" + label + "\"\n"
		}
		if provider != "" {
			row += "    provider: " + provider + "\n"
		}
		return row
	}
	refused := []struct{ yaml, want string }{
		{profile("codex", "", "codex") + profile("claude-work", "Work", "claude") + profile("claude-work2", "work", "claude"),
			"profiles[2].label: same claude label as profiles[1]"},
		{profile("work", "", "codex") + profile("work2", "WORK", "codex"),
			"profiles[1].label: same codex label as profiles[0]"},
		{profile("build", "Build", "") + profile("make", "build", ""),
			"profiles[1].label: same label as profiles[0]"},
		{profile("work", "", "codex") + profile("work2", "work ", "codex"),
			"profiles[1].label: same codex label as profiles[0]"},
		{profile("work", "", "codex") + profile("work2", "work⁠", "codex"),
			"profiles[1].label: same codex label as profiles[0]"},
		{profile("terminal", "", ""),
			"profiles[0].name: reserved for the plain terminal"},
		{profile("work", "", "codex") + profile("unknown", "", "claude"),
			"profiles[1].name: reserved for an account state"},
		{profile("codex", "", "codex") + profile("spare", "account unknown", "codex"),
			"profiles[1].label: reserved for an account state"},
		{profile("shell", "Terminal", ""),
			"profiles[0].label: reserved for the plain terminal"},
		{profile("codex", "", "codex") + profile("spare", "Unknown", "codex"),
			"profiles[1].label: reserved for an account state"},
		{profile("scratch", "unverified", ""),
			"profiles[0].label: reserved for an account state"},
	}
	for _, c := range refused {
		_, err := Parse([]byte("version: 1\nprofiles:\n" + c.yaml))
		if err == nil || err.Error() != c.want {
			t.Errorf("want %q, got %v for\n%s", c.want, err, c.yaml)
		}
	}

	accepted := profile("personal", "", "codex") + profile("work", "", "codex") + profile("work2", "work 2", "codex") +
		profile("claude-work", "work", "claude") + profile("claude-work2", "work 2", "claude") + profile("build", "work", "") +
		profile("codex-terminal", "terminal", "codex")
	if _, err := Parse([]byte("version: 1\nprofiles:\n" + accepted)); err != nil {
		t.Errorf("different providers may share a label: %v", err)
	}

	// The fleet's agy row joins a codex account of the same name.
	dir := t.TempDir()
	base, account := filepath.Join(dir, "base.yaml"), filepath.Join(dir, "account")
	if err := os.WriteFile(base, []byte("version: 1\nprofiles:\n"+profile("personal", "", "codex")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(account, []byte("owner@example.invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, rendered, err := Render(base, "", account)
	if err != nil || len(rendered.Profiles) != 2 || rendered.Profiles[1].Label != "personal" {
		t.Errorf("agy row: %+v, %v", rendered.Profiles, err)
	}
}
