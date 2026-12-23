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
)

const (
	chatPath       = "/v1/chat/completions"
	maxRequestBody = 32 << 20 // 32 MiB
)

// Proxy forwards OpenAI chat completion requests to the backend configured
// for the requested model.
type Proxy struct {
	cfg     *config.Config
	client  *http.Client
	started int64 // unix time reported as every model's "created"
}

// New returns a Proxy. A nil client uses a default one with no overall
// timeout: per-request deadlines come from each backend's configured timeout.
func New(cfg *config.Config, client *http.Client) *Proxy {
	if client == nil {
		client = &http.Client{}
	}
	return &Proxy{cfg: cfg, client: client, started: time.Now().Unix()}
}

// Handler returns the HTTP handler serving the gateway's endpoints.
func (p *Proxy) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+chatPath, p.chatCompletions)
	mux.HandleFunc("GET "+modelsPath, p.models)
	return mux
}

func (p *Proxy) chatCompletions(w http.ResponseWriter, r *http.Request) {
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
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "missing_model", "the 'model' field is required")
		return
	}
	_, backend, ok := p.cfg.Route(req.Model)
	if !ok {
		writeError(w, http.StatusNotFound, "invalid_request_error", "model_not_found", "the model '"+req.Model+"' does not exist")
		return
	}
	if req.Stream {
		p.stream(w, r, backend, body)
		return
	}

	ctx, cancel := context.WithTimeoutCause(r.Context(), backend.Timeout, errBackendTimeout)
	defer cancel()

	out, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(backend.BaseURL, "/")+chatPath, bytes.NewReader(body))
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
	_, _ = io.Copy(w, resp.Body)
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
