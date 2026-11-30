package review

import (
	"crypto/rand"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/charmbracelet/x/ansi"
)

// Pages retains the last 32 captures. A frozen cursor always reads the same
// bytes, even after the file, terminal or active session has changed.
type Pages struct {
	mu    sync.RWMutex
	pages []capture
}
type capture struct {
	api.ReviewPage
	target               api.Target
	kind                 string
	worktree             string
	file                 api.ReviewFile
	checkout             api.ReviewCheckout
	origin               *AsideOrigin
	after                string // preceding explicitly adjoined capture
	providerContinuation bool
}

// The caller holds mu for the lifetime of the returned pointer.
func (p *Pages) find(id string) (*capture, error) {
	for i := range p.pages {
		if p.pages[i].ID == id {
			return &p.pages[i], nil
		}
	}
	return nil, ErrMissing
}

func (p *Pages) Freeze(page api.ReviewPage, request api.ReviewPageRequest, origin *AsideOrigin) (api.ReviewPage, error) {
	page.ID = rand.Text()
	page.CapturedAt = time.Now().UTC()
	page.ClippedBefore = page.ClippedBefore || page.OmittedBefore
	for i := range page.Blocks {
		page.Blocks[i].ID = strconv.Itoa(i + 1)
	}
	c := capture{ReviewPage: page, target: request.Target, kind: request.Kind, worktree: request.Worktree, origin: origin}
	if request.File != nil {
		c.file = *request.File
	}
	if request.Checkout != nil {
		c.checkout = *request.Checkout
	}
	adjacent := request.AppendTo
	if id, native := strings.CutPrefix(request.Cursor, "provider:"); native {
		if adjacent != "" && adjacent != id {
			return api.ReviewPage{}, ErrInvalid
		}
		adjacent = id
		c.providerContinuation = true
	}
	out, err := c.window(0, 0)
	if err != nil {
		return api.ReviewPage{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if adjacent != "" {
		parent, err := p.find(adjacent)
		if err != nil {
			return api.ReviewPage{}, err
		}
		if parent.Session != c.Session {
			return api.ReviewPage{}, ErrStale
		}
		c.after = adjacent
	}
	if len(p.pages) == 32 {
		p.pages = slices.Delete(p.pages, 0, 1)
	}
	p.pages = append(p.pages, c)
	return out, nil
}

// ProviderCursor resolves the native cursor and thread held by the source.
func (p *Pages) ProviderCursor(in api.ReviewPageRequest, actor api.ReviewTarget) (string, string, error) {
	id := strings.TrimPrefix(in.Cursor, "provider:")
	p.mu.RLock()
	defer p.mu.RUnlock()
	c, err := p.find(id)
	if err != nil {
		return "", "", err
	}
	if c.kind != "conversation" || c.target != in.Target || c.NextCursor == "" || c.origin == nil || c.origin.Target.Thread == "" {
		return "", "", ErrStale
	}
	actor.Thread = c.origin.Target.Thread
	if actor != c.origin.Target {
		return "", "", ErrStale
	}
	return c.NextCursor, actor.Thread, nil
}

// A local cursor starts with a colon; the provider cursor is wrapped separately
// by the gateway. Both remain opaque to clients.
func (p *Pages) Continue(in api.ReviewPageRequest) (api.ReviewPage, error) {
	fields := strings.Split(in.Cursor, ":")
	if len(fields) != 4 || fields[0] != "" {
		return api.ReviewPage{}, ErrInvalid
	}
	block, e1 := strconv.Atoi(fields[2])
	offset, e2 := strconv.Atoi(fields[3])
	if e1 != nil || e2 != nil || block < 0 || offset < 0 {
		return api.ReviewPage{}, ErrInvalid
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	c, err := p.find(fields[1])
	if err != nil {
		return api.ReviewPage{}, err
	}
	if c.target != in.Target || c.kind != in.Kind || c.worktree != in.Worktree ||
		in.File != nil && c.file != *in.File || in.Checkout != nil && c.checkout != *in.Checkout {
		return api.ReviewPage{}, ErrStale
	}
	if block >= len(c.Blocks) {
		return api.ReviewPage{}, ErrInvalid
	}
	text := c.Blocks[block].VisibleText
	if offset > 0 && (offset == len(text) || !validRange(text, 0, offset)) {
		return api.ReviewPage{}, ErrInvalid
	}
	return c.window(block, offset)
}

func (c capture) window(index, offset int) (api.ReviewPage, error) {
	out := c.ReviewPage
	out.Blocks = []api.ReviewBlock{}
	out.ClippedBefore = out.ClippedBefore || index != 0 || offset != 0
	out.OmittedBefore = out.OmittedBefore && index == 0 && offset == 0
	out.NextCursor = ""
	// Bound the largest possible continuation envelope before admitting whole blocks.
	envelope := out
	envelope.MoreInCapture, envelope.OmittedBefore = true, true
	envelope.NextCursor = fmt.Sprintf(":%s:%d:%d", c.ID, len(c.Blocks), math.MaxInt)
	metadata, _ := api.EncodeJSON(envelope)
	budget := (64 << 10) - len(metadata) - 1
	for index < len(c.Blocks) {
		block := c.Blocks[index]
		block.StartByte += offset
		block.VisibleText = block.VisibleText[offset:]
		shape := block
		shape.VisibleText = ""
		frame, _ := api.EncodeJSON(shape)
		if len(block.VisibleText)+len(frame) < budget {
			data, _ := api.EncodeJSON(block)
			if len(data) < budget {
				out.Blocks = append(out.Blocks, block)
				budget -= len(data) + 1
				index++
				offset = 0
				continue
			}
		}
		if len(out.Blocks) != 0 {
			break
		}
		// A single giant tool item, hunk or logical line crosses a wire page.
		// Split on a displayed grapheme and retain the block's original byte offset.
		room := budget - len(frame) - 1
		end := 0
		var stops []int
		for end < len(block.VisibleText) && end < room {
			grapheme, _ := ansi.FirstGraphemeCluster(block.VisibleText[end:], ansi.GraphemeWidth)
			end += len(grapheme)
			if end <= room {
				stops = append(stops, end)
			}
		}
		fit := sort.Search(len(stops), func(i int) bool {
			encoded, _ := api.EncodeJSON(block.VisibleText[:stops[i]])
			return len(encoded)-2 > room
		})
		if fit == 0 {
			// The fast budget reserves cursor space. Before omitting a grapheme, try its exact envelope.
			grapheme, _ := ansi.FirstGraphemeCluster(block.VisibleText, ansi.GraphemeWidth)
			end = len(grapheme)
		} else {
			end = stops[fit-1]
		}
		block.VisibleText = block.VisibleText[:end]
		offset += end
		if offset == len(c.Blocks[index].VisibleText) {
			index++
			offset = 0
		}
		candidate := out
		candidate.Blocks = []api.ReviewBlock{block}
		candidate = c.withCursor(candidate, index, offset)
		if fit != 0 {
			return candidate, nil
		}
		if data, _ := api.EncodeJSON(candidate); len(data)+1 <= 64<<10 {
			return candidate, nil
		}
		if room <= 0 || end == 0 {
			return api.ReviewPage{}, ErrOversize
		}
		out.OmittedBefore, out.ClippedBefore = true, true
	}
	return c.withCursor(out, index, offset), nil
}

func (c capture) withCursor(out api.ReviewPage, index, offset int) api.ReviewPage {
	if index < len(c.Blocks) {
		out.MoreInCapture = true
		out.ClippedAfter = true
		out.NextCursor = fmt.Sprintf(":%s:%d:%d", c.ID, index, offset)
	} else if c.NextCursor != "" {
		out.NextCursor = "provider:" + c.ID
	}
	return out
}

// validRange walks whole extended grapheme clusters. UTF-8 validity alone
// admits an offset between a base letter and its combining accent.
func validRange(text string, start, end int) bool {
	if start < 0 || end <= start || end > len(text) {
		return false
	}
	at := 0
	started := start == 0
	for at < end {
		grapheme, _ := ansi.FirstGraphemeCluster(text[at:], ansi.GraphemeWidth)
		at += len(grapheme)
		if at == start {
			started = true
		}
	}
	return started && at == end
}

// selectionSource keeps the original hunk header and locates the selected
// lines on each side. A deleted line consumes only an old-side coordinate.
func selectionSource(block api.ReviewBlock, start, end int) api.ReviewSource {
	source := block.Source
	if source.Kind != "diff" || source.Hunk == "" {
		return source
	}
	old, newLine := source.OldStart, source.NewStart
	source.OldCount, source.NewCount = 0, 0
	pos := 0
	for line := range strings.SplitAfterSeq(block.VisibleText, "\n") {
		if pos >= end {
			break
		}
		next := pos + len(line)
		if len(line) > 0 {
			oldLine := line[0] == '-' || line[0] == ' '
			addedLine := line[0] == '+' || line[0] == ' '
			if next > start && (oldLine || addedLine) {
				if source.OldCount == 0 && source.NewCount == 0 {
					source.OldStart, source.NewStart = old, newLine
				}
				if oldLine {
					source.OldCount++
				}
				if addedLine {
					source.NewCount++
				}
			}
			if oldLine {
				old++
			}
			if addedLine {
				newLine++
			}
		}
		pos = next
	}
	return source
}

// Excerpt accepts one continuous selection in displayed block order. A client
// can display adjoining pages from the same session, such as a tool and a diff.
func (p *Pages) Excerpt(pageID string, parts []api.ReviewPart) (api.ReviewSnapshot, *AsideOrigin, error) {
	if len(parts) == 0 || parts[0].PageID != pageID {
		return api.ReviewSnapshot{}, nil, ErrInvalid
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	var result api.ReviewSnapshot
	var previous *capture
	var origin *AsideOrigin
	lastBlock, lastEnd := 0, 0
	size := 0
	for len(parts) != 0 {
		part := parts[0]
		parts = parts[1:]
		page, err := p.find(part.PageID)
		if err != nil {
			return api.ReviewSnapshot{}, nil, err
		}
		index, err := strconv.Atoi(part.BlockID)
		if err != nil || index <= 0 || index > len(page.Blocks) {
			return api.ReviewSnapshot{}, nil, ErrInvalid
		}
		block := page.Blocks[index-1]
		start, end := part.StartByte-block.StartByte, part.EndByte-block.StartByte
		if block.ID != part.BlockID || !validRange(block.VisibleText, start, end) {
			return api.ReviewSnapshot{}, nil, ErrInvalid
		}
		// Consecutive wire windows of a captured block carry separate validated ranges.
		for len(parts) != 0 && parts[0].PageID == part.PageID && parts[0].BlockID == part.BlockID {
			next := parts[0]
			if next.StartByte != part.EndByte || !validRange(block.VisibleText[end:], 0, next.EndByte-next.StartByte) {
				return api.ReviewSnapshot{}, nil, ErrInvalid
			}
			part.EndByte = next.EndByte
			end = part.EndByte - block.StartByte
			parts = parts[1:]
		}
		continues := false
		if previous == nil {
			result = api.ReviewSnapshot{Session: page.Session, WorkspaceLabel: page.WorkspaceLabel, TabLabel: page.TabLabel}
			origin = page.origin
		} else {
			prev := previous.Blocks[lastBlock-1]
			if page.Session != previous.Session || lastEnd != prev.StartByte+len(prev.VisibleText) || start != 0 {
				return api.ReviewSnapshot{}, nil, ErrInvalid
			}
			if page == previous {
				if index != lastBlock+1 {
					return api.ReviewSnapshot{}, nil, ErrInvalid
				}
			} else if lastBlock != len(previous.Blocks) || index != 1 || page.after != previous.ID || page.OmittedBefore {
				return api.ReviewSnapshot{}, nil, ErrInvalid
			}
			if block.StartByte > 0 && (page == previous || page.providerContinuation) {
				if !block.Continues(prev) {
					return api.ReviewSnapshot{}, nil, ErrStale
				}
				continues = true
				if block.Source.Cutoff != prev.Source.Cutoff {
					origin = nil
				}
			} else {
				size++ // one displayed line feed between independent blocks
			}
			if origin != nil && page != previous && (!page.providerContinuation || !reflect.DeepEqual(origin, page.origin)) {
				origin = nil
			}
		}
		previous, lastBlock, lastEnd = page, index, part.EndByte
		size += end - start
		if size > api.ReviewTextLimit {
			return api.ReviewSnapshot{}, nil, ErrOversize
		}
		// Include the unselected part of the endpoint lines and two adjacent
		// lines on each side. An end at a newline already closes the last line.
		source := selectionSource(block, start, end)
		for n := 0; n < 3; n++ {
			cut := strings.LastIndexByte(block.VisibleText[:start], '\n')
			if cut < 0 {
				start = 0
				break
			}
			start = cut
			if n == 2 {
				start++
			}
		}
		for n := 0; n < 3; n++ {
			if n == 0 && block.VisibleText[end-1] == '\n' {
				continue
			}
			cut := strings.IndexByte(block.VisibleText[end:], '\n')
			if cut < 0 {
				end = len(block.VisibleText)
				break
			}
			end += cut + 1
		}
		clippedAfter := end < len(block.VisibleText) || index == len(page.Blocks) && page.ClippedAfter
		if continues {
			last := &result.Parts[len(result.Parts)-1]
			last.WindowText += block.VisibleText[:end]
			last.EndByte, last.ClippedAfter = part.EndByte, clippedAfter
		} else {
			result.Parts = append(result.Parts, api.ReviewSnapshotPart{
				PageID: part.PageID, BlockID: block.ID, StartByte: part.StartByte, EndByte: part.EndByte,
				Source: source, WindowStart: block.StartByte + start, WindowText: block.VisibleText[start:end],
				ClippedBefore: block.StartByte+start > 0 || index == 1 && page.ClippedBefore, ClippedAfter: clippedAfter,
			})
		}
	}
	if origin != nil && origin.SettingsDigest != "" && historyScope(result) {
		result.History = &api.ReviewHistoryContext{Profile: origin.Target.Profile, Account: origin.Target.Account, CWD: origin.CWD}
	} else {
		origin = nil
		// Individually completed items can still be a mixed or unproved scope.
		// The exported capture alone determines the historical affordance.
		for i := range result.Parts {
			result.Parts[i].Source.Cutoff = ""
		}
	}
	if data, _ := api.EncodeJSON(result); len(data) > api.RequestBodyLimit {
		result = result.SelectionOnly()
		if data, _ := api.EncodeJSON(result); len(data) > api.RequestBodyLimit {
			return api.ReviewSnapshot{}, nil, ErrOversize
		}
	}
	return result, origin, nil
}

// ValidateSnapshot admits a paired client's retained copy for display. No
// source label in this document proves access to a live provider conversation.
func ValidateSnapshot(s api.ReviewSnapshot) error {
	if !sessions.ValidSessionRef(s.Session) || s.TabLabel == "" || len(s.Parts) == 0 {
		return ErrInvalid
	}
	if h := s.History; h != nil && (h.Profile == "" || h.Account == "" || !filepath.IsAbs(h.CWD) || !historyScope(s)) {
		return ErrInvalid
	}
	size := len(s.Parts) - 1
	for _, p := range s.Parts {
		if p.PageID == "" || p.BlockID == "" || p.WindowStart < 0 || p.StartByte < p.WindowStart || p.EndByte <= p.StartByte || !utf8.ValidString(p.WindowText) || !validRange(p.WindowText, p.StartByte-p.WindowStart, p.EndByte-p.WindowStart) {
			return ErrInvalid
		}
		switch p.Source.Kind {
		case "terminal":
			if p.Source.PaneID == "" || p.Source.Scope == "" {
				return ErrInvalid
			}
		case "phoneScreen":
			if p.Source != (api.ReviewSource{Kind: "phoneScreen"}) {
				return ErrInvalid
			}
		case "item":
			if p.Source.Provider == "" || p.Source.Thread == "" || p.Source.Item == "" || p.Source.Turn == "" || p.Source.ItemKind == "" {
				return ErrInvalid
			}
		case "diff":
			if p.Source.Worktree == "" || p.Source.OldPath == "" && p.Source.NewPath == "" {
				return ErrInvalid
			}
		case "checkout":
			if !filepath.IsAbs(p.Source.Worktree) || !(api.ReviewCheckout{Section: p.Source.Scope}).Valid() {
				return ErrInvalid
			}
		case "aside":
			if p.Source.AsideID == "" || p.Source.ExchangeID == "" {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
		size += p.EndByte - p.StartByte
		if size > api.ReviewTextLimit {
			return ErrOversize
		}
	}
	return nil
}
