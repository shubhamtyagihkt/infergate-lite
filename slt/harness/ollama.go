package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"go.versusclub.in/arena"
)

// Defaults for the real Ollama the SLTs run against. Override with
// SLT_OLLAMA_URL and SLT_OLLAMA_MODEL.
const (
	defaultOllamaURL   = "http://localhost:11434"
	defaultOllamaModel = "qwen2.5:0.5b"
)

// Ollama is a real, already running Ollama server. The SLTs never fake it:
// Start only checks that it is reachable and has the test model, and fails
// with the command to fix it otherwise.
type Ollama struct {
	url   string
	model string
}

var _ arena.LifeCycle = (*Ollama)(nil)

// URL is the base URL of the Ollama server.
func (o *Ollama) URL() string { return o.url }

// Model is the model the tests use, which the gateway also exposes under
// the same name.
func (o *Ollama) Model() string { return o.model }

// Backend is the gateway backend entry for this server.
func (o *Ollama) Backend(name, timeout string) Backend {
	return Backend{Name: name, Kind: "ollama", URL: o.url, Timeout: timeout}
}

// Start verifies the server and the model.
func (o *Ollama) Start(ctx context.Context) error {
	o.url = strings.TrimRight(envOr("SLT_OLLAMA_URL", defaultOllamaURL), "/")
	o.model = envOr("SLT_OLLAMA_MODEL", defaultOllamaModel)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.url+"/api/tags", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("ollama is not reachable at %s (start it with `ollama serve`): %w", o.url, err)
	}
	defer resp.Body.Close()
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return fmt.Errorf("ollama /api/tags: %w", err)
	}
	for _, m := range tags.Models {
		if m.Name == o.model || m.Name == o.model+":latest" {
			return nil
		}
	}
	return fmt.Errorf("ollama has no model %q: run `ollama pull %s` (or set SLT_OLLAMA_MODEL)", o.model, o.model)
}

// Stop does nothing: the server belongs to the developer or to CI.
func (o *Ollama) Stop(context.Context) error { return nil }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Unload evicts the model from memory so the next request has to load it.
// It is a Stub for tests that need the backend to be slow to answer.
func (o *Ollama) Unload() arena.Stub {
	return arena.StubFunc(func() error {
		body := fmt.Sprintf(`{"model":%q,"keep_alive":0}`, o.model)
		resp, err := http.Post(o.url+"/api/generate", "application/json", strings.NewReader(body))
		if err != nil {
			return err
		}
		resp.Body.Close()
		// Eviction is asynchronous; give it a moment to finish.
		time.Sleep(500 * time.Millisecond)
		return nil
	})
}
