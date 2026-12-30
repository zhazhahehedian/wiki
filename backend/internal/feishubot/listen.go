package feishubot

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

type clientConfig struct{ PingInterval int }

func (c clientConfig) interval() time.Duration {
	if c.PingInterval < 1 || c.PingInterval > 600 {
		return 2 * time.Minute
	}
	return time.Duration(c.PingInterval) * time.Second
}

func dialSocket(ctx context.Context, endpoint string) (*websocket.Conn, error) {
	cfg, err := websocket.NewConfig(endpoint, feishuOrigin)
	if err != nil {
		return nil, errTransport
	}
	return cfg.DialContext(ctx)
}

func (t *Transport) Listen(ctx context.Context, appID, secret, openID string, ready func(), accept func(context.Context, Message) error) error {
	if appID == "" || secret == "" || openID == "" || accept == nil {
		return errTransport
	}
	out, err := t.request(ctx, "/callback/ws/endpoint", "", map[string]string{"AppID": appID, "AppSecret": secret})
	if err != nil {
		return err
	}
	u, err := url.Parse(out.Data.URL)
	if err != nil || u.Scheme != "wss" || u.User != nil || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".feishu.cn") ||
		(u.Port() != "" && u.Port() != "443") || u.Fragment != "" {
		return errTransport
	}
	var serviceID uint64
	if value := u.Query().Get("service_id"); value != "" {
		serviceID, err = strconv.ParseUint(value, 10, 31)
		if err != nil {
			return errTransport
		}
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ws, err := t.dial(dialCtx, out.Data.URL)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errTransport
	}
	return serveSocket(ctx, ws, serviceID, out.Data.ClientConfig.interval(), appID, openID, ready, accept)
}

var binaryFrame = websocket.Codec{Unmarshal: func(raw []byte, kind byte, v any) error {
	if kind != websocket.BinaryFrame {
		return errTransport
	}
	*v.(*[]byte) = raw
	return nil
}}

// A failed queue submission is retryable. Never expose its error or a
// recovered panic value in the upstream acknowledgment.
func submitCode(ctx context.Context, started time.Time, accept func(context.Context, Message) error, m Message) (code int) {
	defer func() {
		if recover() != nil {
			code = 500
		}
	}()
	// Waiting for an earlier event counts against this event's ACK deadline.
	submit, done := context.WithDeadline(ctx, started.Add(2*time.Second))
	defer done()
	if submit.Err() != nil || accept(submit, m) != nil || submit.Err() != nil {
		return 500
	}
	return 200
}

// The coordinator is the sole application-frame writer. A bounded set of
// short queue submissions keeps slow persistence from blocking heartbeats.
func serveSocket(parent context.Context, ws *websocket.Conn, serviceID uint64, interval time.Duration,
	appID, openID string, ready func(), accept func(context.Context, Message) error) error {
	ctx, cancel := context.WithCancel(parent)
	ws.MaxPayloadBytes = maxEventSize
	var wg sync.WaitGroup
	defer func() {
		cancel()
		_ = ws.SetDeadline(time.Now())
		_ = ws.Close()
		wg.Wait()
	}()
	incoming := make(chan []byte)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(incoming)
		for {
			var raw []byte
			if binaryFrame.Receive(ws, &raw) != nil {
				return
			}
			select {
			case incoming <- raw:
			case <-ctx.Done():
				return
			}
		}
	}()
	write := func(raw []byte) error {
		if ws.SetWriteDeadline(time.Now().Add(time.Second)) != nil || websocket.Message.Send(ws, raw) != nil {
			return errTransport
		}
		return ws.SetWriteDeadline(time.Time{})
	}
	ping := pingFrame(serviceID)
	if write(ping) != nil || ctx.Err() != nil {
		return errTransport
	}
	if ready != nil {
		ready()
	}
	heartbeat := time.NewTicker(interval)
	defer heartbeat.Stop()
	pongWait := time.NewTimer(2*interval + 5*time.Second)
	defer pongWait.Stop()
	pending := make(fragments)
	// One socket belongs to one binding. Match the store's conversation key
	// and start only the head of each queue, so a reset cannot be overtaken.
	type conversation struct{ chat, sender string }
	type delivery struct {
		frame   frame
		message Message
		started time.Time
	}
	type result struct {
		key  conversation
		code int
	}
	const maxPending = 8
	queues := make(map[conversation][]delivery)
	count := 0
	replies := make(chan result)
	start := func(key conversation, d delivery) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code := submitCode(ctx, d.started, accept, d.message)
			select {
			case replies <- result{key, code}:
			case <-ctx.Done():
			}
		}()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pongWait.C:
			return errTransport
		case <-heartbeat.C:
			if write(ping) != nil {
				return errTransport
			}
		case reply := <-replies:
			q := queues[reply.key]
			// If persistence failed, ask Feishu to retry the whole waiting
			// sequence instead of committing later messages out of order.
			n := 1
			if reply.code != 200 {
				n = len(q)
			}
			for _, d := range q[:n] {
				if write(d.frame.ack(reply.code, d.started)) != nil {
					return errTransport
				}
			}
			count -= n
			if n == len(q) {
				delete(queues, reply.key)
			} else {
				queues[reply.key] = q[n:]
				start(reply.key, q[n])
			}
		case raw, ok := <-incoming:
			if !ok {
				return errTransport
			}
			f, err := decodeFrame(raw)
			if err != nil {
				return err
			}
			if f.method == 0 && f.headers["type"] == "pong" {
				var c clientConfig
				if json.Unmarshal(f.payload, &c) == nil && c.PingInterval > 0 && c.interval() != interval {
					interval = c.interval()
					heartbeat.Reset(interval)
				}
				pongWait.Reset(2*interval + 5*time.Second)
				continue
			}
			if f.method != 1 || f.headers["type"] != "event" {
				continue
			}
			data, err := pending.combine(f)
			if err != nil {
				return err
			}
			if data == nil {
				continue
			}
			started := time.Now()
			message, ok := receiveMessage(data, appID, openID)
			if !ok {
				if write(f.ack(200, started)) != nil {
					return errTransport
				}
				continue
			}
			if count >= maxPending {
				if write(f.ack(500, started)) != nil {
					return errTransport
				}
				continue
			}
			f.payload = nil
			key := conversation{message.ChatID, message.SenderID}
			queues[key] = append(queues[key], delivery{f, message, started})
			count++
			if len(queues[key]) == 1 {
				start(key, queues[key][0])
			}
		}
	}
}

var mentionPattern = regexp.MustCompile(`@_user_[0-9]+`)

func receiveMessage(raw []byte, appID, openID string) (Message, bool) {
	type identity struct {
		OpenID string `json:"open_id"`
	}
	var e struct {
		Header struct {
			AppID     string `json:"app_id"`
			Type      string `json:"event_type"`
			TenantKey string `json:"tenant_key"`
		}
		Event struct {
			Sender struct {
				Type      string   `json:"sender_type"`
				ID        identity `json:"sender_id"`
				TenantKey string   `json:"tenant_key"`
			}
			Message struct {
				ID       string `json:"message_id"`
				ChatID   string `json:"chat_id"`
				ChatType string `json:"chat_type"`
				Type     string `json:"message_type"`
				Content  string
				Mentions []struct {
					Key string
					ID  identity
				}
			}
		}
	}
	if json.Unmarshal(raw, &e) != nil || e.Header.Type != "im.message.receive_v1" || e.Header.AppID != appID {
		return Message{}, false
	}
	s, m := e.Event.Sender, e.Event.Message
	// Feishu may deliver messages from external users to a bot enabled for
	// external chats. Require an identified sender in the event's tenant.
	if strings.TrimSpace(e.Header.TenantKey) == "" || s.TenantKey != e.Header.TenantKey {
		return Message{}, false
	}
	if s.Type != "user" || s.ID.OpenID == "" || s.ID.OpenID == openID || m.Type != "text" ||
		!messageIDPattern.MatchString(m.ID) || m.ChatID == "" || (m.ChatType != "p2p" && m.ChatType != "group") {
		return Message{}, false
	}
	var content struct{ Text string }
	if json.Unmarshal([]byte(m.Content), &content) != nil {
		return Message{}, false
	}
	// A literal @_user_1 in a group is insufficient. The mention key must
	// map to this app's bot in Feishu's structured event.
	self := make(map[string]bool)
	for _, mention := range m.Mentions {
		if mention.ID.OpenID == openID {
			self[mention.Key] = true
		}
	}
	addressed := m.ChatType == "p2p"
	text := mentionPattern.ReplaceAllStringFunc(content.Text, func(key string) string {
		if self[key] {
			addressed = true
			return ""
		}
		return key
	})
	text = strings.TrimSpace(text)
	if !addressed || text == "" {
		return Message{}, false
	}
	return Message{MessageID: m.ID, ChatID: m.ChatID, ChatType: m.ChatType, SenderID: s.ID.OpenID, Text: text}, true
}
