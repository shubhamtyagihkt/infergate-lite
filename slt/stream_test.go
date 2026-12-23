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

func streamBody(model string) map[string]any {
	return map[string]any{
		"model":      model,
		"stream":     true,
		"max_tokens": 48,
		"messages":   []map[string]string{{"role": "user", "content": "Count from one to twenty."}},
	}
}

func TestStreaming(t *testing.T) {
	arena.Run(t, []arena.TestCase{{
		Name:  "tokens arrive one by one and the stream ends with [DONE]",
		Stubs: []arena.Stub{gateway.Launch(ollamaConfig(""))},
		Action: func() any {
			return gateway.Stream(chatPath, streamBody(ollama.Model()))
		},
		Assertions: []arena.Assertion{
			harness.AssertStream(func(r *harness.StreamResult) error {
				if r.Status != 200 {
					return fmt.Errorf("status %d", r.Status)
				}
				if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
					return fmt.Errorf("content-type %q", ct)
				}
				if !r.Done() {
					return fmt.Errorf("stream did not end with [DONE]; last event: %v", r.Events[len(r.Events)-1])
				}
				// Real chunks, not one lump: many events, spread over time.
				if n := len(r.Events); n < 5 {
					return fmt.Errorf("only %d events", n)
				}
				first, last := r.Events[0].At, r.Events[len(r.Events)-1].At
				if last-first < 20*time.Millisecond {
					return fmt.Errorf("events arrived in one lump: first at %v, last at %v", first, last)
				}
				return nil
			}),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}, {
		Name: "a backend error on a streaming request is passed through as JSON",
		// The model exists for the gateway but not for Ollama.
		Stubs: []arena.Stub{gateway.Launch(harness.Config{
			Backends: []harness.Backend{ollama.Backend("ollama", "")},
			Models:   map[string]string{"missing-in-ollama": "ollama"},
		})},
		Action: func() any { return gateway.Client().Post(chatPath, streamBody("missing-in-ollama")) },
		Assertions: []arena.Assertion{
			arenahttp.AssertStatus(404),
			arenahttp.AssertJSONExists("error.message"),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}
