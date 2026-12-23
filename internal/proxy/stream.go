package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
)

var errBackendTimeout = errors.New("backend timeout")

// stream forwards a stream:true request and relays the backend's Server-Sent
// Events as they arrive, flushing after every line so tokens are not held
// back in a buffer.
//
// The request's own context is passed to the backend call, so when the client
// disconnects the backend request is cancelled and generation stops.
//
// The backend timeout bounds only the wait for the response headers: a total
// deadline would cut off long generations.
func (p *Proxy) stream(w http.ResponseWriter, r *http.Request, backend config.Backend, body []byte) {
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	headerTimer := time.AfterFunc(backend.Timeout, func() { cancel(errBackendTimeout) })
	defer headerTimer.Stop()

	out, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(backend.BaseURL, "/")+chatPath, bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", "internal_error", err.Error())
		return
	}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set("Accept", "text/event-stream")

	resp, err := p.client.Do(out)
	headerTimer.Stop()
	if err != nil {
		p.fail(w, err, errors.Is(context.Cause(ctx), errBackendTimeout))
		return
	}
	defer resp.Body.Close()

	// A backend error (bad request, unknown model on its side) is a plain
	// JSON response, not a stream: pass it through unchanged.
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // ask reverse proxies not to buffer
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := w.Write(line); werr != nil {
				return // client is gone; the deferred cancel stops the backend
			}
			if ferr := rc.Flush(); ferr != nil {
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				// The backend died mid-stream. The status line is already
				// sent, so tell the client in-band.
				_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"backend stream interrupted\",\"type\":\"server_error\",\"code\":\"backend_stream_error\"}}\n\n")
				_ = rc.Flush()
			}
			return
		}
	}
}
