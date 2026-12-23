package slt_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

// llamaModel is the public name routed to llama.cpp.
const llamaModel = "qwen-gguf"

// bothConfig routes one model to each real backend through one gateway.
func bothConfig() harness.Config {
	return harness.Config{
		Backends: []harness.Backend{ollama.Backend("ollama", ""), llama.Backend("llamacpp", "")},
		Models:   map[string]string{ollama.Model(): "ollama", llamaModel: "llamacpp"},
	}
}

func TestLlamaCppRouting(t *testing.T) {
	arena.Run(t, []arena.TestCase{
		{
			Name:   "a model routed to llama.cpp is served by llama.cpp",
			Stubs:  []arena.Stub{gateway.Launch(bothConfig())},
			Action: post(chatBody(llamaModel)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				arenahttp.AssertJSON("object", "chat.completion"),
				arenahttp.AssertJSONLen("choices", 1),
				arenahttp.AssertJSONExists("usage.prompt_tokens"),
				arenahttp.AssertJSONExists("usage.completion_tokens"),
				// llama-server reports the model file path, Ollama the model name.
				arenahttp.AssertJSONFunc("model", func(v any) error {
					if s, _ := v.(string); !strings.HasSuffix(s, ".gguf") {
						return fmt.Errorf("model = %v, want the llama.cpp GGUF path (answered by llama.cpp)", v)
					}
					return nil
				}),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:   "the same gateway still routes the other model to Ollama",
			Stubs:  []arena.Stub{gateway.Launch(bothConfig())},
			Action: post(chatBody(ollama.Model())),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				arenahttp.AssertJSON("model", ollama.Model()),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name: "llama.cpp backend timeout is 504",
			Stubs: []arena.Stub{gateway.Launch(harness.Config{
				Backends: []harness.Backend{llama.Backend("llamacpp", "1ms")},
				Models:   map[string]string{llamaModel: "llamacpp"},
			})},
			Action: post(chatBody(llamaModel)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(504),
				arenahttp.AssertJSON("error.code", "backend_timeout"),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
	})
}

func TestLlamaCppStreaming(t *testing.T) {
	arena.Run(t, []arena.TestCase{{
		Name:   "tokens arrive one by one from llama.cpp and end with [DONE]",
		Stubs:  []arena.Stub{gateway.Launch(bothConfig())},
		Action: func() any { return gateway.Stream(chatPath, streamBody(llamaModel)) },
		Assertions: []arena.Assertion{
			harness.AssertStream(func(r *harness.StreamResult) error {
				if r.Status != 200 {
					return fmt.Errorf("status %d", r.Status)
				}
				if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
					return fmt.Errorf("content-type %q", ct)
				}
				if !r.Done() {
					return fmt.Errorf("stream did not end with [DONE]")
				}
				if n := len(r.Events); n < 5 {
					return fmt.Errorf("only %d events", n)
				}
				if first, last := r.Events[0].At, r.Events[len(r.Events)-1].At; last-first < 20*time.Millisecond {
					return fmt.Errorf("events arrived in one lump: first at %v, last at %v", first, last)
				}
				return nil
			}),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}

// TestLlamaCppClientCancel checks the strongest form of "Ctrl+C stops
// generation": llama-server itself reports that it stopped processing.
func TestLlamaCppClientCancel(t *testing.T) {
	body := map[string]any{
		"model":      llamaModel,
		"stream":     true,
		"max_tokens": 1500, // would take many seconds if left running
		"messages":   []map[string]string{{"role": "user", "content": "Write a very long story about a lighthouse."}},
	}
	var wasBusy bool
	arena.Run(t, []arena.TestCase{{
		Name:  "disconnecting mid-stream stops llama.cpp generating",
		Stubs: []arena.Stub{gateway.Launch(bothConfig())},
		Action: func() any {
			return gateway.StreamCtx(t.Context(), chatPath, body, func(n int, _ harness.Event) bool {
				if n < 3 {
					return false
				}
				// Guard against a vacuous pass: it must be generating right now.
				wasBusy, _ = llama.Processing()
				return true // press Ctrl+C
			})
		},
		Assertions: []arena.Assertion{
			harness.AssertStream(func(r *harness.StreamResult) error {
				if !wasBusy {
					return fmt.Errorf("llama.cpp was not generating when the client left; the test proves nothing")
				}
				return nil
			}),
			arena.TryEvery(5*time.Second, 100*time.Millisecond, 3, llama.AssertIdle()),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}
