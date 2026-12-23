package harness

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.versusclub.in/arena"
)

// Event is one Server-Sent Event as the client saw it.
type Event struct {
	At   time.Duration // since the request was sent
	Data string        // the "data:" payload
}

// StreamResult is a completed streaming request: what arrived and when.
type StreamResult struct {
	Status int
	Header http.Header
	Events []Event
	Total  time.Duration
	Err    error
}

// Done reports whether the stream ended with the "data: [DONE]" sentinel.
func (r *StreamResult) Done() bool {
	return len(r.Events) > 0 && r.Events[len(r.Events)-1].Data == "[DONE]"
}

// Stream sends a streaming request and records the arrival time of every
// event. It reads the body incrementally, like `curl -N`.
func (g *Gateway) Stream(path string, body any) *StreamResult {
	return g.StreamCtx(context.Background(), path, body, nil)
}

// StreamCtx is Stream with a context the caller can cancel to disconnect, and
// an optional onEvent hook called for each event as it arrives. When onEvent
// returns true, the stream is abandoned by cancelling the request, like a
// client pressing Ctrl+C.
func (g *Gateway) StreamCtx(ctx context.Context, path string, body any, onEvent func(n int, e Event) (stop bool)) *StreamResult {
	res := &StreamResult{}
	buf, err := jsonBody(body)
	if err != nil {
		res.Err = err
		return res
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.Client().BaseURL+path, bytes.NewReader(buf))
	if err != nil {
		res.Err = err
		return res
	}
	req.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		res.Err = err
		return res
	}
	defer resp.Body.Close()
	res.Status, res.Header = resp.StatusCode, resp.Header

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		e := Event{At: time.Since(start), Data: strings.TrimSpace(data)}
		res.Events = append(res.Events, e)
		if onEvent != nil && onEvent(len(res.Events), e) {
			cancel()
			break
		}
	}
	res.Total = time.Since(start)
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		res.Err = err
	}
	return res
}

// AssertStream builds an assertion over a StreamResult action output.
func AssertStream(fn func(r *StreamResult) error) arena.OutputAssertion {
	return arena.OutputFunc(func(output any) error {
		r, ok := output.(*StreamResult)
		if !ok {
			return fmt.Errorf("action output is %T, want *harness.StreamResult", output)
		}
		if r.Err != nil {
			return fmt.Errorf("stream failed: %w", r.Err)
		}
		return fn(r)
	})
}
