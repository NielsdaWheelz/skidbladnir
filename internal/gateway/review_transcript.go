package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) exportTranscript(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewTranscriptRequest](w, r)
	if !ok {
		return
	}
	pageIn := api.ReviewPageRequest{Target: in.Target, Kind: "conversation", Latest: true, Conversation: in.Conversation, WorkID: in.WorkID, Epoch: in.Epoch}
	if !validPageRequest(pageIn) || in.Mode != "" && in.Mode != api.ReviewTranscriptLastResponse {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx := r.Context()
	target := sessions.TerminalTarget{TmuxID: in.Target.TmuxID, IdentityToken: in.Target.IdentityToken, PaneID: in.Target.PaneID}
	check, stop := context.WithTimeout(ctx, 5*time.Second)
	session, actor, err := g.reviewDestination(check, in.Target)
	stop()
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	read := func(ctx context.Context, req api.ReviewPageRequest) (api.ReviewPage, error) {
		if session.Agent == nil || session.Agent.WorkerSocket == "" {
			return api.ReviewPage{}, managedworker.ErrReviewViewOffline
		}
		if actor.Account == "" || req.Conversation != nil && !req.Conversation.MatchesAccount(actor.Foreground.Provider, actor.Account) {
			return api.ReviewPage{}, managedworker.ErrReviewThreadChanged
		}
		view, err := managedworker.ReadView(ctx, session.Agent.WorkerSocket, actor.Foreground.Provider, actor.Account, req)
		return api.ReviewPage{
			Conversation: &api.ReviewConversation{Provider: actor.Foreground.Provider, Account: actor.Account, Thread: view.Thread},
			Epoch:        view.Epoch, WorkID: view.WorkID, Blocks: view.Blocks,
			Gaps:        slices.DeleteFunc(view.Gaps, func(gap string) bool { return gap == "prior_native_coverage_unverified" }),
			OlderCursor: view.OlderCursor, OmittedBefore: view.OmittedBefore, WorkInspection: view.WorkInspection,
		}, err
	}
	first, err := read(ctx, pageIn)
	live := !transcriptOffline(err)
	if !live {
		if in.Target.ConversationID != "" {
			writeTranscriptError(w, err)
			return
		}
		// The retained projection is replaced atomically. Keep the original inode
		// across every page so a subsequent save cannot change this export.
		check, stop := context.WithTimeout(ctx, 5*time.Second)
		file, account, openErr := g.sessions.OpenPaneWindow(check, target)
		stop()
		if openErr != nil {
			writeTranscriptError(w, managedworker.ErrReviewViewOffline)
			return
		}
		defer file.Close()
		if pageIn.Conversation == nil && actor.Account != "" {
			pageIn.Conversation = &api.ReviewConversation{Provider: actor.Foreground.Provider, Account: actor.Account}
		}
		read = func(_ context.Context, req api.ReviewPageRequest) (api.ReviewPage, error) {
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return api.ReviewPage{}, err
			}
			return paneView(file, account, req, api.ReviewPage{WorkID: req.WorkID})
		}
		first, err = read(ctx, pageIn)
	}
	if err != nil {
		writeTranscriptError(w, err)
		return
	}
	if first.Conversation == nil || !api.ValidUUID(first.Epoch) || first.WorkID != in.WorkID {
		writeTranscriptError(w, managedworker.ErrReviewViewIncompatible)
		return
	}
	if in.Epoch != "" && in.Epoch != first.Epoch {
		reviewError(w, review.ErrStale)
		return
	}
	if first.WorkInspection != nil {
		writeTranscriptError(w, managedworker.ErrReviewWorkUnavailable)
		return
	}
	body, err := openTranscriptFile("skid-transcript-*")
	if err != nil {
		writeError(w, errorInternal)
		return
	}
	defer body.Close()
	keys, err := openTranscriptFile("skid-transcript-index-*")
	if err != nil {
		writeError(w, errorInternal)
		return
	}
	defer keys.Close()
	transcript := transcriptSpool{file: body}
	pageIn.Conversation, pageIn.Epoch = first.Conversation, first.Epoch
	err = readTranscript(ctx, pageIn, first, read, in.Mode == api.ReviewTranscriptLastResponse, &transcript, &transcriptIndex{file: keys})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		writeError(w, apiError{api.Error{Code: "TranscriptCaptureUnavailable", Message: "could not complete transcript capture"}, http.StatusServiceUnavailable})
		return
	}
	// The opening authority does not extend to a replacement writer.
	check, stop = context.WithTimeout(ctx, 5*time.Second)
	current, closing, err := g.reviewDestination(check, in.Target)
	stop()
	if err != nil || live && (current.Agent == nil || *current.Agent != *session.Agent || closing != actor) {
		writeError(w, errorTerminalTargetChanged)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(api.ReviewTranscriptPartial, strconv.FormatBool(transcript.partial))
	w.Header().Set("Content-Length", strconv.FormatInt(transcript.size, 10))
	w.WriteHeader(http.StatusOK)
	// An interrupted transfer leaves a short body against the promised length.
	_ = transcript.stream(ctx, w)
}

func transcriptOffline(err error) bool {
	return errors.Is(err, managedworker.ErrReviewViewOffline) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func writeTranscriptError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, managedworker.ErrReviewThreadChanged):
		writeError(w, errorTerminalTargetChanged)
	case errors.Is(err, managedworker.ErrReviewWorkUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewWorkScopeUnavailable", Message: "exact work transcript unavailable"}, http.StatusConflict})
	case errors.Is(err, managedworker.ErrPassageProtocol):
		writeError(w, errorPassageWorkerMismatch)
	case errors.Is(err, managedworker.ErrReviewViewIncompatible):
		writeError(w, apiError{api.Error{Code: "ManagedViewIncompatible", Message: err.Error()}, http.StatusConflict})
	default:
		writeError(w, apiError{api.Error{Code: "ReviewSourceOffline", Message: "retained transcript unavailable"}, http.StatusServiceUnavailable})
	}
}

type transcriptItem struct {
	kind, originThread, nativeThread, turn, item, itemKind string
	projection                                             int
}

func transcriptPosition(b api.ReviewBlock, in api.ReviewPageRequest) (transcriptItem, bool) {
	s := b.Source
	if !in.Conversation.MatchesAccount(s.Provider, s.Account) || in.Conversation.Thread != s.Thread ||
		in.WorkID != "" && in.WorkID != b.WorkID || b.StartByte < 0 || b.StartByte > math.MaxInt-len(b.VisibleText) {
		return transcriptItem{}, false
	}
	switch s.Kind {
	case "item":
		if s.Item == "" || s.Item != b.ID || s.Turn == "" || s.ItemKind == "" || s.Projection != api.ReviewProjectionVersion(s.Provider) || b.Sealed != (s.Cutoff != "") {
			return transcriptItem{}, false
		}
	case "pane-output":
		if b.ID == "" || b.Sealed {
			return transcriptItem{}, false
		}
	default:
		return transcriptItem{}, false
	}
	return transcriptItem{s.Kind, s.OriginThread, s.NativeThread, s.Turn, b.ID, s.ItemKind, s.Projection}, true
}

type transcriptCapture struct {
	mark     transcriptSpool
	oldest   api.ReviewBlock
	key      transcriptItem
	controls bool
}

func (c *transcriptCapture) add(out *transcriptSpool, b api.ReviewBlock, boundary bool) (bool, error) {
	end := b.StartByte + len(b.VisibleText)
	later := c.oldest
	continues := later.ID != "" && later.Continues(b)
	var gap string
	switch {
	case later.ID == "":
		if b.MoreInItem {
			gap = fmt.Sprintf("item bytes after %d", end)
		} else if !b.Sealed && b.Source.Kind == "item" {
			gap = "completion of the preceding item is unverified"
		}
	case b.Source != later.Source || b.WorkID != later.WorkID || end > later.StartByte || b.StartByte >= later.StartByte:
		return false, nil
	case !continues:
		gap = fmt.Sprintf("item bytes %d to %d", end, later.StartByte)
	case boundary:
		gap = "visible content at this page boundary"
	}
	if gap != "" {
		if err := out.gap(gap); err != nil {
			return false, err
		}
		continues = false
	}
	c.controls = c.controls || strings.ContainsFunc(b.VisibleText, func(r rune) bool {
		return r != '\n' && r != '\t' && unicode.IsControl(r)
	})
	c.oldest = b
	return true, out.add(b.VisibleText, continues)
}

func (c *transcriptCapture) finish(out *transcriptSpool) error {
	if c.oldest.ID == "" {
		return nil
	}
	if c.controls {
		if err := out.file.Truncate(c.mark.end); err != nil {
			return err
		}
		if _, err := out.file.Seek(c.mark.end, io.SeekStart); err != nil {
			return err
		}
		*out = c.mark
		return out.gap("an item has no verified public text")
	}
	if start := c.oldest.StartByte; start > 0 {
		return out.gap(fmt.Sprintf("first %d bytes of the next item", start))
	}
	return nil
}

// The ledger is a read projection, not an export grant. Older visible text
// keeps its existing eligibility; neither a new payload nor an unknown verb travels.
func historicalText(b api.ReviewBlock) bool {
	if b.Source.DisplayOnly {
		return false
	}
	if b.Step == nil {
		return b.Role != api.ReviewWorkRow
	}
	switch b.Step.Verb {
	case "":
		return b.Role != api.ReviewWorkRow
	case api.ReviewThink, api.ReviewPlan, api.ReviewRead, api.ReviewSearch, api.ReviewRun,
		api.ReviewEdit, api.ReviewWrite, api.ReviewWeb, api.ReviewFetch, api.ReviewCall,
		api.ReviewAsk, api.ReviewSee, api.ReviewSys:
		return true
	case api.ReviewAllow, api.ReviewDeny, api.ReviewAnswer:
		return b.Source.ExportOnly
	default:
		return false
	}
}

func readTranscript(ctx context.Context, in api.ReviewPageRequest, page api.ReviewPage,
	read func(context.Context, api.ReviewPageRequest) (api.ReviewPage, error), last bool,
	out *transcriptSpool, index *transcriptIndex,
) error {
	var item transcriptCapture
	var reason string
	var boundary, done, unknownGap bool
	var gaps [len(transcriptGapLabels)]bool
	recordGap := func(code string) {
		for i, kind := range transcriptGapLabels {
			if kind.code == code {
				gaps[i] = true
				return
			}
		}
		unknownGap = true
	}
	for !done {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, gap := range page.Gaps {
			recordGap(gap)
		}
		for i := len(page.Blocks) - 1; i >= 0; i-- {
			b := page.Blocks[i]
			key, valid := transcriptPosition(b, in)
			if !valid {
				reason = "earlier interval has no verified item identity"
				break
			}
			if !historicalText(b) {
				continue
			}
			if b.VisibleText == "" || last && item.oldest.ID == "" && !transcriptAssistant(b, in.WorkID) {
				continue
			}
			if last && item.oldest.ID != "" && key != item.key {
				done = true
				break
			}
			if item.oldest.ID == "" || item.key != key {
				seen, err := index.seen(fmt.Appendf(nil, "item:%q %q %q %q %q %q %d",
					key.kind, key.originThread, key.nativeThread, key.turn, key.item, key.itemKind, key.projection))
				if err != nil {
					return err
				}
				if seen {
					reason = "earlier interval repeats a captured item"
					break
				}
				if err := item.finish(out); err != nil {
					return err
				}
				if boundary {
					if err := out.gap("visible content at this page boundary"); err != nil {
						return err
					}
					boundary = false
				}
				if b.Source.Kind == "pane-output" {
					recordGap("pane_output_order")
				}
				item = transcriptCapture{key: key, mark: *out}
			}
			valid, err := item.add(out, b, boundary)
			if err != nil {
				return err
			}
			if !valid {
				reason = "earlier interval overlaps or differs from the captured item"
				break
			}
			boundary = false
			if last && b.StartByte == 0 {
				done = true
				break
			}
		}
		if reason != "" || done {
			break
		}
		boundary = boundary || page.OmittedBefore && len(page.Gaps) == 0
		cursor := page.OlderCursor
		if cursor == "" {
			break
		}
		if len(cursor) > 512 {
			reason = "earlier interval could not be paged"
			break
		}
		seen, err := index.seen(append([]byte("cursor:"), cursor...))
		if err != nil {
			return err
		}
		if seen {
			reason = "earlier interval could not be paged"
			break
		}
		in.Latest, in.Cursor = false, cursor
		older, err := read(ctx, in)
		if err != nil && !transcriptOffline(err) && !errors.Is(err, managedworker.ErrReviewThreadChanged) &&
			!errors.Is(err, managedworker.ErrReviewWorkUnavailable) && !errors.Is(err, managedworker.ErrReviewWindowExpired) &&
			!errors.Is(err, managedworker.ErrReviewPositionUnavailable) {
			return err
		}
		if err != nil || older.Epoch != in.Epoch || older.WorkID != in.WorkID || older.Conversation == nil || *older.Conversation != *in.Conversation {
			reason = "earlier interval could not be verified at the captured boundary"
			break
		}
		page = older
	}
	if err := item.finish(out); err != nil {
		return err
	}
	if boundary {
		if err := out.gap("visible content at this page boundary"); err != nil {
			return err
		}
	}
	if reason != "" {
		if err := out.gap(reason); err != nil {
			return err
		}
	}
	// These observations have no exact item position in the source.
	for i, gap := range transcriptGapLabels {
		if gaps[i] {
			if err := out.gap(gap.label); err != nil {
				return err
			}
		}
	}
	if unknownGap {
		return out.gap("additional visible detail within the retained interval")
	}
	return nil
}

func transcriptAssistant(b api.ReviewBlock, work string) bool {
	s := b.Source
	return s.Kind == "item" && (s.IsReply() || s.Provider == "codex" && s.ItemKind == "plan" && b.Sealed) &&
		(work != "" || s.NativeThread == "" && !strings.HasPrefix(strings.TrimPrefix(s.Item, "live:"), "agent:"))
}

var transcriptGapLabels = [...]struct{ code, label string }{
	{"offline_archive_unavailable", "native archive while reading the surviving pane window"},
	{"native_window_unavailable", "part of the native pane window"},
	{"provider_connection_lost", "native history while the provider is offline"},
	{api.ReviewProjectionUnverified, "unverified detail within the retained interval"},
	{"retained_order_unverified", "positions of some retained items"},
	{"retained_item_disagrees", "conflicting retained item detail"},
	{"retention_limit", "visible content outside the source’s retention limit"},
	{"retention_store_unavailable", "part of the retained pane window"},
	{"snapshot_changed_during_read", "the live interval that changed during capture"},
	{"pane_output_order", "native positions of pane-only output"},
}
