// Package reqlog records one row per gateway request in SQLite, written
// asynchronously so logging never slows a response.
//
// Prompt and completion text are deliberately not part of Record: they may be
// private, so there is nothing to store by accident.
package reqlog

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Record is one request. Pointer fields are nil when unknown, for example
// token counts when a backend omits usage or the client cancelled first.
type Record struct {
	ID               string
	Time             time.Time // when the request arrived
	Model            string
	Backend          string
	Status           int
	Stream           bool
	PromptTokens     *int
	CompletionTokens *int
	TTFT             *time.Duration // time to first token; nil if none was produced
	Total            time.Duration
	TokensPerSec     *float64 // completion tokens over generation time
	Cancelled        bool     // the client went away before the response finished
}

// NewID returns a random 128-bit hex request ID.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return hex.EncodeToString(b[:])
}

// TokensPerSec computes completion tokens per second over the generation
// time (after the first token, since the first token's latency is the
// prompt-processing time). It returns nil when it cannot be computed.
func TokensPerSec(completionTokens int, ttft, total time.Duration) *float64 {
	gen := total - ttft
	if completionTokens <= 0 || gen <= 0 {
		return nil
	}
	v := float64(completionTokens) / gen.Seconds()
	return &v
}
