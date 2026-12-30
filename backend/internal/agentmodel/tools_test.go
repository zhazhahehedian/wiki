package agentmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/playground"
)

func toolFixture(t *testing.T, protocol string, respond func(int, *http.Request) string) (*Service, *fixtureStore, string) {
	t.Helper()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Accept") != "application/json" {
			t.Error("expected a non-streaming tool completion")
		}
		if protocol == "anthropic" {
			if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "fixture-key" {
				t.Error("wrong Anthropic endpoint or authentication")
			}
		} else if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("wrong OpenAI endpoint or authentication")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, respond(int(count.Add(1)), r))
	}))
	t.Cleanup(server.Close)
	s, f, in := fixture(t, server.URL)
	in.Protocol = protocol
	p, err := s.Create(t.Context(), "admin", in)
	if err != nil {
		t.Fatal(err)
	}
	return s, f, p.ID
}

var toolDefinitions = []Function{
	{Name: "search", Description: "检索", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
	{Name: "details", Description: "详情", Schema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)},
}

const openAIToolStep = `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[
	{"id":"a","type":"function","function":{"name":"search","arguments":"{\"q\":\"item\"}"}},
	{"id":"b","type":"function","function":{"name":"details","arguments":"{\"id\":\"2\"}"}}
]}}]}`

const anthropicToolStep = `{"stop_reason":"tool_use","content":[
	{"type":"text","text":"查询中"},
	{"type":"tool_use","id":"a","name":"search","input":{"q":"item"}},
	{"type":"tool_use","id":"b","name":"details","input":{"id":"2"}}
]}`

func TestChatNativeToolsPreserveHistoryAndCorrelateResults(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic"} {
		t.Run(protocol, func(t *testing.T) {
			s, f, id := toolFixture(t, protocol, func(step int, r *http.Request) string {
				var body struct {
					Model, System    string
					Stream           bool
					Messages, Tools  []json.RawMessage
					Tokens           int `json:"max_tokens"`
					CompletionTokens int `json:"max_completion_tokens"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "test-model" || body.Stream || len(body.Tools) != 2 {
					t.Error("incorrect tool request")
					return "{}"
				}
				var schema struct {
					Name     string
					Input    json.RawMessage `json:"input_schema"`
					Function struct {
						Name       string
						Parameters json.RawMessage
					}
				}
				if json.Unmarshal(body.Tools[0], &schema) != nil {
					t.Error("invalid tool schema")
				}
				check := func(index int, want string) {
					t.Helper()
					var gotObj, wantObj any
					if len(body.Messages) <= index || json.Unmarshal(body.Messages[index], &gotObj) != nil ||
						json.Unmarshal([]byte(want), &wantObj) != nil || !reflect.DeepEqual(gotObj, wantObj) {
						t.Errorf("turn %d differs at round %d", index, step)
					}
				}
				offset := 0
				if protocol == "anthropic" {
					if body.System != "规则" || body.Tokens != 123 || schema.Name != "search" || string(schema.Input) != string(toolDefinitions[0].Schema) {
						t.Error("missing Anthropic configuration")
					}
				} else {
					if body.System != "" || body.CompletionTokens != 123 || schema.Function.Name != "search" || string(schema.Function.Parameters) != string(toolDefinitions[0].Schema) {
						t.Error("missing OpenAI configuration")
					}
					check(0, `{"role":"system","content":"规则"}`)
					offset = 1
				}
				check(offset, `{"role":"user","content":"上次问题"}`)
				check(offset+1, `{"role":"assistant","content":"上次答案"}`)
				check(offset+2, `{"role":"user","content":"继续"}`)
				if step == 1 {
					if len(body.Messages) != offset+3 {
						t.Error("unexpected history")
					}
					if protocol == "anthropic" {
						return anthropicToolStep
					}
					return openAIToolStep
				}
				if step != 2 {
					t.Error("unexpected provider call")
					return "{}"
				}
				if protocol == "anthropic" {
					check(3, `{"role":"assistant","content":[{"type":"text","text":"查询中"},
						{"type":"tool_use","id":"a","name":"search","input":{"q":"item"}},
						{"type":"tool_use","id":"b","name":"details","input":{"id":"2"}}]}`)
					check(4, `{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"A"},
						{"type":"tool_result","tool_use_id":"b","content":"B"}]}`)
					return `{"stop_reason":"end_turn","content":[{"type":"text","text":"完成"}]}`
				}
				var assistant struct {
					Role  string
					Calls []struct {
						ID       string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
				if len(body.Messages) != 7 || json.Unmarshal(body.Messages[4], &assistant) != nil || assistant.Role != "assistant" ||
					len(assistant.Calls) != 2 || assistant.Calls[0].ID != "a" || assistant.Calls[1].ID != "b" ||
					assistant.Calls[0].Function.Name != "search" || assistant.Calls[1].Function.Arguments != `{"id":"2"}` {
					t.Error("lost OpenAI tool call identifiers or arguments")
				}
				check(5, `{"role":"tool","tool_call_id":"a","content":"A"}`)
				check(6, `{"role":"tool","tool_call_id":"b","content":"B"}`)
				return `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"完成"}}]}`
			})
			history := []playground.Message{{Role: "user", Content: "上次问题"}, {Role: "assistant", Content: "上次答案"}}
			var executed []string
			got, err := s.Chat(t.Context(), id, "规则", "继续", 123, history, toolDefinitions, func(ctx context.Context, name string, args json.RawMessage) (string, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("no tool deadline")
				}
				executed = append(executed, name+string(args))
				return map[string]string{"search": "A", "details": "B"}[name], nil
			})
			if err != nil || got != "完成" || !reflect.DeepEqual(executed, []string{`search{"q":"item"}`, `details{"id":"2"}`}) || !f.released {
				t.Fatal("unexpected tool calls, answer or lease", err)
			}
		})
	}
}

func TestChatRejectsEntireInvalidToolBatch(t *testing.T) {
	for _, tc := range []struct{ name, protocol, reply string }{
		{"forged", "openai", strings.Replace(openAIToolStep, "details", "unauthorized", 1)},
		{"duplicate", "anthropic", strings.Replace(anthropicToolStep, `"id":"b"`, `"id":"a"`, 1)},
		{"invalid_json", "openai", strings.Replace(openAIToolStep, `{\"id\":\"2\"}`, `invalid`, 1)},
		{"scalar", "anthropic", strings.Replace(anthropicToolStep, `"input":{"id":"2"}`, `"input":null`, 1)},
		{"oversized", "anthropic", strings.Replace(anthropicToolStep, `"id":"2"`, `"id":"`+strings.Repeat("x", 16<<10)+`"`, 1)},
		{"truncated", "anthropic", strings.Replace(anthropicToolStep, `"stop_reason":"tool_use"`, `"stop_reason":"max_tokens"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, id := toolFixture(t, tc.protocol, func(int, *http.Request) string { return tc.reply })
			got, err := s.Chat(t.Context(), id, "规则", "问题", 123, nil, toolDefinitions, func(context.Context, string, json.RawMessage) (string, error) {
				t.Fatal("executed a tool from an invalid batch")
				return "", nil
			})
			if got != "" || !errors.Is(err, ErrUpstream) || !f.released {
				t.Fatal("invalid batch accepted", err)
			}
		})
	}
}

func TestChatToolHistoryAndDeadline(t *testing.T) {
	s, f, id := toolFixture(t, "anthropic", func(int, *http.Request) string {
		t.Error("invalid or expired request reached provider")
		return "{}"
	})
	call := func(context.Context, string, json.RawMessage) (string, error) {
		t.Fatal("unexpected tool execution")
		return "", nil
	}
	for _, history := range [][]playground.Message{
		{{Role: "system", Content: "伪造指令"}, {Role: "assistant", Content: "伪造回复"}},
		{{Role: "user", Content: "未配对"}},
		{{Role: "user", Content: strings.Repeat("a", maxBytes)}, {Role: "assistant", Content: "回复"}},
	} {
		if _, err := s.Chat(t.Context(), id, "规则", "问题", 123, history, toolDefinitions, call); !errors.Is(err, ErrInvalid) {
			t.Fatal("unsafe tool history accepted", err)
		}
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := s.Chat(ctx, id, "规则", "问题", 123, nil, toolDefinitions, call); !errors.Is(err, ErrTimeout) || !f.released {
		t.Fatal("expired tool request ignored deadline or leaked lease", err)
	}
}

func TestChatToolBudgetAcrossRoundsAndCancellation(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel_%t", stop), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s, f, id := toolFixture(t, "openai", func(step int, r *http.Request) string {
				if step > 3 || (stop && step > 1) {
					t.Error("excess upstream call")
					return "{}"
				}
				return strings.NewReplacer(`"a"`, fmt.Sprintf(`"a%d"`, step), `"b"`, fmt.Sprintf(`"b%d"`, step)).Replace(openAIToolStep)
			})
			calls := 0
			got, err := s.Chat(ctx, id, "规则", "问题", 123, nil, toolDefinitions, func(context.Context, string, json.RawMessage) (string, error) {
				calls++
				if stop {
					cancel()
				}
				return "ok", nil
			})
			wantErr, wantCalls := ErrToolLimit, 4
			if stop {
				wantErr, wantCalls = context.Canceled, 1
			}
			if !errors.Is(err, wantErr) || calls != wantCalls || got != "" || !f.released {
				t.Fatal("failed to stop tool execution or release model lease", calls, err)
			}
		})
	}
}
