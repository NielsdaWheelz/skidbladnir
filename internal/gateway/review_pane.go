package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/charmbracelet/x/ansi"
)

const paneSnapshotLimit = 8<<20 + 4096

// The worker's atomic snapshot is the only read authority for an offline pane.
type retainedPane struct {
	LaunchID      string              `json:"launch_id"`
	Items         [][]json.RawMessage `json:"items"`
	Gaps          []string            `json:"gaps"`
	RenderedLines int                 `json:"rendered_lines"`
	CutPending    bool                `json:"cut_pending"`
}

func (g *Gateway) openPaneView(w http.ResponseWriter, ctx context.Context, in api.ReviewPageRequest, target sessions.TerminalTarget, session sessions.Session) {
	file, account, err := g.sessions.OpenPaneWindow(ctx, target)
	var page api.ReviewPage
	if err == nil {
		defer file.Close()
		page = api.ReviewPage{
			Session: api.SessionRef{Machine: g.machine.String(), TmuxID: target.TmuxID, IdentityToken: target.IdentityToken},
			WorkID:  in.WorkID, TabLabel: session.TmuxName, WorkspaceLabel: session.Group.String(),
			Capabilities: []string{"copy", "quote", "jump"}, Activity: "offline",
		}
		page, err = paneView(file, account, in, page)
	}
	if err == nil {
		if in.Epoch != "" && in.Epoch != page.Epoch {
			reviewError(w, review.ErrStale)
			return
		}
		_, err = g.sessions.ResolveTerminal(ctx, target)
		if err != nil {
			writeError(w, terminalFailure(err))
			return
		}
		if in.Kind == "edits" {
			page = editReviewPage(page, in.Turn)
			page, err = review.CodePage(page, in)
		} else if in.WorkID == "" {
			page.Capabilities = append(page.Capabilities, "edits")
		}
		reviewResult(w, page, err)
		return
	}
	switch {
	case errors.Is(err, managedworker.ErrReviewThreadChanged):
		writeError(w, errorTerminalTargetChanged)
	case errors.Is(err, managedworker.ErrReviewWorkUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewWorkScopeUnavailable", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, managedworker.ErrReviewPositionUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewPositionUnavailable", Message: err.Error()}, http.StatusGone})
	case errors.Is(err, managedworker.ErrReviewWindowExpired):
		writeError(w, apiError{api.Error{Code: "ReviewWindowExpired", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, review.ErrInvalid), errors.Is(err, review.ErrOversize):
		reviewError(w, err)
	default:
		writeError(w, apiError{api.Error{Code: "ReviewSourceOffline", Message: "retained pane output unavailable"}, http.StatusServiceUnavailable})
	}
}

func paneView(file *os.File, account string, in api.ReviewPageRequest, page api.ReviewPage) (api.ReviewPage, error) {
	raw, err := io.ReadAll(io.LimitReader(file, paneSnapshotLimit+1))
	var snapshot retainedPane
	if err != nil || len(raw) > paneSnapshotLimit || json.Unmarshal(raw, &snapshot) != nil ||
		!api.ValidUUID(snapshot.LaunchID) || snapshot.CutPending || snapshot.RenderedLines < 0 {
		return page, managedworker.ErrReviewViewOffline
	}
	scope := in.Conversation
	if scope != nil && scope.Account != account {
		return page, managedworker.ErrReviewThreadChanged
	}
	var rows []api.ReviewBlock
	var conversation *api.ReviewConversation
	legacyProjection := false
	seen := make(map[[6]string]struct{}, len(snapshot.Items))
	for _, item := range snapshot.Items {
		var key []string
		var row *api.ReviewBlock
		var renderEnd int
		if len(item) != 3 || json.Unmarshal(item[0], &key) != nil ||
			json.Unmarshal(item[1], &row) != nil || json.Unmarshal(item[2], &renderEnd) != nil ||
			renderEnd < 0 || renderEnd > snapshot.RenderedLines || !validPaneEntry(key, row, renderEnd) {
			return page, managedworker.ErrReviewViewOffline
		}
		var position [6]string
		copy(position[:], key)
		if _, exists := seen[position]; exists {
			return page, managedworker.ErrReviewViewOffline
		}
		seen[position] = struct{}{}
		provider := "Codex"
		if key[0] == "claude" {
			provider = "Claude"
		}
		if scope != nil && (!scope.MatchesAccount(provider, account) || scope.Thread != "" && scope.Thread != key[1]) {
			continue
		}
		if conversation == nil {
			conversation = &api.ReviewConversation{Provider: provider, Account: account, Thread: key[1]}
		} else if conversation.Provider != provider || conversation.Thread != key[1] {
			return page, managedworker.ErrReviewThreadChanged
		}
		if row != nil && row.Source.Kind == "item" && row.Source.Projection != api.ReviewProjectionVersion(key[0]) {
			legacyProjection = true
			row = nil
		}
		if row == nil {
			// A missing projection fences a selection across this gap.
			rows = append(rows, api.ReviewBlock{})
		} else if in.WorkID == "" || row.WorkID == in.WorkID {
			row.Source.Account = account
			rows = append(rows, *row)
		}
	}
	if conversation == nil {
		return page, managedworker.ErrReviewThreadChanged
	}
	if in.WorkID != "" && !slices.ContainsFunc(rows, func(row api.ReviewBlock) bool { return row.ID != "" }) {
		return page, managedworker.ErrReviewWorkUnavailable
	}
	page.Conversation, page.Epoch = conversation, snapshot.LaunchID
	page.Revision = fmt.Sprintf("offline:%x", sha256.Sum256(append(raw, in.WorkID...)))
	page.Gaps = append(snapshot.Gaps, "offline_archive_unavailable")
	if legacyProjection {
		page.Gaps = append(page.Gaps, api.ReviewProjectionUnverified)
	}
	slices.Sort(page.Gaps)
	page.Gaps = slices.Compact(page.Gaps)
	page.OmittedBefore = true
	page.Blocks = []api.ReviewBlock{}
	if in.Latest && in.Since == page.Revision {
		page.Unchanged = true
		return page, nil
	}
	page.Reset = in.Latest && in.Since != ""
	if in.Seek != nil {
		return seekPanePage(page, rows, *in.Seek)
	}
	return windowPanePage(page, rows, in.Cursor, nil)
}

func validPaneEntry(key []string, row *api.ReviewBlock, renderEnd int) bool {
	if len(key) < 4 || len(key) > 6 || key[0] != "codex" && key[0] != "claude" || key[1] == "" || key[3] == "" {
		return false
	}
	if row == nil {
		return len(key) >= 5 && key[2] != "" && key[4] != "" && (len(key) == 5 || key[0] == "codex" && key[5] != "" && key[5] != key[1])
	}
	if row.ID != key[3] || row.StartByte != 0 || row.MoreInItem ||
		row.WorkID != "" && !api.ValidReviewWorkID(row.WorkID) ||
		!utf8.ValidString(row.VisibleText) || strings.ContainsFunc(row.VisibleText, func(r rune) bool {
		return r != '\n' && r != '\t' && unicode.IsControl(r)
	}) {
		return false
	}
	expected := api.ReviewSource{Provider: key[0], Thread: key[1]}
	if len(key) == 4 {
		expected.Kind = "pane-output"
		id, ok := strings.CutPrefix(row.ID, "pane-output:")
		return ok && len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" &&
			row.WorkID == key[2] && !row.Sealed && renderEnd > 0 && row.Source == expected
	}
	projection := api.ReviewProjectionVersion(key[0])
	if key[0] == "codex" && row.Source.Projection > 0 && row.Source.Projection < projection {
		projection = row.Source.Projection // validate the saved position, then withhold its body
	}
	expected.Kind, expected.Projection, expected.Turn, expected.Item, expected.ItemKind =
		"item", projection, key[2], row.ID, key[4]
	expected.Cutoff, expected.DisplayOnly, expected.ExportOnly = row.Source.Cutoff, row.Source.DisplayOnly, row.Source.ExportOnly
	if len(key) == 6 {
		expected.NativeThread = key[5]
		if key[0] != "codex" || key[5] == "" || key[5] == key[1] {
			return false
		}
	}
	return key[2] != "" && key[4] != "" && row.Source == expected && row.Sealed == (expected.Cutoff != "")
}

func seekPanePage(page api.ReviewPage, rows []api.ReviewBlock, seek api.ReviewSeek) (api.ReviewPage, error) {
	if seek.Cancel {
		page.SeekState = "cancelled"
		return page, nil
	}
	if seek.Continuation != "" {
		return page, managedworker.ErrReviewWindowExpired
	}
	if len(seek.Parts) == 0 {
		return page, review.ErrInvalid
	}
	row := slices.IndexFunc(rows, func(row api.ReviewBlock) bool { return row.Source == seek.Parts[0].Source })
	var words strings.Builder
	for i, anchor := range seek.Parts {
		if anchor.Source.DisplayOnly || anchor.Source.ExportOnly || anchor.Source.Kind != "item" || anchor.Source.Cutoff == "" || anchor.StartByte < 0 || anchor.EndByte <= anchor.StartByte ||
			seek.Seal && (anchor.PrefixDigest != "" || len(anchor.Text) != anchor.EndByte-anchor.StartByte) ||
			!seek.Seal && !api.ValidSHA256(anchor.PrefixDigest) {
			return page, review.ErrInvalid
		}
		if row < 0 {
			return page, managedworker.ErrReviewPositionUnavailable
		}
		if i > 0 {
			previous := seek.Parts[i-1]
			if previous.Source == anchor.Source {
				if previous.EndByte != anchor.StartByte {
					return page, managedworker.ErrReviewPositionUnavailable
				}
			} else {
				row++
				for row < len(rows) && rows[row].ID != "" && rows[row].Source != anchor.Source {
					row++
				}
				if row >= len(rows) || rows[row].ID == "" {
					return page, managedworker.ErrReviewPositionUnavailable
				}
				words.WriteByte('\n')
			}
		}
		if row >= len(rows) || rows[row].Source != anchor.Source || !rows[row].Sealed {
			return page, managedworker.ErrReviewPositionUnavailable
		}
		visible := rows[row].VisibleText
		start, end := anchor.StartByte, anchor.EndByte
		if end > len(visible) || !paneBoundary(visible, start) || !paneBoundary(visible, end) {
			return page, managedworker.ErrReviewPositionUnavailable
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(visible[:end])))
		selected := visible[start:end]
		if seek.Seal && anchor.Text != selected || !seek.Seal && anchor.PrefixDigest != digest {
			return page, managedworker.ErrReviewPositionUnavailable
		}
		words.WriteString(selected)
		if words.Len() > api.ReviewTextLimit {
			return page, review.ErrOversize
		}
		seek.Parts[i].PrefixDigest = digest
	}
	page.SeekState = "found"
	if !seek.Seal {
		page, err := windowPanePage(page, rows, "", seek.Parts)
		if err != nil {
			return page, err
		}
		// A verified range may cross a pagination boundary picked by a different viewer.
		merged := page.Blocks[:0]
		for _, block := range page.Blocks {
			if n := len(merged); n > 0 && block.Source == merged[n-1].Source && block.Continues(merged[n-1]) {
				merged[n-1].VisibleText += block.VisibleText
				merged[n-1].MoreInItem = block.MoreInItem
			} else {
				merged = append(merged, block)
			}
		}
		page.Blocks = merged
		return page, nil
	}
	page.Citation = &api.ReviewCitation{
		ID:   api.NewUUID(),
		Text: words.String(), Parts: seek.Parts, Route: page.Session, WorkID: page.WorkID,
	}
	for i := range page.Citation.Parts {
		page.Citation.Parts[i].Text = ""
	}
	if review.ValidateSegments([]api.ReviewSegment{{Citation: page.Citation}}) != nil {
		return page, review.ErrInvalid
	}
	return page, nil
}

func paneBoundary(text string, index int) bool {
	if index == 0 || index == len(text) {
		return true
	}
	if !utf8.RuneStart(text[index]) {
		return false
	}
	for offset := 0; offset < index; {
		cluster, _ := ansi.FirstGraphemeCluster(text[offset:], ansi.GraphemeWidth)
		offset += len(cluster)
		if offset >= index {
			return offset == index
		}
	}
	return false
}

// Windows address a revision and the exact scoped sequence. A cursor from
// another pane, revision, work scope, or live worker cannot move this window.
func windowPanePage(page api.ReviewPage, rows []api.ReviewBlock, cursor string, selection []api.ReviewAnchor) (api.ReviewPage, error) {
	var windows []api.ReviewBlock
	for _, row := range rows {
		if row.ID == "" {
			continue
		}
		data, _ := api.EncodeJSON(row)
		if len(data) < api.ReviewResponseLimit/2 {
			windows = append(windows, row)
			continue
		}
		for offset := 0; offset < len(row.VisibleText); {
			start := offset
			end := start
			for offset < len(row.VisibleText) {
				cluster, _ := ansi.FirstGraphemeCluster(row.VisibleText[offset:], ansi.GraphemeWidth)
				offset += len(cluster)
				if offset-start > 64<<10 {
					if end != start {
						offset = end
					}
					break
				}
				end = offset
			}
			if end == start {
				if !slices.Contains(page.Gaps, "retention_limit") {
					page.Gaps = append(page.Gaps, "retention_limit")
				}
				continue
			}
			part := row
			part.StartByte, part.VisibleText, part.MoreInItem = start, row.VisibleText[start:end], end < len(row.VisibleText)
			windows = append(windows, part)
		}
	}
	if len(windows) == 0 {
		return page, nil
	}
	start, end := len(windows), len(windows)
	backward := true
	needed := 0
	if len(selection) > 0 {
		locate := func(part api.ReviewAnchor, at int) int {
			return slices.IndexFunc(windows, func(w api.ReviewBlock) bool {
				return part.Source == w.Source && at >= w.StartByte && at-w.StartByte < len(w.VisibleText)
			})
		}
		first, last := selection[0], selection[len(selection)-1]
		start = locate(first, first.StartByte)
		needed = locate(last, last.EndByte-1) + 1
		if start < 0 || needed <= start {
			return page, managedworker.ErrReviewPositionUnavailable
		}
		end, backward = start, false
	}

	if cursor != "" {
		revision, tail, _ := strings.Cut(cursor, "/")
		direction, position, _ := strings.Cut(tail, "/")
		index, err := strconv.Atoi(position)
		if revision != page.Revision || err != nil || direction != "before" && direction != "after" ||
			index < 0 || index > len(windows) || direction == "after" && index == len(windows) || direction == "before" && index == 0 {
			return page, managedworker.ErrReviewWindowExpired
		}
		start, end, backward = index, index, direction == "before"
	}
	header, _ := api.EncodeJSON(page)
	budget := api.ReviewResponseLimit - len(header) - 512
	for {
		index := end
		if backward {
			index = start - 1
		}
		if index < 0 || index >= len(windows) {
			break
		}
		data, _ := api.EncodeJSON(windows[index])
		budget -= len(data) + 1
		if budget < 0 {
			if start == end {
				return page, review.ErrOversize
			}
			break
		}
		if backward {
			start--
		} else {
			end++
		}
	}
	page.Blocks = windows[start:end]
	if end < needed {
		// A saved quote can span more surrounding work than one reply holds.
		// Keep every verified source interval and disclose the missing context.
		spans := make(map[api.ReviewSource]api.ReviewByteRange, len(selection))
		for _, p := range selection {
			r, ok := spans[p.Source]
			if !ok {
				r.StartByte = p.StartByte
			}
			r.EndByte = p.EndByte
			spans[p.Source] = r
		}
		page.Blocks = nil
		for _, w := range windows[start:needed] {
			r, ok := spans[w.Source]
			if !ok {
				continue
			}
			a, z := max(0, r.StartByte-w.StartByte), min(len(w.VisibleText), r.EndByte-w.StartByte)
			if z <= a {
				continue
			}
			w.MoreInItem = w.MoreInItem || z < len(w.VisibleText)
			w.StartByte += a
			w.VisibleText = w.VisibleText[a:z]
			page.Blocks = append(page.Blocks, w)
		}
		page.Gaps = append(page.Gaps, "selection_context_omitted")
		end = needed
		data, _ := api.EncodeJSON(page)
		if len(data)+512 > api.ReviewResponseLimit {
			return page, review.ErrOversize
		}
	}
	if start > 0 {
		page.ClippedBefore = true
		page.OlderCursor = fmt.Sprintf("%s/before/%d", page.Revision, start)
	}
	if end < len(windows) {
		page.ClippedAfter = true
		page.NewerCursor = fmt.Sprintf("%s/after/%d", page.Revision, end)
	}
	return page, nil
}
