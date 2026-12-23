package proxy

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/shubhamtyagihkt/infergate-lite/internal/reqlog"
)

func TestInjectIncludeUsage(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string // compared as JSON; "" means unchanged
	}{
		{"adds stream_options", `{"model":"m","stream":true}`, `{"model":"m","stream":true,"stream_options":{"include_usage":true}}`},
		{"keeps other options", `{"model":"m","stream_options":{"foo":1}}`, `{"model":"m","stream_options":{"foo":1,"include_usage":true}}`},
		{"overrides false", `{"model":"m","stream_options":{"include_usage":false}}`, `{"model":"m","stream_options":{"include_usage":true}}`},
		{"replaces non-object options", `{"model":"m","stream_options":5}`, `{"model":"m","stream_options":{"include_usage":true}}`},
		{"preserves unrelated fields", `{"model":"m","messages":[{"role":"user","content":"hi"}],"temperature":0.5}`,
			`{"model":"m","messages":[{"role":"user","content":"hi"}],"temperature":0.5,"stream_options":{"include_usage":true}}`},
		{"not an object is untouched", `[1,2]`, ""},
		{"invalid json is untouched", `{`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := injectIncludeUsage([]byte(tt.in))
			if tt.want == "" {
				if string(got) != tt.in {
					t.Errorf("got %s, want unchanged", got)
				}
				return
			}
			var g, w any
			if err := json.Unmarshal(got, &g); err != nil {
				t.Fatalf("result is not JSON: %v: %s", err, got)
			}
			_ = json.Unmarshal([]byte(tt.want), &w)
			if !reflect.DeepEqual(g, w) {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestParseUsage(t *testing.T) {
	u := parseUsage([]byte(`{"usage":{"prompt_tokens":7,"completion_tokens":9,"total_tokens":16}}`))
	if u == nil || *u.PromptTokens != 7 || *u.CompletionTokens != 9 {
		t.Errorf("usage = %+v", u)
	}
	for _, in := range []string{`{}`, `{"usage":null}`, `not json`, ``} {
		if u := parseUsage([]byte(in)); u != nil {
			t.Errorf("parseUsage(%q) = %+v, want nil", in, u)
		}
	}
	// A backend that reports usage without a completion count leaves it unknown.
	if u := parseUsage([]byte(`{"usage":{"prompt_tokens":3}}`)); u == nil || u.CompletionTokens != nil {
		t.Errorf("usage = %+v", u)
	}
}

func TestObserve(t *testing.T) {
	start := time.Now().Add(-100 * time.Millisecond)
	rec := &reqlog.Record{}
	lines := []string{
		`data: {"choices":[{"delta":{"role":"assistant","content":""}}]}`, // opening chunk: not a token
		``,
		`: keep-alive comment`,
		`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
		`data: {"choices":[{"delta":{"content":"lo"}}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}`,
		`data: [DONE]`,
	}
	for i, l := range lines {
		observe([]byte(l+"\n"), rec, start)
		if i == 2 && rec.TTFT != nil {
			t.Fatal("TTFT set before any generated token")
		}
	}
	if rec.TTFT == nil || *rec.TTFT < 100*time.Millisecond {
		t.Errorf("TTFT = %v, want >= 100ms (set at the first content chunk)", rec.TTFT)
	}
	if rec.PromptTokens == nil || *rec.PromptTokens != 4 || rec.CompletionTokens == nil || *rec.CompletionTokens != 2 {
		t.Errorf("tokens = %v/%v", rec.PromptTokens, rec.CompletionTokens)
	}
}

func TestObserveCountsReasoningAndToolCalls(t *testing.T) {
	for name, line := range map[string]string{
		"reasoning":         `data: {"choices":[{"delta":{"reasoning":"hmm"}}]}`,
		"reasoning_content": `data: {"choices":[{"delta":{"reasoning_content":"hmm"}}]}`,
		"tool call":         `data: {"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`,
	} {
		rec := &reqlog.Record{}
		observe([]byte(line), rec, time.Now())
		if rec.TTFT == nil {
			t.Errorf("%s: TTFT not set", name)
		}
	}
	rec := &reqlog.Record{}
	observe([]byte(`data: {"choices":[{"delta":{"tool_calls":null}}]}`), rec, time.Now())
	if rec.TTFT != nil {
		t.Error("null tool_calls counted as a token")
	}
}
