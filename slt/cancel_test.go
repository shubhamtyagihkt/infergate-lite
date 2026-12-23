package slt_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.versusclub.in/arena"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

// TestClientCancel is the Ctrl+C case: a client abandons a long stream and the
// gateway must drop its backend request so generation stops.
func TestClientCancel(t *testing.T) {
	relay := &harness.Relay{Target: ollama.URL}
	if err := relay.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Stop(context.Background()) })

	cfg := harness.Config{
		Backends: []harness.Backend{relay.Backend("ollama", "ollama", "")},
		Models:   map[string]string{ollama.Model(): "ollama"},
	}
	// Long enough that it would run for many seconds if left alone.
	body := map[string]any{
		"model":      ollama.Model(),
		"stream":     true,
		"max_tokens": 4000,
		"messages":   []map[string]string{{"role": "user", "content": "Write a very long story about a lighthouse."}},
	}

	var stoppedAfter int64
	arena.Run(t, []arena.TestCase{{
		Name:  "closing the client connection mid-stream closes the backend connection",
		Stubs: []arena.Stub{gateway.Launch(cfg), relay.Reset()},
		Action: func() any {
			res := gateway.StreamCtx(context.Background(), chatPath, body, func(n int, _ harness.Event) bool {
				return n == 3 // read three tokens, then "press Ctrl+C"
			})
			stoppedAfter = relay.BackendBytes()
			return res
		},
		Assertions: []arena.Assertion{
			harness.AssertStream(func(r *harness.StreamResult) error {
				if r.Status != 200 || len(r.Events) != 3 {
					return fmt.Errorf("status %d with %d events, want 200 with 3", r.Status, len(r.Events))
				}
				return nil
			}),
			// The backend connection must close promptly and nothing more may
			// arrive from the backend afterwards.
			arena.TryEvery(5*time.Second, 100*time.Millisecond, 3, relay.AssertBackendIdle(300*time.Millisecond)),
			arena.AssertionFunc(func() error {
				time.Sleep(time.Second)
				if got := relay.BackendBytes(); got-stoppedAfter > 64<<10 {
					return fmt.Errorf("backend kept sending after the client left: %d bytes at cancel, %d later", stoppedAfter, got)
				}
				return nil
			}),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}, {
		// While the backend is still loading the model it sends nothing, so the
		// gateway is blocked waiting for response headers. Only the request
		// context can end that wait promptly; there is no write to fail.
		Name:  "cancelling before the first token drops the backend connection immediately",
		Stubs: []arena.Stub{ollama.Unload(), gateway.Launch(cfg), relay.Reset()},
		Action: func() any {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			start := time.Now()
			gateway.StreamCtx(ctx, chatPath, body, nil) // aborted by the deadline
			return start.Add(50 * time.Millisecond)     // when the client left
		},
		Assertions: []arena.Assertion{
			arena.OutputFunc(func(output any) error {
				left := output.(time.Time)
				// Wait for the connection to close, then require that it closed
				// long before a cold model load could have produced a response.
				deadline := time.Now().Add(5 * time.Second)
				for relay.AssertBackendIdle(0).Assert() != nil {
					if time.Now().After(deadline) {
						return fmt.Errorf("backend connection never closed")
					}
					time.Sleep(10 * time.Millisecond)
				}
				if lag := relay.ClosedAt().Sub(left); lag > 250*time.Millisecond {
					return fmt.Errorf("backend connection closed %v after the client left, want < 250ms", lag)
				}
				return nil
			}),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}
