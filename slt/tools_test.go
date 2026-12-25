package slt_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

// The gateway does not run tools: it must carry the definitions to the model,
// the model's tool calls back to the client and the client's results to the
// model again.

const toolName = "get_weather"

func toolBody(model string, stream bool, messages ...any) map[string]any {
	question := map[string]any{"role": "user", "content": "What is the weather in Paris? Use the tool."}
	return map[string]any{
		"model":       model,
		"stream":      stream,
		"temperature": 0,
		"seed":        1,
		"max_tokens":  128,
		"messages":    append([]any{question}, messages...),
		"tools": []any{map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        toolName,
				"description": "Get the current weather for a city",
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"city": map[string]string{"type": "string"}},
					"required":   []string{"city"},
				},
			},
		}},
	}
}

func checkArguments(args string) error {
	var a struct {
		City string `json:"city"`
	}
	if err := json.Unmarshal([]byte(args), &a); err != nil || a.City == "" {
		return fmt.Errorf("arguments %q, want JSON with a city", args)
	}
	return nil
}

// assertToolCallStream reassembles a tool call from its deltas, as a client
// does: the name comes once and the arguments may arrive in fragments.
func assertToolCallStream(r *harness.StreamResult) error {
	if r.Status != 200 {
		return fmt.Errorf("status %d", r.Status)
	}
	if !r.Done() {
		return fmt.Errorf("stream did not end with [DONE]")
	}
	var id, name, finish string
	var args strings.Builder
	for _, e := range r.Events[:len(r.Events)-1] {
		var c struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(e.Data), &c); err != nil {
			return fmt.Errorf("bad event %q: %w", e.Data, err)
		}
		for _, ch := range c.Choices {
			if ch.FinishReason != "" {
				finish = ch.FinishReason
			}
			for _, tc := range ch.Delta.ToolCalls {
				if tc.Index != 0 {
					continue
				}
				id += tc.ID
				name += tc.Function.Name
				args.WriteString(tc.Function.Arguments)
			}
		}
	}
	if id == "" || name != toolName || finish != "tool_calls" {
		return fmt.Errorf("id %q, name %q, finish_reason %q", id, name, finish)
	}
	return checkArguments(args.String())
}

func TestToolCalling(t *testing.T) {
	// The turn after the client ran the tool. The result is padded so the
	// prompt token count shows whether it reached the model.
	history := []any{
		map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
			"id": "call_1", "type": "function",
			"function": map[string]string{"name": toolName, "arguments": `{"city":"Paris"}`},
		}}},
		map[string]any{"role": "tool", "tool_call_id": "call_1",
			"content": "18 degrees and sunny." + strings.Repeat(" The sky is clear.", 60)},
	}

	var cases []arena.TestCase
	for _, b := range []struct{ backend, model string }{{"ollama", ollama.Model()}, {"llamacpp", llamaModel}} {
		cases = append(cases, arena.TestCase{
			Name:   b.backend + ": a tool call is returned to the client",
			Stubs:  []arena.Stub{gateway.Launch(bothConfig())},
			Action: post(toolBody(b.model, false)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				arenahttp.AssertJSON("choices.0.finish_reason", "tool_calls"),
				arenahttp.AssertJSONExists("choices.0.message.tool_calls.0.id"),
				arenahttp.AssertJSON("choices.0.message.tool_calls.0.function.name", toolName),
				arenahttp.AssertJSONFunc("choices.0.message.tool_calls.0.function.arguments", func(v any) error {
					s, _ := v.(string)
					return checkArguments(s)
				}),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		}, arena.TestCase{
			Name:   b.backend + ": a streamed tool call arrives intact and sets TTFT",
			Stubs:  []arena.Stub{gateway.Launch(bothConfig())},
			Action: func() any { return gateway.Stream(chatPath, toolBody(b.model, true)) },
			Assertions: []arena.Assertion{
				harness.AssertStream(assertToolCallStream),
				rowWhere(`backend = ? AND status = 200 AND stream = 1 AND ttft_ms > 0`, b.backend),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		}, arena.TestCase{
			Name:   b.backend + ": the tool result reaches the model",
			Stubs:  []arena.Stub{gateway.Launch(bothConfig())},
			Action: post(toolBody(b.model, false, history...)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				arenahttp.AssertJSONLen("choices", 1),
				arenahttp.AssertJSONFunc("usage.prompt_tokens", func(v any) error {
					if n, _ := v.(float64); n < 300 {
						return fmt.Errorf("prompt_tokens = %v, want the padded tool result included", v)
					}
					return nil
				}),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		})
	}
	arena.Run(t, cases)
}
