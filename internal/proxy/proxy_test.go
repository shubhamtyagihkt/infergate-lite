package proxy

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
	"github.com/shubhamtyagihkt/infergate-lite/internal/reqlog"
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
	return New(cfg, nil, nil).Handler()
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
		{"streaming, backend down", `{"model":"llama3.2","stream":true}`, 502, "backend_unavailable"},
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

type collector struct{ recs []reqlog.Record }

func (c *collector) Log(r reqlog.Record) { c.recs = append(c.recs, r) }

// Every request gets a row, including rejected ones, and no row carries
// request content.
func TestEveryRequestIsRecorded(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "http://" + l.Addr().String()
	l.Close()
	cfg, err := config.Parse([]byte(`
backends: {ollama: {kind: ollama, base_url: "` + down + `"}}
models: {llama3.2: {backend: ollama}}
`))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		body    string
		status  int
		model   string
		backend string
		stream  bool
	}{
		{"bad json", `{`, 400, "", "", false},
		{"unknown model", `{"model":"nope"}`, 404, "nope", "", false},
		{"backend down", `{"model":"llama3.2"}`, 502, "llama3.2", "ollama", false},
		{"streaming backend down", `{"model":"llama3.2","stream":true}`, 502, "llama3.2", "ollama", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &collector{}
			rec := httptest.NewRecorder()
			New(cfg, nil, c).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(tt.body)))
			if len(c.recs) != 1 {
				t.Fatalf("%d records, want 1", len(c.recs))
			}
			r := c.recs[0]
			if r.Status != tt.status || r.Model != tt.model || r.Backend != tt.backend || r.Stream != tt.stream {
				t.Errorf("record = %+v", r)
			}
			if len(r.ID) != 32 || r.Time.IsZero() || r.Total <= 0 || r.Cancelled {
				t.Errorf("record = %+v", r)
			}
			if r.TTFT != nil || r.CompletionTokens != nil {
				t.Errorf("no tokens were produced: %+v", r)
			}
		})
	}
}
