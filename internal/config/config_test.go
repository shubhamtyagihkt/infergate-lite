package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const valid = `
listen: ":9000"
backends:
  ollama:
    kind: ollama
    base_url: http://localhost:11434
    timeout: 30s
  llamacpp:
    kind: llamacpp
    base_url: http://localhost:8081
models:
  llama3.2: {backend: ollama}
  qwen-gguf: {backend: llamacpp}
`

func TestParseValid(t *testing.T) {
	c, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":9000" {
		t.Errorf("listen = %q", c.Listen)
	}
	if got := c.Backends["ollama"].Timeout; got != 30*time.Second {
		t.Errorf("ollama timeout = %v", got)
	}
	if got := c.Backends["llamacpp"].Timeout; got != defaultTimeout {
		t.Errorf("llamacpp timeout = %v, want default", got)
	}
	if got := strings.Join(c.ModelNames(), ","); got != "llama3.2,qwen-gguf" {
		t.Errorf("model names = %s", got)
	}
}

func TestLogDefaultsAndValidation(t *testing.T) {
	c, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if c.LogDB != defaultLogDB || c.LogBuffer != defaultLogBuf {
		t.Errorf("log_db=%q log_buffer=%d", c.LogDB, c.LogBuffer)
	}
	c, err = Parse([]byte("log_db: /tmp/x.db\nlog_buffer: 5\n" + valid))
	if err != nil || c.LogDB != "/tmp/x.db" || c.LogBuffer != 5 {
		t.Errorf("explicit values: %+v, %v", c, err)
	}
	if _, err := Parse([]byte("log_buffer: -1\n" + valid)); err == nil {
		t.Error("negative log_buffer should be rejected")
	}
}

func TestDefaultListen(t *testing.T) {
	c, err := Parse([]byte(strings.Replace(valid, `listen: ":9000"`, "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != defaultListen {
		t.Errorf("listen = %q", c.Listen)
	}
}

func TestRoute(t *testing.T) {
	c, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	name, b, ok := c.Route("qwen-gguf")
	if !ok || name != "llamacpp" || b.BaseURL != "http://localhost:8081" {
		t.Errorf("Route(qwen-gguf) = %q, %+v, %v", name, b, ok)
	}
	if _, _, ok := c.Route("nope"); ok {
		t.Error("Route(nope) should not be found")
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"empty", ``, []string{"no backends configured", "no models configured"}},
		{"unknown kind", `
backends: {b: {kind: vllm, base_url: "http://x"}}
models: {m: {backend: b}}`, []string{`backend "b": unknown kind "vllm"`}},
		{"bad url", `
backends: {b: {kind: ollama, base_url: "localhost:1"}}
models: {m: {backend: b}}`, []string{`backend "b": base_url`}},
		{"negative timeout", `
backends: {b: {kind: ollama, base_url: "http://x", timeout: -1s}}
models: {m: {backend: b}}`, []string{"timeout must not be negative"}},
		{"dangling model", `
backends: {b: {kind: ollama, base_url: "http://x"}}
models: {m: {backend: gone}}`, []string{`model "m": unknown backend "gone"`}},
		{"unknown field", `
listn: ":1"
backends: {b: {kind: ollama, base_url: "http://x"}}
models: {m: {backend: b}}`, []string{"listn"}},
		{"reports all problems", `
backends: {b: {kind: x, base_url: "y"}}
models: {m: {backend: gone}}`, []string{"unknown kind", "base_url", "unknown backend"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil {
				t.Fatal("expected error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func TestLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p + ".missing"); err == nil {
		t.Error("expected error for missing file")
	}
}
