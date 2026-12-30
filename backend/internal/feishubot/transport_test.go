package feishubot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/net/websocket"
)

const groupEvent = `{"schema":"2.0","header":{"app_id":"cli_test","tenant_key":"tenant_a","event_type":"im.message.receive_v1"},
	"event":{"sender":{"tenant_key":"tenant_a","sender_type":"user","sender_id":{"open_id":"ou_owner"}},
	"message":{"chat_id":"oc_12","message_id":"om_99","message_type":"text","chat_type":"group",
	"content":"{\"text\":\"@_user_1  备件清单\"}","mentions":[{"key":"@_user_1","id":{"open_id":"ou_bot"}}]}}}`

func TestUserMessagesOnly(t *testing.T) {
	read := func(raw string) (Message, bool) { return receiveMessage([]byte(raw), "cli_test", "ou_bot") }
	m, ok := read(groupEvent)
	if !ok || m != (Message{MessageID: "om_99", ChatID: "oc_12", SenderID: "ou_owner", ChatType: "group", Text: "备件清单"}) {
		t.Fatal("group mention was not resolved")
	}
	for _, tc := range [][2]string{
		{"cli_test", "cli_other"}, {"ou_bot", "ou_another"}, {"ou_owner", "ou_bot"},
		{"im.message.receive_v1", "im.message.message_read_v1"}, {`"user"`, `"app"`},
		{"@_user_1  ", "@_user_11 "}, {"备件清单", " "}, {`"text"`, `"image"`}, {"group", "thread"},
	} {
		if _, ok := read(strings.Replace(groupEvent, tc[0], tc[1], 1)); ok {
			t.Errorf("accepted unsupported event variant %q", tc[1])
		}
	}
	private := strings.NewReplacer("group", "p2p", "@_user_1  ", "", "ou_bot", "ou_other").Replace(groupEvent)
	if m, ok := read(private); !ok || m.Text != "备件清单" || m.ChatType != "p2p" {
		t.Fatal("ignored a direct text message")
	}
	for _, raw := range []string{groupEvent, private} {
		for _, invalid := range []string{
			strings.Replace(raw, `"tenant_key":"tenant_a",`, "", 1),
			strings.Replace(raw, `"tenant_key":"tenant_a","sender_type"`, `"sender_type"`, 1),
			strings.Replace(raw, `"tenant_key":"tenant_a","sender_type"`, `"tenant_key":"tenant_b","sender_type"`, 1),
			strings.ReplaceAll(raw, "tenant_a", " "),
		} {
			if _, ok := read(invalid); ok {
				t.Error("accepted a cross-tenant or unidentified sender")
			}
		}
	}
}

func TestLocalFeishuSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	opened := make(chan *websocket.Conn, 1)
	release := make(chan struct{})
	mux := http.NewServeMux()
	const endpoint = "wss://open-ws.feishu.cn/ws?service_id=42&ticket=redacted"
	mux.HandleFunc("POST /callback/ws/endpoint", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		if json.NewDecoder(r.Body).Decode(&in) != nil || in["AppID"] != "cli_test" || in["AppSecret"] != "fixture" {
			t.Error("invalid endpoint request")
		}
		_, _ = io.WriteString(w, `{"code":0,"data":{"URL":"`+endpoint+`","ClientConfig":{"PingInterval":60}}}`)
	})
	mux.Handle("/socket", websocket.Handler(func(ws *websocket.Conn) { opened <- ws; <-release }))
	server := httptest.NewServer(mux)
	defer server.Close()
	defer close(release)
	tr := NewTransport()
	tr.origin = server.URL
	tr.dial = func(ctx context.Context, raw string) (*websocket.Conn, error) {
		if raw != endpoint {
			return nil, errTransport
		}
		return dialSocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/socket")
	}
	var accepted atomic.Int32
	accept := func(ctx context.Context, m Message) error {
		if _, ok := ctx.Deadline(); !ok || m.Text != "备件清单" {
			t.Error("missing submission timeout or invalid event")
		}
		switch accepted.Add(1) {
		case 1:
			return nil
		case 2:
			return errors.New("queue unavailable")
		default:
			<-ctx.Done()
			return ctx.Err()
		}
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- tr.Listen(ctx, "cli_test", "fixture", "ou_bot", func() { close(ready) }, accept) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal("connection failed", err)
	case <-ctx.Done():
		t.Fatal("no ready signal")
	}
	ws := <-opened
	_ = ws.SetDeadline(time.Now().Add(4 * time.Second))
	read := func() []byte {
		t.Helper()
		var raw []byte
		if err := binaryFrame.Receive(ws, &raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	send := func(data []byte) {
		t.Helper()
		if err := websocket.Message.Send(ws, data); err != nil {
			t.Fatal(err)
		}
	}
	// Wire fixture for SeqID=0, LogID=0, Service=42, Method=0, type=ping.
	if !bytes.Equal(read(), []byte("\x08\x00\x10\x00\x18\x2a\x20\x00\x2a\x0c\x0a\x04type\x12\x04ping")) {
		t.Fatal("incorrect bootstrap heartbeat")
	}
	pong := []byte("\x08\x00\x10\x00\x18\x2a\x20\x00\x2a\x0c\x0a\x04type\x12\x04pong")
	send(wireBytes(pong, 8, []byte(`{"PingInterval":120}`)))
	data := []byte("\x08\x01\x10\x02\x18\x2a\x20\x01\x2a\x0d\x0a\x04type\x12\x05event")
	data = wireHeader(data, "message_id", "frame_01")
	ack := func(want int) {
		t.Helper()
		raw := read()
		f, err := decodeFrame(raw)
		var out struct{ Code int }
		if err != nil || !bytes.HasPrefix(raw, data) || f.headers["biz_rt"] == "" ||
			json.Unmarshal(f.payload, &out) != nil || out.Code != want || bytes.Contains(raw, []byte("备件清单")) {
			t.Fatal("expected matching, payload-free acknowledgment", want)
		}
	}
	part := func(seq, body string) []byte {
		header := wireHeader(wireHeader(bytes.Clone(data), "sum", "2"), "seq", seq)
		return wireBytes(header, 8, []byte(body))
	}
	send(part("1", groupEvent[10:]))
	send(part("1", groupEvent[10:]))
	send(part("0", groupEvent[:10]))
	ack(200)
	send(wireBytes(bytes.Clone(data), 8, []byte(groupEvent)))
	ack(500)
	send(wireBytes(bytes.Clone(data), 8, []byte(strings.ReplaceAll(groupEvent, "ou_bot", "ou_other"))))
	ack(200)
	if accepted.Load() != 2 {
		t.Fatal("ignored message was submitted")
	}
	send(wireBytes(bytes.Clone(data), 8, []byte(groupEvent)))
	for accepted.Load() != 3 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if accepted.Load() != 3 {
		t.Fatal("missing final submission")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener failed to drain on cancellation")
	}
}

func TestSocketConversationOrderAndBackpressure(t *testing.T) {
	for _, failFirst := range []bool{false, true} {
		name := "in order"
		if failFirst {
			name = "retry after failed head"
		}
		t.Run(name, func(t *testing.T) {
			opened := make(chan *websocket.Conn, 1)
			release := make(chan struct{})
			server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) { opened <- ws; <-release }))
			defer server.Close()
			defer close(release)
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			client, err := dialSocket(ctx, "ws"+strings.TrimPrefix(server.URL, "http"))
			if err != nil {
				t.Fatal(err)
			}
			ws := <-opened
			_ = ws.SetDeadline(time.Now().Add(4 * time.Second))
			calls := make(chan string, 12)
			gate := make(chan struct{})
			accept := func(ctx context.Context, m Message) error {
				calls <- m.MessageID
				if m.MessageID == "om_1" {
					select {
					case <-gate:
						if failFirst {
							return errors.New("queue unavailable")
						}
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			}
			done := make(chan error, 1)
			go func() {
				done <- serveSocket(ctx, client, 42, 50*time.Millisecond, "cli_test", "ou_bot", nil, accept)
			}()
			read := func() frame {
				t.Helper()
				var raw []byte
				if err := binaryFrame.Receive(ws, &raw); err != nil {
					t.Fatal(err)
				}
				f, err := decodeFrame(raw)
				if err != nil {
					t.Fatal(err)
				}
				return f
			}
			send := func(id, sender string) {
				t.Helper()
				raw := []byte("\x08\x01\x10\x02\x18\x2a\x20\x01\x2a\x0d\x0a\x04type\x12\x05event")
				event := strings.NewReplacer("om_99", id, "ou_owner", sender).Replace(groupEvent)
				if err := websocket.Message.Send(ws, wireBytes(wireHeader(raw, "message_id", id), 8, []byte(event))); err != nil {
					t.Fatal(err)
				}
			}
			ack := func(id string, code int) {
				t.Helper()
				f := read()
				for f.headers["type"] == "ping" {
					f = read()
				}
				var response struct{ Code int }
				if json.Unmarshal(f.payload, &response) != nil || response.Code != code || f.headers["message_id"] != id {
					t.Fatalf("got ACK %s/%d, want %s/%d", f.headers["message_id"], response.Code, id, code)
				}
			}
			if read().headers["type"] != "ping" {
				t.Fatal("missing initial ping")
			}
			send("om_1", "ou_owner")
			select {
			case <-calls:
			case <-ctx.Done():
				t.Fatal("first submission never started")
			}
			send("om_2", "ou_owner")
			send("om_other", "ou_other")
			ack("om_other", 200)
			if len(calls) == 0 || <-calls != "om_other" {
				t.Fatal("another event in the blocked conversation overtook the first")
			}
			waiting := []string{"om_3", "om_4", "om_5", "om_6", "om_7", "om_8"}
			for _, id := range waiting {
				send(id, "ou_owner")
			}
			send("om_overflow", "ou_owner")
			ack("om_overflow", 500)
			if read().headers["type"] != "ping" || len(calls) != 0 {
				t.Fatal("blocked submission stalled heartbeat or let another submission through")
			}
			close(gate)
			code := 200
			if failFirst {
				code = 500
			}
			ack("om_1", code)
			for _, id := range append([]string{"om_2"}, waiting...) {
				ack(id, code)
				if !failFirst && (len(calls) == 0 || <-calls != id) {
					t.Fatal("conversation submitted out of order", id)
				}
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || len(calls) != 0 {
					t.Fatal("unexpected listener exit or extra submissions", err, len(calls))
				}
			case <-time.After(time.Second):
				t.Fatal("listener did not stop")
			}
		})
	}
}

func TestExpiredSubmissionDoesNotReachStore(t *testing.T) {
	accept := func(context.Context, Message) error {
		t.Error("expired event reached storage")
		return nil
	}
	if submitCode(t.Context(), time.Now().Add(-3*time.Second), accept, Message{}) != 500 {
		t.Fatal("expired event needs a retryable ACK")
	}
}

func TestTransportVerifyReplyAndSecretRotation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /open-apis/auth/v3/tenant_access_token/internal":
			calls.Add(1)
			var in map[string]string
			if json.NewDecoder(r.Body).Decode(&in) != nil || in["app_id"] != "cli_test" || in["app_secret"] != "good" {
				_, _ = io.WriteString(w, `{"code":42,"msg":"provider error with secret"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"tenant_access_token":"local","expire":7200}`)
		case "GET /open-apis/bot/v3/info":
			if r.Header.Get("Authorization") != "Bearer local" {
				t.Error("missing bearer")
			}
			_, _ = io.WriteString(w, `{"code":0,"bot":{"open_id":"ou_bot","activate_status":2}}`)
		case "POST /open-apis/im/v1/messages/om_test/reply":
			var req map[string]string
			if r.Header.Get("Authorization") != "Bearer local" || json.NewDecoder(r.Body).Decode(&req) != nil ||
				req["uuid"] == "" || req["msg_type"] != "text" || req["content"] != `{"text":"测试"}` {
				t.Error("missing reply metadata")
			}
			_, _ = io.WriteString(w, `{"code":0}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	tr := NewTransport()
	tr.origin = server.URL
	if id, err := tr.Verify(t.Context(), "cli_test", "good"); err != nil || id != "ou_bot" {
		t.Fatal("verify", err)
	}
	if err := tr.Reply(t.Context(), "cli_test", "good", "om_test", "测试"); err != nil || calls.Load() != 1 {
		t.Fatal("cached reply", err)
	}
	if err := tr.Reply(t.Context(), "cli_test", "rotated", "om_test", "测试"); !errors.Is(err, errTransport) || calls.Load() != 2 {
		t.Fatal("credential change reused a token or exposed an upstream error")
	}
	if err := tr.Reply(t.Context(), "cli_test", "good", "../foo", "测试"); !errors.Is(err, errTransport) {
		t.Fatal("accepted unsafe message ID")
	}
	body := replyBody("app", "msg", `<at user_id="all">everyone</at>`+strings.Repeat("车间\n", 40000))
	encoded, _ := json.Marshal(body)
	if len(encoded) > 150000 || strings.Contains(body["content"], "<at") || !utf8.ValidString(body["content"]) || !strings.Contains(body["content"], "已截断") {
		t.Fatal("oversized or unsafe text response")
	}
}

func TestTransportRejectsInvalidBootstrapAndRedactsErrors(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch attempts.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `{"code":0,"data":{"URL":"wss://open-ws.feishu.cn.invalid/path?ticket=secret"}}`)
		case 2:
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		case 3:
			_, _ = io.WriteString(w, `{"code":0,"data":{"URL":"wss://open-ws.feishu.cn/path?ticket=secret"}}`)
		default:
			t.Error("followed redirect")
		}
	}))
	defer server.Close()
	tr := NewTransport()
	tr.origin = server.URL
	var dials int
	tr.dial = func(context.Context, string) (*websocket.Conn, error) {
		dials++
		return nil, errors.New("sensitive signed URL")
	}
	for range 3 {
		if err := tr.Listen(t.Context(), "cli_test", "secret", "ou_bot", nil, func(context.Context, Message) error { return nil }); err != errTransport {
			t.Fatal("unsafe connection or unredacted error")
		}
	}
	if dials != 1 {
		t.Fatal("untrusted endpoint reached dialer")
	}
}

func TestRejectMalformedFrames(t *testing.T) {
	for _, raw := range [][]byte{nil, {8, 1}, {8, 1, 16, 0, 24, 0, 32, 1, 66, 5, 0}} {
		if _, err := decodeFrame(raw); err == nil {
			t.Fatal("accepted malformed frame")
		}
	}
	all := make(fragments)
	for _, h := range []map[string]string{
		{"sum": "2", "seq": "0"},
		{"sum": "3", "seq": "-1", "message_id": "id"},
		{"sum": "3", "seq": "3", "message_id": "id"},
		{"sum": "999999", "seq": "3", "message_id": "id"},
	} {
		if _, err := all.combine(frame{headers: h, payload: []byte("part")}); err == nil {
			t.Fatal("accepted malformed fragment")
		}
	}
}
