package hostconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRenderFleetAccountWithTrailingEditorAndPrivatePush(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	base := write("base.yaml", `version: 1
profiles:
  - name: personal
    command: codex
    provider: codex
editor: 'code "$1"'
`)
	account := write("account", "owner@example.invalid\n")
	push := write("push.yaml", `android_push:
  project_id: skid-test
  application_id: test
  sender_id: test
  api_key: test
`)
	off, before, err := Render(base, push, "")
	if err != nil || len(before.Profiles) != 1 || before.AndroidPush == nil || before.Editor != `code "$1"` {
		t.Fatalf("publication off: %s, %v", off, err)
	}
	on, after, err := Render(base, push, account)
	if err != nil || len(after.Profiles) != 2 || after.Profiles[0] != before.Profiles[0] ||
		after.Profiles[1].Name != "antigravity-personal" || after.Profiles[1].AccountEmail != "owner@example.invalid" ||
		after.Editor != before.Editor || after.AndroidPush == nil || *after.AndroidPush != *before.AndroidPush {
		t.Fatalf("publication on: %s, %v", on, err)
	}
	repeated, _, err := Render(base, push, account)
	if err != nil || !bytes.Equal(on, repeated) {
		t.Fatalf("render changed on repeat: %v", err)
	}
	duplicate := write("duplicate.yaml", string(on))
	if _, _, err := Render(duplicate, "", account); err == nil {
		t.Fatal("accepted a second agy profile")
	}
	invalid := write("invalid.yaml", "editor: other\n")
	if _, _, err := Render(base, invalid, account); err == nil {
		t.Fatal("accepted a private override of an unrelated setting")
	}
}
