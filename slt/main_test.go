// Service level tests (SLTs) for infergate, built on go.versusclub.in/arena.
// They build the real binary, run it against real inference backends (no
// fakes) and drive it over HTTP.
//
// Prerequisites: a running Ollama with the test model pulled, and llama.cpp's
// llama-server with a GGUF model (the suite starts llama-server itself).
//
//	ollama pull qwen2.5:0.5b
//	export SLT_LLAMA_GGUF=~/models/qwen2.5-0.5b-instruct-q4_k_m.gguf
//	cd slt && go test ./...
//
// Environment: SLT_OLLAMA_URL (default http://localhost:11434),
// SLT_OLLAMA_MODEL (default qwen2.5:0.5b), SLT_LLAMA_BIN (default
// llama-server), SLT_LLAMA_GGUF (required), SLT_LLAMA_ARGS (extra flags, e.g.
// "--device none" without a GPU), SLT_SD_URL (a running sd-server; image
// generation is skipped without it). The private arena module needs
// GOPRIVATE=go.versusclub.in.
package slt_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.versusclub.in/arena"

	"github.com/shubhamtyagihkt/infergate-lite/slt/harness"
)

var (
	gateway = &harness.Gateway{}
	ollama  = &harness.Ollama{}
	llama   = &harness.LlamaServer{}
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	gateway.Module = filepath.Dir(wd) // slt/ lives in the repository root

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := arena.StartAll(ctx, ollama, llama, gateway); err != nil {
		fmt.Fprintln(os.Stderr, "slt: starting infrastructure:", err)
		return 1
	}
	code := m.Run()
	if err := arena.StopAll(context.Background(), ollama, llama, gateway); err != nil {
		fmt.Fprintln(os.Stderr, "slt: stopping infrastructure:", err)
	}
	return code
}
