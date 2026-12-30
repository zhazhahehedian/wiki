package feishubot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/websocket"
)

const feishuOrigin = "https://open.feishu.cn"

var (
	errTransport     = errors.New("feishu bot transport failed")
	messageIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	mentionTag       = regexp.MustCompile(`(?i)<(/?at\b)`)
)

// Message contains only the fields needed for delivery and deduplication.
type Message struct {
	MessageID, ChatID, SenderID, Text, ChatType string
}

type tenantToken struct {
	value string
	key   [32]byte
	until time.Time
}

type Transport struct {
	origin string
	http   *http.Client
	dial   func(context.Context, string) (*websocket.Conn, error)
	mu     sync.Mutex
	tokens map[string]tenantToken
}

func NewTransport() *Transport {
	return &Transport{
		origin: feishuOrigin,
		dial:   dialSocket,
		http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		tokens: make(map[string]tenantToken),
	}
}

type platformResponse struct {
	Code   *int   `json:"code"`
	Token  string `json:"tenant_access_token"`
	Expire int    `json:"expire"`
	Bot    struct {
		OpenID string `json:"open_id"`
		Status int    `json:"activate_status"`
	} `json:"bot"`
	Data struct {
		URL          string
		ClientConfig clientConfig
	} `json:"data"`
}

// Do not expose a provider body, a signed URL, or a network error to callers.
func (t *Transport) request(ctx context.Context, path, token string, body map[string]string) (platformResponse, error) {
	var out platformResponse
	method := http.MethodGet
	var payload io.Reader
	if body != nil {
		method = http.MethodPost
		raw, _ := json.Marshal(body)
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.origin+path, payload)
	if err != nil {
		return out, errTransport
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("locale", "zh")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errTransport
	}
	defer resp.Body.Close()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || resp.StatusCode != http.StatusOK ||
		json.Unmarshal(raw, &out) != nil || out.Code == nil || *out.Code != 0 {
		return platformResponse{}, errTransport
	}
	return out, nil
}

// A rotated App Secret cannot reuse a cached access token. Verify always
// performs a fresh check, even for a previously successful configuration.
func (t *Transport) token(ctx context.Context, appID, secret string, fresh bool) (string, error) {
	if appID == "" || secret == "" {
		return "", errTransport
	}
	key := sha256.Sum256([]byte(secret))
	t.mu.Lock()
	cached := t.tokens[appID]
	t.mu.Unlock()
	now := time.Now()
	if !fresh && cached.key == key && now.Before(cached.until) {
		return cached.value, nil
	}
	out, err := t.request(ctx, "/open-apis/auth/v3/tenant_access_token/internal", "",
		map[string]string{"app_id": appID, "app_secret": secret})
	if err != nil {
		return "", err
	}
	if out.Token == "" || out.Expire <= 0 {
		return "", errTransport
	}
	t.mu.Lock()
	for id, tok := range t.tokens {
		if !now.Before(tok.until) {
			delete(t.tokens, id)
		}
	}
	t.tokens[appID] = tenantToken{out.Token, key, now.Add(time.Duration(min(out.Expire, 7200))*time.Second - 5*time.Minute)}
	t.mu.Unlock()
	return out.Token, nil
}

func (t *Transport) Verify(ctx context.Context, appID, secret string) (string, error) {
	token, err := t.token(ctx, appID, secret, true)
	if err != nil {
		return "", err
	}
	out, err := t.request(ctx, "/open-apis/bot/v3/info", token, nil)
	if err != nil {
		return "", err
	}
	// Newly created apps may need a connection to save event subscriptions
	// before publication. Reject disabled apps and missing bot identities.
	switch out.Bot.Status {
	case 0, 2, 3, 4:
		if strings.HasPrefix(out.Bot.OpenID, "ou_") && len(out.Bot.OpenID) > 3 {
			return out.Bot.OpenID, nil
		}
	}
	return "", errTransport
}

func replyBody(appID, messageID, output string) map[string]string {
	// Feishu parses tags such as <at user_id="all"> even in text messages.
	// Never let model output mention other members or trigger bot cascades.
	output = mentionTag.ReplaceAllString(output, "＜$1")
	key := sha256.Sum256([]byte(appID + "\x00" + messageID))
	body := map[string]string{"msg_type": "text", "uuid": hex.EncodeToString(key[:16])}
	// Feishu's 150 KB text limit applies to the double-encoded request.
	for {
		content, _ := json.Marshal(map[string]string{"text": output})
		body["content"] = string(content)
		encoded, _ := json.Marshal(body)
		if len(encoded) <= 150000 {
			return body
		}
		n := len(output) * 145000 / len(encoded)
		for n > 0 && !utf8.RuneStart(output[n]) {
			n--
		}
		output = output[:n] + "\n…（回复过长，已截断）"
	}
}

func (t *Transport) Reply(ctx context.Context, appID, secret, messageID, output string) error {
	if !messageIDPattern.MatchString(messageID) || strings.TrimSpace(output) == "" {
		return errTransport
	}
	token, err := t.token(ctx, appID, secret, false)
	if err != nil {
		return err
	}
	_, err = t.request(ctx, "/open-apis/im/v1/messages/"+messageID+"/reply", token, replyBody(appID, messageID, output))
	if err != nil {
		t.mu.Lock()
		if t.tokens[appID].value == token {
			delete(t.tokens, appID)
		}
		t.mu.Unlock()
	}
	return err
}
