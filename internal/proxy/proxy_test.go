package proxy

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
)

func newProxy(t *testing.T, baseURL string) http.Handler {
	t.Helper()
	cfg, err := config.Parse([]byte(`
backends:
  ollama: {kind: ollama, base_url: "` + baseURL + `"}
models:
  llama3.2: {backend: ollama}
`))
	if err != nil {
		t.Fatal(err)
	}
	return New(cfg, nil).Handler()
}

func post(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The success and timeout paths need a real backend and are covered by the
// service level tests; these cover everything decided before or without one.
func TestRequestErrors(t *testing.T) {
	// A port nothing listens on: grab one, then close it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "http://" + l.Addr().String()
	l.Close()

	tests := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"invalid json", `{`, 400, "invalid_json"},
		{"missing model", `{"messages":[]}`, 400, "missing_model"},
		{"unknown model", `{"model":"nope"}`, 404, "model_not_found"},
		{"streaming not yet supported", `{"model":"llama3.2","stream":true}`, 501, "streaming_unsupported"},
		{"backend down", `{"model":"llama3.2"}`, 502, "backend_unavailable"},
	}
	h := newProxy(t, down)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := post(h, tt.body)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tt.status, rec.Body)
			}
			var got errorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("body is not an OpenAI error: %v: %s", err, rec.Body)
			}
			if got.Error.Code != tt.code {
				t.Errorf("code = %q, want %q", got.Error.Code, tt.code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("content-type = %q", ct)
			}
		})
	}
}

func TestWrongMethod(t *testing.T) {
	h := newProxy(t, "http://127.0.0.1:1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, chatPath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestModels(t *testing.T) {
	h := newProxy(t, "http://127.0.0.1:1") // /v1/models never contacts a backend
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, modelsPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got modelList
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Object != "list" || len(got.Data) != 1 {
		t.Fatalf("list = %+v", got)
	}
	if m := got.Data[0]; m.ID != "llama3.2" || m.Object != "model" || m.OwnedBy != "ollama" || m.Created == 0 {
		t.Errorf("model = %+v", m)
	}
}
