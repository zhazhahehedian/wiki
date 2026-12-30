package playground

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// ToolCompletion shares the bound-key and guarded HTTP transport used by
// streams. Tool-enabled turns need the complete set of call IDs and arguments.
func (s *Client) ToolCompletion(ctx context.Context, c Connection, body []byte) ([]byte, error) {
	if len(body) > 512<<10 || len(c.Models) != 1 {
		return nil, ErrInvalid
	}
	var model struct{ Model string }
	if json.Unmarshal(body, &model) != nil || model.Model != c.Models[0] {
		return nil, ErrInvalid
	}
	key, err := s.key(c)
	if err != nil {
		return nil, err
	}
	path := "/chat/completions"
	if c.Protocol == ProtocolAnthropic {
		path = "/v1/messages"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrInvalid
	}
	setModelAuthentication(req, c.Protocol, key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, streamError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, ErrUpstream
	}
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || !json.Valid(raw) {
		return nil, ErrUpstream
	}
	return raw, nil
}
