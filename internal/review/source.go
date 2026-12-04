package review

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/charmbracelet/x/ansi"
)

// DiffPage windows the same bounded Git result across requests. The cursor
// contains an offset, never a copy of the patch or authority to select a repo.
func DiffPage(page api.ReviewPage, request api.ReviewPageRequest) (api.ReviewPage, error) {
	cursor := request.Cursor
	page, err := CodePage(page, request)
	if err != nil || request.CodeQuote != nil {
		return page, err
	}
	if cursor == "" {
		if data, _ := api.EncodeJSON(page); len(data)+1 <= api.ReviewResponseLimit {
			return page, nil
		}
	}
	request.Cursor = ""
	document, err := api.EncodeJSON(struct {
		Request api.ReviewPageRequest
		Blocks  []api.ReviewBlock
		Clipped bool
		File    *api.WorkspaceFilePreview `json:",omitempty"`
	}{request, page.Blocks, page.ClippedAfter, page.FilePreview})
	if err != nil {
		return api.ReviewPage{}, err
	}
	sum := sha256.Sum256(document)
	digest := hex.EncodeToString(sum[:])
	index, offset := 0, 0
	if cursor != "" {
		fields := strings.Split(cursor, ":")
		if len(fields) != 3 || !api.ValidSHA256(fields[0]) {
			return api.ReviewPage{}, ErrInvalid
		}
		var e1, e2 error
		index, e1 = strconv.Atoi(fields[1])
		offset, e2 = strconv.Atoi(fields[2])
		if e1 != nil || e2 != nil || index < 0 || offset < 0 {
			return api.ReviewPage{}, ErrInvalid
		}
		if fields[0] != digest {
			return api.ReviewPage{}, ErrStale
		}
		if index >= len(page.Blocks) {
			return api.ReviewPage{}, ErrInvalid
		}
		if offset > 0 {
			visible := page.Blocks[index].VisibleText
			if offset >= len(visible) {
				return api.ReviewPage{}, ErrInvalid
			}
			at := 0
			for at < offset {
				cluster, _ := ansi.FirstGraphemeCluster(visible[at:], ansi.GraphemeWidth)
				at += len(cluster)
			}
			if at != offset {
				return api.ReviewPage{}, ErrInvalid
			}
		}
	}
	blocks := page.Blocks
	page.Blocks = []api.ReviewBlock{}
	page.ClippedBefore = cursor != ""
	// Reserve a cursor long enough to encode any index and offset in this result.
	page.NewerCursor = digest + ":" + strconv.Itoa(len(blocks)) + ":" + strconv.Itoa(api.ReviewResponseLimit)
	metadata, _ := api.EncodeJSON(page)
	remaining := api.ReviewResponseLimit - len(metadata) - 1
	for index < len(blocks) {
		block := blocks[index]
		block.StartByte += offset
		block.VisibleText = block.VisibleText[offset:]
		data, _ := api.EncodeJSON(block)
		if len(data)+1 <= remaining {
			page.Blocks = append(page.Blocks, block)
			remaining -= len(data) + 1
			index++
			offset = 0
			continue
		}
		if len(page.Blocks) > 0 {
			break
		}
		// The response includes JSON escapes, which can cost more than the raw diff.
		blank := block
		blank.VisibleText = ""
		frame, _ := api.EncodeJSON(blank)
		budget := remaining - len(frame) - 1
		end := 0
		var stops []int
		for end < len(block.VisibleText) && end < budget {
			cluster, _ := ansi.FirstGraphemeCluster(block.VisibleText[end:], ansi.GraphemeWidth)
			end += len(cluster)
			if end <= budget {
				stops = append(stops, end)
			}
		}
		fit := sort.Search(len(stops), func(i int) bool {
			text, _ := api.EncodeJSON(block.VisibleText[:stops[i]])
			return len(text)-2 > budget
		})
		if fit == 0 {
			return api.ReviewPage{}, ErrOversize
		}
		offset += stops[fit-1]
		block.VisibleText = block.VisibleText[:stops[fit-1]]
		page.Blocks = append(page.Blocks, block)
		if offset == len(blocks[index].VisibleText) {
			index++
			offset = 0
		}
		break
	}
	page.NewerCursor = ""
	if index < len(blocks) {
		page.NewerCursor = digest + ":" + strconv.Itoa(index) + ":" + strconv.Itoa(offset)
	}
	return page, nil
}
