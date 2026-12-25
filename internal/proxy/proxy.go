// Package proxy implements the OpenAI-compatible HTTP surface of the gateway.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
	"github.com/shubhamtyagihkt/infergate-lite/internal/reqlog"
)

const (
	chatPath       = "/v1/chat/completions"
	imagesPath     = "/v1/images/generations"
	maxRequestBody = 32 << 20 // 32 MiB
	maxUsageBody   = 8 << 20  // largest unary response scanned for token usage

	// statusClientClosed is logged when the client left before any response
	// was written (nginx's convention); it is never sent on the wire.
	statusClientClosed = 499
)

// Recorder receives one record per chat completion or image request. *reqlog.Logger
// implements it; Log must not block.
type Recorder interface {
	Log(reqlog.Record)
}

// Proxy forwards OpenAI chat completion and image generation requests to the
// backend configured for the requested model.
type Proxy struct {
	cfg     *config.Config
	client  *http.Client
	rec     Recorder
	started int64 // unix time reported as every model's "created"
}

// New returns a Proxy. A nil client uses a default one with no overall
// timeout: per-request deadlines come from each backend's configured timeout.
// A nil recorder disables request logging.
func New(cfg *config.Config, client *http.Client, rec Recorder) *Proxy {
	if client == nil {
		client = &http.Client{}
	}
	return &Proxy{cfg: cfg, client: client, rec: rec, started: time.Now().Unix()}
}

// Handler returns the HTTP handler serving the gateway's endpoints.
func (p *Proxy) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+chatPath, p.forward)
	mux.HandleFunc("POST "+imagesPath, p.forward)
	mux.HandleFunc("GET "+modelsPath, p.models)
	return mux
}

// forward routes one POST request by its model name. The backend is called on
// the same path the client used.
func (p *Proxy) forward(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w}
	w = sw
	rec := reqlog.Record{ID: reqlog.NewID(), Time: start}
	defer func() { p.record(&rec, sw, r, start) }()

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_body", "could not read request body: "+err.Error())
		return
	}
	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "request body is not valid JSON: "+err.Error())
		return
	}
	images := r.URL.Path == imagesPath
	// Image generation does not stream.
	rec.Model, rec.Stream = req.Model, req.Stream && !images
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "missing_model", "the 'model' field is required")
		return
	}
	backendName, backend, ok := p.cfg.Route(req.Model)
	if !ok {
		writeError(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "the model '"+req.Model+"' does not exist")
		return
	}
	rec.Backend = backendName
	if images != (backend.Kind == config.KindSDCpp) {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "unsupported_model", "the model '"+req.Model+"' does not support "+r.URL.Path)
		return
	}
	if rec.Stream {
		p.stream(w, r, backend, body, &rec, start)
		return
	}

	ctx, cancel := context.WithTimeoutCause(r.Context(), backend.Timeout, errBackendTimeout)
	defer cancel()

	out, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(backend.BaseURL, "/")+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", "internal_error", err.Error())
		return
	}
	out.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(out)
	if err != nil {
		p.fail(w, err, errors.Is(context.Cause(ctx), errBackendTimeout))
		return
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	// A failure mid-copy cannot change the status already sent.
	if images {
		_, _ = io.Copy(w, resp.Body) // large, and carries no token usage
		return
	}
	// Keep a bounded copy of the body to read token usage from.
	var seen limitedBuffer
	seen.limit = maxUsageBody
	_, _ = io.Copy(w, io.TeeReader(resp.Body, &seen))
	if resp.StatusCode == http.StatusOK {
		if u := parseUsage(seen.Bytes()); u != nil {
			rec.PromptTokens, rec.CompletionTokens = u.PromptTokens, u.CompletionTokens
		}
	}
}

// record finishes and logs the request. It runs for every outcome, including
// rejected requests, so each request has a row.
func (p *Proxy) record(rec *reqlog.Record, sw *statusWriter, r *http.Request, start time.Time) {
	if p.rec == nil {
		return
	}
	rec.Total = time.Since(start)
	// The request context is cancelled when the client goes away (or, after
	// the handler returns, by the server), so checked here it means "left early".
	rec.Cancelled = r.Context().Err() != nil
	rec.Status = sw.status
	if rec.Status == 0 {
		rec.Status = http.StatusInternalServerError
		if rec.Cancelled {
			rec.Status = statusClientClosed
		}
	}
	if rec.CompletionTokens != nil {
		var ttft time.Duration
		if rec.TTFT != nil {
			ttft = *rec.TTFT
		}
		rec.TokensPerSec = reqlog.TokensPerSec(*rec.CompletionTokens, ttft, rec.Total)
	}
	p.rec.Log(*rec)
}

// fail answers a failed backend call. timedOut says the backend's own timeout
// fired, which the error alone may not show when the context was cancelled
// with a cause.
func (p *Proxy) fail(w http.ResponseWriter, err error, timedOut bool) {
	status, code, respond := backendFailure(err)
	if timedOut {
		status, code, respond = http.StatusGatewayTimeout, "backend_timeout", true
	}
	if !respond {
		return
	}
	msg := "backend unavailable"
	if status == http.StatusGatewayTimeout {
		msg = "backend timed out"
	}
	writeError(w, status, "server_error", code, msg+": "+err.Error())
}

// statusWriter remembers the status code written. It passes Flush through
// (via Unwrap) so streaming keeps working.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// limitedBuffer keeps at most limit bytes and silently drops the rest.
type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
