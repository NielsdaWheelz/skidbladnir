package fleetclient

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

const threadReferencesPath = "/v1/review-thread-references"

type ThreadReferences struct {
	Threads                   []api.ReviewThreadRef `json:"threads"`
	UnavailableEnvironmentIDs []string              `json:"unavailableEnvironmentIds,omitempty"`
}

func ValidThreadReference(ref api.ReviewThreadRef) bool {
	return api.ValidConversationID(ref.EnvironmentID) && api.ValidConversationID(ref.ThreadID) &&
		strings.TrimSpace(ref.Title) != "" && utf8.ValidString(ref.Title) && utf8.RuneCountInString(ref.Title) <= 512 &&
		!strings.ContainsFunc(ref.Title, displaytext.IsControl)
}

func (client *Client) ReviewThreadReferences(ctx context.Context, target api.ReviewTarget, epoch, query string) (ThreadReferences, error) {
	var out ThreadReferences
	if len(query) > 256 || !utf8.ValidString(query) || strings.ContainsFunc(query, displaytext.IsControl) {
		return out, Failed("invalid_input", "not_sent").Error
	}
	request := struct {
		Target api.ReviewTarget `json:"target"`
		Epoch  string           `json:"epoch"`
		Query  string           `json:"query"`
	}{target, epoch, query}
	err := client.Review(ctx, target.Session.Machine, http.MethodPost, threadReferencesPath, request, &out)
	if err != nil {
		return out, err
	}
	for _, ref := range out.Threads {
		if !ValidThreadReference(ref) {
			return ThreadReferences{}, Failed("protocol_error", "not_sent").Error
		}
	}
	return out, nil
}

// ThreadReferenceLink is the token that pairs with an attached thread record.
func ThreadReferenceLink(ref api.ReviewThreadReference) string {
	label := strings.Join(strings.Fields(strings.NewReplacer("[", " ", "]", " ", "\\", " ").Replace(ref.Title)), " ")
	if label == "" {
		label = "thread"
	}
	return "[" + label + "](skid-context://v1/thread/" + ref.ContextID + ")"
}

func commandLineThreadReferences(action string, refs []api.ReviewThreadRef) ([]api.ReviewThreadReference, error) {
	records := make([]api.ReviewThreadReference, 0, len(refs))
	seen := make(map[[2]string]bool, len(refs))
	for _, ref := range refs {
		key := [2]string{ref.EnvironmentID, ref.ThreadID}
		if !ValidThreadReference(ref) || seen[key] {
			return nil, Failed("invalid_input", "not_sent").Error
		}
		seen[key] = true
		// Bind links to the action and reference so the same command can be observed after reply loss.
		sum := sha256.Sum256([]byte(action + "\x00" + ref.EnvironmentID + "\x00" + ref.ThreadID))
		sum[6] = sum[6]&0x0f | 0x80
		sum[8] = sum[8]&0x3f | 0x80
		id := fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
		records = append(records, ref.WithContext(id))
	}
	return records, nil
}
