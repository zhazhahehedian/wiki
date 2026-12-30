package agentmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/zenith-wang/it-wiki/backend/internal/playground"
)

const maxCalls = 4

var ErrToolLimit = errors.New("agent tool budget exceeded")

type Function struct {
	Name        string
	Description string
	Schema      json.RawMessage
}
type Executor func(context.Context, string, json.RawMessage) (string, error)

type toolCall struct {
	id, name string
	args     json.RawMessage
}

type object = map[string]any

func requestFor(model string, messages []playground.Message, limit int, functions []Function, anthropic bool) (object, []any) {
	body := object{"model": model, "stream": false}
	defs := make([]object, 0, len(functions))
	for _, fn := range functions {
		if anthropic {
			defs = append(defs, object{"name": fn.Name, "description": fn.Description, "input_schema": fn.Schema})
		} else {
			defs = append(defs, object{"type": "function", "function": object{"name": fn.Name, "description": fn.Description, "parameters": fn.Schema}})
		}
	}
	body["tools"] = defs
	if anthropic {
		body["max_tokens"] = limit
		body["system"] = messages[0].Content
		messages = messages[1:]
	} else {
		body["max_completion_tokens"] = limit
	}
	turns := make([]any, 0, len(messages))
	for _, msg := range messages {
		turns = append(turns, msg)
	}
	return body, turns
}

// Preserve the provider's assistant message, including tool IDs, in the
// current request only. Only plain text turns enter long-lived memory.
func parseStep(raw []byte, anthropic bool) (object, []toolCall, string, error) {
	var calls []toolCall
	if anthropic {
		var a struct {
			Stop    string `json:"stop_reason"`
			Content []struct {
				Type, Text, ID, Name string
				Input                json.RawMessage
			}
		}
		if json.Unmarshal(raw, &a) != nil || (a.Stop != "end_turn" && a.Stop != "tool_use" && a.Stop != "stop_sequence") {
			return nil, nil, "", ErrUpstream
		}
		var answer strings.Builder
		var blocks []object
		for _, b := range a.Content {
			switch b.Type {
			case "text":
				answer.WriteString(b.Text)
				blocks = append(blocks, object{"type": "text", "text": b.Text})
			case "tool_use":
				calls = append(calls, toolCall{b.ID, b.Name, b.Input})
				blocks = append(blocks, object{"type": "tool_use", "id": b.ID, "name": b.Name, "input": b.Input})
			default:
				return nil, nil, "", ErrUpstream
			}
		}
		if (a.Stop == "tool_use") != (len(calls) > 0) {
			return nil, nil, "", ErrUpstream
		}
		return object{"role": "assistant", "content": blocks}, calls, answer.String(), nil
	}
	var o struct {
		Choices []struct {
			Stop    string `json:"finish_reason"`
			Message struct {
				Content string
				Calls   []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			}
		}
	}
	if json.Unmarshal(raw, &o) != nil || len(o.Choices) != 1 {
		return nil, nil, "", ErrUpstream
	}
	choice := o.Choices[0]
	if (choice.Stop != "stop" && choice.Stop != "tool_calls") || (choice.Stop == "tool_calls") != (len(choice.Message.Calls) > 0) {
		return nil, nil, "", ErrUpstream
	}
	for _, c := range choice.Message.Calls {
		if c.Type != "function" {
			return nil, nil, "", ErrUpstream
		}
		calls = append(calls, toolCall{c.ID, c.Function.Name, json.RawMessage(c.Function.Arguments)})
	}
	return object{"role": "assistant", "content": choice.Message.Content, "tool_calls": choice.Message.Calls}, calls, choice.Message.Content, nil
}

// All steps share a single deadline and model concurrency lease. Sequential
// execution lets a follow-up call depend on a preceding result.
func (s *Service) orchestrate(ctx context.Context, c playground.Connection, model string, messages []playground.Message, limit int, functions []Function, execute Executor) (string, error) {
	if execute == nil || len(functions) > 8 {
		return "", ErrInvalid
	}
	allowed := map[string]bool{}
	for _, fn := range functions {
		allowed[fn.Name] = true
	}
	anthropic := c.Protocol == playground.ProtocolAnthropic
	body, turns := requestFor(model, messages, limit, functions, anthropic)
	seen := map[string]bool{}
	for {
		body["messages"] = turns
		raw, err := json.Marshal(body)
		if err != nil {
			return "", ErrInvalid
		}
		reply, err := s.client.ToolCompletion(ctx, c, raw)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, playground.ErrTimeout) {
			return "", err
		}
		if err != nil {
			return "", ErrUpstream
		}
		assistant, calls, answer, err := parseStep(reply, anthropic)
		if err != nil {
			return "", err
		}
		if len(calls) == 0 {
			if strings.TrimSpace(answer) == "" || len(answer) > maxBytes {
				return "", ErrUpstream
			}
			return answer, nil
		}
		if len(seen)+len(calls) > maxCalls {
			return "", ErrToolLimit
		}
		for _, call := range calls {
			if len(call.id) == 0 || len(call.id) > 256 || seen[call.id] || !allowed[call.name] || len(call.args) > 16<<10 || !json.Valid(call.args) || bytes.TrimSpace(call.args)[0] != '{' {
				return "", ErrUpstream
			}
			seen[call.id] = true
		}
		turns = append(turns, assistant)
		var results []object
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			result, err := execute(ctx, call.name, call.args)
			if err != nil {
				return "", err
			}
			if anthropic {
				results = append(results, object{"type": "tool_result", "tool_use_id": call.id, "content": result})
			} else {
				turns = append(turns, object{"role": "tool", "tool_call_id": call.id, "content": result})
			}
		}
		if anthropic {
			turns = append(turns, object{"role": "user", "content": results})
		}
	}
}
