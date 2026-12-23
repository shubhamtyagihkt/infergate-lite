package slt_test

import (
	"testing"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

const chatPath = "/v1/chat/completions"

// ollamaConfig routes the test model to the real Ollama with the given
// backend timeout ("" for the default).
func ollamaConfig(timeout string) harness.Config {
	return harness.Config{
		Backends: []harness.Backend{ollama.Backend("ollama", timeout)},
		Models:   map[string]string{ollama.Model(): "ollama"},
	}
}

func chatBody(model string) map[string]any {
	return map[string]any{
		"model":      model,
		"max_tokens": 16,
		"messages":   []map[string]string{{"role": "user", "content": "Say hello."}},
	}
}

func post(body any) func() any {
	return func() any { return gateway.Client().Post(chatPath, body) }
}

func TestChatCompletions(t *testing.T) {
	arena.Run(t, []arena.TestCase{
		{
			Name:   "completes a chat against real Ollama",
			Stubs:  []arena.Stub{gateway.Launch(ollamaConfig(""))},
			Action: post(chatBody(ollama.Model())),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(200),
				arenahttp.AssertHeader("Content-Type", "application/json"),
				arenahttp.AssertJSON("object", "chat.completion"),
				arenahttp.AssertJSON("model", ollama.Model()),
				arenahttp.AssertJSONLen("choices", 1),
				arenahttp.AssertJSONExists("choices.0.message.role"),
				arenahttp.AssertJSONExists("usage.prompt_tokens"),
				arenahttp.AssertJSONExists("usage.completion_tokens"),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		},
	})
}

func TestChatCompletionsErrors(t *testing.T) {
	down, err := harness.ClosedAddr()
	if err != nil {
		t.Fatal(err)
	}
	downCfg := harness.Config{
		Backends: []harness.Backend{{Name: "ollama", Kind: "ollama", URL: "http://" + down}},
		Models:   map[string]string{ollama.Model(): "ollama"},
	}

	errCase := func(name string, cfg harness.Config, body any, status int, code string) arena.TestCase {
		return arena.TestCase{
			Name:   name,
			Stubs:  []arena.Stub{gateway.Launch(cfg)},
			Action: post(body),
			Assertions: []arena.Assertion{
				arenahttp.AssertStatus(status),
				arenahttp.AssertHeader("Content-Type", "application/json"),
				arenahttp.AssertJSON("error.code", code),
				arenahttp.AssertJSONExists("error.message"),
			},
			Cleaners: []arena.Cleaner{gateway.Cleaner()},
		}
	}

	arena.Run(t, []arena.TestCase{
		errCase("unknown model is 404", ollamaConfig(""), chatBody("no-such-model"), 404, "model_not_found"),
		errCase("backend down is 502", downCfg, chatBody(ollama.Model()), 502, "backend_unavailable"),
		// A 1ms backend timeout cannot be met by a real model.
		errCase("backend timeout is 504", ollamaConfig("1ms"), chatBody(ollama.Model()), 504, "backend_timeout"),
		errCase("malformed JSON is 400", ollamaConfig(""), `{"model":`, 400, "invalid_json"),
		errCase("missing model is 400", ollamaConfig(""), map[string]any{"messages": []any{}}, 400, "missing_model"),
		errCase("streaming, backend down is 502", downCfg,
			map[string]any{"model": ollama.Model(), "stream": true}, 502, "backend_unavailable"),
		errCase("streaming, backend timeout is 504", ollamaConfig("1ms"),
			map[string]any{"model": ollama.Model(), "stream": true}, 504, "backend_timeout"),
	})
}

func TestMethodNotAllowed(t *testing.T) {
	arena.Run(t, []arena.TestCase{{
		Name:  "GET on the chat endpoint is 405",
		Stubs: []arena.Stub{gateway.Launch(ollamaConfig(""))},
		Action: func() any {
			return gateway.Client().Get(chatPath)
		},
		Assertions: []arena.Assertion{arenahttp.AssertStatus(405)},
		Cleaners:   []arena.Cleaner{gateway.Cleaner()},
	}})
}
