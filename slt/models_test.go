package slt_test

import (
	"testing"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

func TestModels(t *testing.T) {
	down, err := harness.ClosedAddr()
	if err != nil {
		t.Fatal(err)
	}
	cfg := harness.Config{
		Backends: []harness.Backend{
			ollama.Backend("ollama", ""),
			{Name: "offline", Kind: "llamacpp", URL: "http://" + down},
		},
		Models: map[string]string{ollama.Model(): "ollama", "z-offline-model": "offline"},
	}
	arena.Run(t, []arena.TestCase{{
		Name:   "lists every configured model, sorted, even when a backend is down",
		Stubs:  []arena.Stub{gateway.Launch(cfg)},
		Action: func() any { return gateway.Client().Get("/v1/models") },
		Assertions: []arena.Assertion{
			arenahttp.AssertStatus(200),
			arenahttp.AssertHeader("Content-Type", "application/json"),
			arenahttp.AssertJSON("object", "list"),
			arenahttp.AssertJSONLen("data", 2),
			arenahttp.AssertJSON("data.0.id", ollama.Model()),
			arenahttp.AssertJSON("data.0.object", "model"),
			arenahttp.AssertJSON("data.0.owned_by", "ollama"),
			arenahttp.AssertJSON("data.1.id", "z-offline-model"),
			arenahttp.AssertJSON("data.1.owned_by", "offline"),
		},
		Cleaners: []arena.Cleaner{gateway.Cleaner()},
	}})
}
