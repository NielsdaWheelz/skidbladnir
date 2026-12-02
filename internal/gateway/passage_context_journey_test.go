package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestPassageContextResumesThroughGateway(t *testing.T) {
	mh, err := machine.Parse("mh-11111111111111111111111111111111")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	g := New(Config{Machine: mh, StateDir: dir})
	const action = "00000000-0000-4000-8000-000000000001"
	const aside = "00000000-0000-4000-8000-000000000002"
	const page = 32768
	host := mh.String()
	id := tmux.ServerIdentity{Epoch: "v1-00000000000000000000000000000000", PID: "1", StartTime: "1"}
	parent := map[string]any{"machine": host, "tmuxId": "$0", "identityToken": id.SessionToken("$0")}
	destination := map[string]any{
		"machine": host, "profile": "claude-test", "provider": "Claude", "account": "test-account",
		"model": "sonnet", "cwd": dir, "supervisor": parent,
	}
	literal := append(bytes.Repeat([]byte("tool result 世 é\n"), 10000), []byte("last included")...)
	if len(literal) < 4*page {
		t.Fatalf("expected more than 128 KiB, got %d", len(literal))
	}
	manifest := map[string]any{
		"actionId": action, "source": parent, "destination": destination,
		"length": len(literal), "sha256": fmt.Sprintf("%x", sha256.Sum256(literal)),
	}
	put := func(offset int, data []byte, status, next int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"manifest": manifest, "page": data})
		if err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/v1/review-asides/%s/input/%s?offset=%d", aside, action, offset)
		req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.PassageProtocolHeader, api.PassageProtocol)
		out := httptest.NewRecorder()
		g.routes.ServeHTTP(&trackedResponseWriter{ResponseWriter: out, dispatch: "not_sent"}, req)
		if out.Code != status {
			t.Fatalf("offset %d, got %d want %d: %s", offset, out.Code, status, out.Body.String())
		}
		if next >= 0 {
			var v struct {
				Next   int  `json:"nextOffset"`
				Sealed bool `json:"sealed"`
			}
			if err := json.Unmarshal(out.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
			if v.Next != next || v.Sealed != (next == len(literal)) {
				t.Fatalf("offset %d: got %+v want next %d", offset, v, next)
			}
		}
	}
	put(page, literal[page:2*page], http.StatusConflict, -1)
	put(0, literal[:page], http.StatusOK, page)
	g = New(Config{Machine: mh, StateDir: dir})
	put(0, literal[:page], http.StatusOK, page)
	different := bytes.Clone(literal[:page])
	different[1] ^= 1
	put(0, different, http.StatusConflict, -1)
	for offset := page; offset < len(literal); offset += page {
		next := min(offset+page, len(literal))
		chunk := bytes.Clone(literal[offset:next])
		if offset == page {
			chunk[0] ^= 1
		}
		if next == len(literal) {
			put(offset, chunk, http.StatusConflict, -1)
		} else {
			put(offset, chunk, http.StatusOK, next)
		}
	}
	for offset := 0; offset < len(literal); offset += page {
		next := min(offset+page, len(literal))
		put(offset, literal[offset:next], http.StatusOK, next)
	}
	g = New(Config{Machine: mh, StateDir: dir})
	put(0, literal[:page], http.StatusOK, len(literal))
}

func TestPassageContextStopsWithinTurn(t *testing.T) {
	block := func(item, kind, value string, offset int) api.ReviewBlock {
		return api.ReviewBlock{
			ID: item, VisibleText: value, StartByte: offset, Sealed: true,
			Source: api.ReviewSource{Kind: "item", Provider: "claude", Thread: "thread", Turn: "turn",
				Item: item, ItemKind: kind, Cutoff: "reply", Account: "scope", Projection: 1},
		}
	}
	tool := block("tool", "tool_result", "projected tool output", 0)
	first := block("chosen", "assistant", "first part", 0)
	first.MoreInItem = true
	second := block("chosen", "assistant", " second part", len(first.VisibleText))
	later := block("later", "user", "EXCLUDED SAME-TURN STEER", 0)
	var buf bytes.Buffer
	scope := api.ReviewTarget{Account: "scope", Thread: "thread"}
	_, err := writeHistoryRange(&buf, api.ReviewContextRange{Target: scope, Candidates: []api.ReviewSource{first.Source}}, func(cursor string) (managedworker.Page, error) {
		if cursor == "" {
			return managedworker.Page{Blocks: []api.ReviewBlock{tool, first}, NextCursor: "next"}, nil
		}
		return managedworker.Page{Blocks: []api.ReviewBlock{second, later}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "projected tool output") || !strings.Contains(buf.String(), "first part second part") ||
		strings.Contains(buf.String(), later.VisibleText) {
		t.Fatalf("incorrect endpoint: %q", buf.String())
	}
}

func TestPassageContextOrdersCandidatesByTheirReplies(t *testing.T) {
	makeBlock := func(item, kind, cutoff string) api.ReviewBlock {
		return api.ReviewBlock{
			ID: item, VisibleText: item, Sealed: true,
			Source: api.ReviewSource{Kind: "item", Provider: "claude", Thread: "thread", Turn: "turn",
				Item: item, ItemKind: kind, Cutoff: cutoff, Account: "scope", Projection: 1},
		}
	}
	earlier := makeBlock("early/0", "assistant", "early")
	tool := makeBlock("tool/0", "tool_result", "enclosure")
	progress := makeBlock("progress/0", "assistant", "enclosure")
	enclosure := makeBlock("enclosure/0", "assistant", "enclosure")
	excluded := makeBlock("excluded/0", "user", "even-later")
	var buf bytes.Buffer
	scope := api.ReviewTarget{Account: "scope", Thread: "thread"}
	bounds, err := writeHistoryRange(&buf, api.ReviewContextRange{
		Target: scope, Start: &tool.Source, Candidates: []api.ReviewSource{progress.Source, earlier.Source, tool.Source},
	}, func(string) (managedworker.Page, error) {
		return managedworker.Page{Blocks: []api.ReviewBlock{earlier, tool, progress, enclosure, excluded}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if bounds.First != tool.Source || bounds.Last != enclosure.Source || !strings.Contains(buf.String(), enclosure.VisibleText) ||
		strings.Contains(buf.String(), earlier.VisibleText) || strings.Contains(buf.String(), excluded.VisibleText) {
		t.Fatalf("incorrect range: %q", buf.String())
	}
}

func TestPassageContextUsesOnlyGapsInsideItsRange(t *testing.T) {
	reply := api.ReviewBlock{ID: "reply", VisibleText: "complete", Sealed: true, Source: api.ReviewSource{
		Kind: "item", Provider: "codex", Account: "scope", Thread: "thread", Turn: "turn",
		Item: "reply", ItemKind: "agentMessage", Projection: 1, Cutoff: "turn",
	}}
	for _, earlier := range []bool{true, false} {
		t.Run(fmt.Sprint(earlier), func(t *testing.T) {
			var buf bytes.Buffer
			rng := api.ReviewContextRange{Target: api.ReviewTarget{Account: "scope", Thread: "thread"},
				Candidates: []api.ReviewSource{reply.Source}}
			if earlier {
				rng.Start = &reply.Source
			}
			bounds, err := writeHistoryRange(&buf, rng, func(cursor string) (managedworker.Page, error) {
				if cursor != "" {
					return managedworker.Page{OmittedBefore: true}, nil
				}
				return managedworker.Page{Blocks: []api.ReviewBlock{reply}, OmittedBefore: earlier, NextCursor: "after"}, nil
			})
			if err != nil || bounds.Last != reply.Source || !strings.Contains(buf.String(), "complete") {
				t.Fatalf("gap outside the selected range affected the result: %+v %v", bounds, err)
			}
		})
	}
}
