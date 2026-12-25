package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
)

func TestImageRouting(t *testing.T) {
	var gotPath, gotBody string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotPath, gotBody = r.URL.Path, string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"aGk="}]}`)
	}))
	defer backend.Close()

	cfg, err := config.Parse([]byte(`
backends:
  ollama: {kind: ollama, base_url: "` + backend.URL + `"}
  sdcpp: {kind: sdcpp, base_url: "` + backend.URL + `"}
models:
  llm: {backend: ollama}
  img: {backend: sdcpp}
`))
	if err != nil {
		t.Fatal(err)
	}
	logged := &collector{}
	h := New(cfg, nil, logged).Handler()
	do := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return rec
	}

	for _, tt := range []struct{ name, path, body string }{
		{"image model on chat", chatPath, `{"model":"img"}`},
		{"chat model on images", imagesPath, `{"model":"llm","prompt":"x"}`},
	} {
		rec := do(tt.path, tt.body)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "unsupported_model") {
			t.Errorf("%s: %d %s", tt.name, rec.Code, rec.Body)
		}
	}
	if gotPath != "" {
		t.Fatalf("a rejected request reached the backend at %s", gotPath)
	}

	body := `{"model":"img","prompt":"x","stream":true}`
	rec := do(imagesPath, body)
	if rec.Code != 200 || rec.Body.String() != `{"data":[{"b64_json":"aGk="}]}` {
		t.Fatalf("images: %d %s", rec.Code, rec.Body)
	}
	if gotPath != imagesPath || gotBody != body {
		t.Errorf("backend got %s %s", gotPath, gotBody)
	}
	last := logged.recs[len(logged.recs)-1]
	if last.Backend != "sdcpp" || last.Status != 200 || last.Stream {
		t.Errorf("record = %+v", last)
	}

	list := httptest.NewRecorder()
	h.ServeHTTP(list, httptest.NewRequest(http.MethodGet, modelsPath, nil))
	for _, want := range []string{`"id":"img"`, `"type":"image"`, `"type":"chat"`} {
		if !strings.Contains(list.Body.String(), want) {
			t.Errorf("models list lacks %s: %s", want, list.Body)
		}
	}
}
