package api

import (
	"bytes"
	"encoding/json"
	"strings"
)

// ReviewMCPApp identifies one immutable native tool result on its original app thread.
type ReviewMCPApp struct {
	ID     string `json:"id"`
	Thread string `json:"thread"`
	Title  string `json:"title"`
}

type MCPAppRequest struct {
	Method string                     `json:"method"`
	Params map[string]json.RawMessage `json:"params"`
}

func (q MCPAppRequest) Valid() bool {
	if q.Params == nil {
		return false
	}
	text := func(key string) bool {
		var value string
		return json.Unmarshal(q.Params[key], &value) == nil && len(value) <= 4096 && strings.TrimSpace(value) != "" && !strings.ContainsRune(value, 0)
	}
	switch q.Method {
	case "open", "app/authorize":
		return len(q.Params) == 0
	case "document":
		var offset int
		raw := q.Params["offset"]
		return len(q.Params) == 1 && len(raw) != 0 && raw[0] != 'n' && json.Unmarshal(raw, &offset) == nil && offset >= 0 && offset < 5<<20
	case "ui/message":
		var message, id string
		return len(q.Params) == 2 && json.Unmarshal(q.Params["text"], &message) == nil &&
			TrimPromptText(message) != "" && ValidPromptText(message) &&
			json.Unmarshal(q.Params["actionId"], &id) == nil && ValidUUID(id)
	case "ui/update-model-context":
		for key, raw := range q.Params {
			switch key {
			case "content":
				var content []struct {
					Type string
					Text *string
				}
				if json.Unmarshal(raw, &content) != nil || content == nil {
					return false
				}
				for _, block := range content {
					if block.Type != "text" || block.Text == nil {
						return false
					}
				}
			case "structuredContent":
				if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
					return false
				}
			default:
				return false
			}
		}
		return true
	case "resources/read":
		return len(q.Params) == 1 && text("uri")
	case "tools/info":
		return len(q.Params) == 1 && text("name")
	case "tools/call":
		return len(q.Params) == 2 && text("name") && bytes.HasPrefix(bytes.TrimSpace(q.Params["arguments"]), []byte("{"))
	}
	return false
}
