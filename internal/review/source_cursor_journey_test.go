package review

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
)

func TestDirectDiffCursorPreservesLargePatch(t *testing.T) {
	text := strings.Repeat("+ x\\ e\u0301界\n", 79_000)
	page := api.ReviewPage{Blocks: []api.ReviewBlock{{Source: api.ReviewSource{Kind: "diff"}, VisibleText: text}}}
	request := api.ReviewPageRequest{
		Kind: "diff", Worktree: "/tmp/packed", File: &api.ReviewFile{Code: "M", Path: "text.txt"},
		Target: api.Target{TmuxID: "$1", IdentityToken: "same-session", PaneID: "%1"},
	}
	first, err := DiffPage(page, request)
	if err != nil {
		t.Fatal(err)
	}
	if first.NewerCursor == "" {
		t.Fatal("wire-bound output discarded an addressable diff suffix")
	}
	request.Cursor = first.NewerCursor
	second, err := DiffPage(page, request)
	if err != nil {
		t.Fatal(err)
	}
	if second.NewerCursor != "" || second.ClippedAfter || len(second.Blocks) != 1 ||
		second.Blocks[0].StartByte != len(first.Blocks[0].VisibleText) ||
		first.Blocks[0].VisibleText+second.Blocks[0].VisibleText != text {
		t.Fatal("continued diff lost, repeated, or mislabeled bytes")
	}
	for _, shown := range []api.ReviewPage{first, second} {
		encoded, err := api.EncodeJSON(shown)
		if err != nil || len(encoded)+1 > api.ReviewResponseLimit {
			t.Fatalf("wire bound exceeded: %d bytes, %v", len(encoded)+1, err)
		}
	}
	changed := page
	changed.Blocks = []api.ReviewBlock{{Source: page.Blocks[0].Source, VisibleText: text + "new diff"}}
	if _, err := DiffPage(changed, request); !errors.Is(err, ErrStale) {
		t.Fatalf("a changed patch reused an old cursor: %v", err)
	}
	other := request
	other.Target.PaneID = "%2"
	if _, err := DiffPage(page, other); !errors.Is(err, ErrStale) {
		t.Fatalf("one pane reused another pane's cursor: %v", err)
	}
	digest, _, _ := strings.Cut(request.Cursor, ":")
	request.Cursor = digest + ":0:" + strconv.Itoa(strings.Index(text, "e")+1)
	if _, err := DiffPage(page, request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an offset split a combining grapheme: %v", err)
	}
}

func TestReviewAccountIgnoresOnlyProviderCase(t *testing.T) {
	scope := api.ReviewConversation{Provider: "codex", Account: "StableCase", Thread: "native-thread"}
	if !scope.MatchesAccount("Codex", "StableCase") || scope.MatchesAccount("Claude", "StableCase") || scope.MatchesAccount("Codex", "stablecase") {
		t.Fatal("routing must accept provider labels without weakening account identity")
	}
}

func TestLiveGitContinuationRefusesChangedPatch(t *testing.T) {
	host, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(host, "repo")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	run := func(folder string, args ...string) {
		cmd := exec.CommandContext(t.Context(), git, args...)
		cmd.Dir = folder
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run(host, "init", repo)
	path := filepath.Join(repo, "file.txt")
	write := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("baseline\n")
	run(repo, "add", "file.txt")
	run(repo, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Skid Fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	text := strings.Repeat("x\\ e\u0301界\n", 88_000)
	write(text)
	service := checkout.New(host, git)
	req := api.ReviewPageRequest{Kind: "diff", Worktree: repo, File: &api.ReviewFile{Code: "M", Path: "file.txt"}}
	read := func() api.ReviewPage {
		blocks, clipped, err := service.Diff(t.Context(), repo, repo, *req.File)
		if err != nil {
			t.Fatal(err)
		}
		return api.ReviewPage{Blocks: blocks, ClippedAfter: clipped}
	}
	first, err := DiffPage(read(), req)
	if err != nil || first.NewerCursor == "" {
		t.Fatalf("large Git patch did not expose continuation: %v", err)
	}
	req.Cursor = first.NewerCursor
	if _, err := DiffPage(read(), req); err != nil {
		t.Fatalf("unchanged Git patch did not continue: %v", err)
	}
	write("changed near start\n" + text)
	if _, err := DiffPage(read(), req); !errors.Is(err, ErrStale) {
		t.Fatalf("continued a real patch after changing it: %v", err)
	}
}
