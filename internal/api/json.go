package api

import (
	"bytes"
	"encoding/json"
)

// RequestBodyLimit bounds the encoded JSON sent to a gateway.
const RequestBodyLimit = 64 << 10

// EncodeJSON encodes a gateway document without a trailing newline. The wire
// carries JSON directly, so literal markup occupies its actual UTF-8 size.
func EncodeJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}
