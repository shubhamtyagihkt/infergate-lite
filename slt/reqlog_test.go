package slt_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

// rowWhere asserts, waiting for the asynchronous writer, that exactly one row
// matches the condition.
func rowWhere(cond string, args ...any) arena.Assertion {
	return arena.TryEvery(5*time.Second, 50*time.Millisecond, 1,
		gateway.DB().AssertQueryCount("SELECT 1 FROM requests WHERE "+cond, 1, args...))
}

func TestRequestLog(t *testing.T) {
	model := ollama.Model()
	arena.Run(t, []arena.TestCase{
		{
			Name:   "a unary request is logged with tokens and tokens/sec",
			Stubs:  []arena.Stub{gateway.Launch(ollamaConfig(""))},
			Action: post(chatBody(model)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				rowWhere(`model = ? AND backend = 'ollama' AND status = 200 AND stream = 0 AND cancelled = 0
					AND prompt_tokens > 0 AND completion_tokens > 0 AND total_ms > 0 AND tokens_per_sec > 0
					AND ttft_ms IS NULL AND length(id) = 32`, model),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:  "a streamed request is logged with TTFT, tokens and tokens/sec",
			Stubs: []arena.Stub{gateway.Launch(ollamaConfig(""))},
			Action: func() any {
				return gateway.Stream(chatPath, streamBody(model))
			},
			Assertions: []arena.Assertion{
				rowWhere(`model = ? AND backend = 'ollama' AND status = 200 AND stream = 1 AND cancelled = 0
					AND prompt_tokens > 0 AND completion_tokens > 0
					AND ttft_ms > 0 AND ttft_ms < total_ms AND tokens_per_sec > 0`, model),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:  "a client that cancels mid-stream is logged as cancelled",
			Stubs: []arena.Stub{gateway.Launch(ollamaConfig(""))},
			Action: func() any {
				body := streamBody(model)
				body["max_tokens"] = 4000
				return gateway.StreamCtx(t.Context(), chatPath, body, func(n int, _ harness.Event) bool { return n == 3 })
			},
			Assertions: []arena.Assertion{
				// It left before the final usage chunk, so token counts are unknown.
				rowWhere(`model = ? AND stream = 1 AND cancelled = 1 AND ttft_ms > 0
					AND completion_tokens IS NULL AND tokens_per_sec IS NULL`, model),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:   "rejected requests are logged too",
			Stubs:  []arena.Stub{gateway.Launch(ollamaConfig(""))},
			Action: post(chatBody("no-such-model")),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(404),
				rowWhere(`model = 'no-such-model' AND backend = '' AND status = 404 AND cancelled = 0`),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:   "a backend timeout is logged as 504 with the backend name",
			Stubs:  []arena.Stub{gateway.Launch(ollamaConfig("1ms"))},
			Action: post(chatBody(model)),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(504),
				rowWhere(`model = ? AND backend = 'ollama' AND status = 504 AND prompt_tokens IS NULL`, model),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
		{
			Name:  "rows queued at shutdown are flushed",
			Stubs: []arena.Stub{gateway.Launch(ollamaConfig(""))},
			Action: func() any {
				res := gateway.Client().Post(chatPath, chatBody(model))
				// Stop right away: the row may still be in the queue.
				if err := gateway.StopInstance(); err != nil {
					res.Err = err
				}
				return res
			},
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				// No waiting: the instance has exited, so the row must be there.
				gateway.DB().AssertQueryCount(`SELECT 1 FROM requests WHERE status = 200`, 1),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
	})
}

// Prompt text must not reach the log by default.
func TestRequestLogKeepsPromptsOut(t *testing.T) {
	secret := fmt.Sprintf("SLT-SECRET-PROMPT-%d", time.Now().UnixNano())
	body := chatBody(ollama.Model())
	body["messages"] = []map[string]string{{"role": "user", "content": "Repeat this word once: " + secret}}

	arena.Run(t, []arena.TestCase{{
		Name:   "neither the database nor its WAL contains the prompt",
		Stubs:  []arena.Stub{gateway.Launch(ollamaConfig(""))},
		Action: post(body),
		Assertions: []arena.Assertion{
			arenahttp.AssertStatus(200),
			rowWhere(`status = 200`),
			arena.AssertionFunc(func() error {
				for _, suffix := range []string{"", "-wal"} {
					data, err := os.ReadFile(gateway.LogPath() + suffix)
					if os.IsNotExist(err) {
						continue
					}
					if err != nil {
						return err
					}
					if strings.Contains(string(data), secret) {
						return fmt.Errorf("prompt text found in request log file %s", gateway.LogPath()+suffix)
					}
				}
				return nil
			}),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}
