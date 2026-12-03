package fleetclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ReviewFigure reads a single representation of an immutable transcript figure.
func (client *Client) ReviewFigure(ctx context.Context, ref Reference, conversation api.ReviewConversation, epoch string, detail api.ReviewItemDetail, figure api.ReviewFigure, source bool) ([]byte, string, bool, error) {
	selection := api.ReviewFigureSelection{Kind: figure.Kind, Ordinal: figure.Ordinal}
	if source {
		selection.View = "source"
	}
	var contents bytes.Buffer
	var first *api.ReviewFigurePage
	for {
		selection.Offset = contents.Len()
		request := api.ReviewPageRequest{
			Target: api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID},
			Kind:   "conversation", Conversation: &conversation, Epoch: epoch, Detail: &detail, Figure: &selection,
		}
		var page api.ReviewPage
		if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", request, &page); err != nil {
			return nil, "", false, err
		}
		if page.Session != ref.SessionRef() || page.Conversation == nil || *page.Conversation != conversation ||
			page.Epoch != epoch || len(page.Blocks) != 1 || page.Blocks[0].Detail == nil || *page.Blocks[0].Detail != detail {
			return nil, "", false, errors.New("selected item changed")
		}
		chunk := page.Blocks[0].Figure
		if chunk == nil || !chunk.Matches(selection) {
			return nil, "", false, errors.New("selected figure changed")
		}
		switch chunk.Status {
		case "invalid", "limited", "unavailable":
			return nil, "", false, fmt.Errorf("%s %s · %s", figure.Kind, chunk.Status, chunk.Reason)
		case "rendered":
		default:
			return nil, "", false, errors.New("unknown figure status")
		}
		if first != nil && (chunk.Length != first.Length || chunk.SHA256 != first.SHA256 || chunk.MIMEType != first.MIMEType) {
			return nil, "", false, errors.New("selected figure changed")
		}
		if first == nil {
			first = chunk
		}
		data, err := base64.StdEncoding.Strict().DecodeString(chunk.Data)
		if err != nil || len(data) != min(api.ReviewPageSize, chunk.Length-selection.Offset) {
			return nil, "", false, errors.New("incomplete figure")
		}
		contents.Write(data)
		if contents.Len() == chunk.Length {
			sum := sha256.Sum256(contents.Bytes())
			if hex.EncodeToString(sum[:]) != chunk.SHA256 || source && !utf8.Valid(contents.Bytes()) {
				return nil, "", false, errors.New("selected figure bytes changed")
			}
			return contents.Bytes(), chunk.MIMEType, chunk.Superseded, nil
		}
	}
}
