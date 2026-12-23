package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"go.versusclub.in/arena"
)

// LlamaServer is a real llama.cpp `llama-server` process, started once for the
// whole suite on a free port. Configure it with:
//
//	SLT_LLAMA_BIN   the llama-server binary (default "llama-server" from PATH)
//	SLT_LLAMA_GGUF  path to the GGUF model file (required)
//	SLT_LLAMA_ARGS  extra flags, e.g. "--device none" on a machine without a GPU
type LlamaServer struct {
	addr string
	cmd  *exec.Cmd
	logs bytes.Buffer
	done chan struct{}
}

var _ arena.LifeCycle = (*LlamaServer)(nil)

// URL is the server's base URL.
func (l *LlamaServer) URL() string { return "http://" + l.addr }

// Backend is the gateway backend entry for this server.
func (l *LlamaServer) Backend(name, timeout string) Backend {
	return Backend{Name: name, Kind: "llamacpp", URL: l.URL(), Timeout: timeout}
}

// Start launches llama-server and waits until it reports healthy.
func (l *LlamaServer) Start(ctx context.Context) error {
	gguf := os.Getenv("SLT_LLAMA_GGUF")
	if gguf == "" {
		return errors.New("SLT_LLAMA_GGUF is not set: point it at a GGUF model file (see the Service level tests section of README.md)")
	}
	if _, err := os.Stat(gguf); err != nil {
		return fmt.Errorf("SLT_LLAMA_GGUF: %w", err)
	}
	bin := envOr("SLT_LLAMA_BIN", "llama-server")
	path, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("llama-server not found (%q): install llama.cpp or set SLT_LLAMA_BIN: %w", bin, err)
	}
	addr, err := freeAddr()
	if err != nil {
		return err
	}
	host, port, _ := strings.Cut(addr, ":")
	args := []string{"-m", gguf, "--host", host, "--port", port, "-c", "2048", "-np", "1"}
	args = append(args, strings.Fields(os.Getenv("SLT_LLAMA_ARGS"))...)

	l.addr = addr
	l.done = make(chan struct{})
	l.cmd = exec.Command(path, args...)
	l.cmd.Stdout, l.cmd.Stderr = &l.logs, &l.logs
	if err := l.cmd.Start(); err != nil {
		return err
	}
	go func() { _ = l.cmd.Wait(); close(l.done) }()

	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-l.done:
			return fmt.Errorf("llama-server exited during startup:\n%s", tail(l.logs.String(), 3000))
		case <-ctx.Done():
			_ = l.Stop(context.Background())
			return ctx.Err()
		default:
		}
		if resp, err := http.Get(l.URL() + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = l.Stop(context.Background())
	return fmt.Errorf("llama-server was not healthy within 2m:\n%s", tail(l.logs.String(), 3000))
}

// Stop terminates the server.
func (l *LlamaServer) Stop(context.Context) error {
	if l.cmd == nil || l.cmd.Process == nil {
		return nil
	}
	select {
	case <-l.done:
		return nil
	default:
	}
	_ = l.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-l.done:
	case <-time.After(10 * time.Second):
		_ = l.cmd.Process.Kill()
		<-l.done
	}
	return nil
}

// Processing reports whether any slot is generating, from /slots.
func (l *LlamaServer) Processing() (bool, error) {
	resp, err := http.Get(l.URL() + "/slots")
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, err
	}
	var slots []struct {
		IsProcessing bool `json:"is_processing"`
	}
	if err := json.Unmarshal(body, &slots); err != nil {
		return false, fmt.Errorf("llama-server /slots: %w: %s", err, tail(string(body), 200))
	}
	for _, s := range slots {
		if s.IsProcessing {
			return true, nil
		}
	}
	return false, nil
}

// AssertIdle asserts the server is not generating. Wrap it in arena.Try to
// wait for generation to stop.
func (l *LlamaServer) AssertIdle() arena.Assertion {
	return arena.AssertionFunc(func() error {
		busy, err := l.Processing()
		if err != nil {
			return err
		}
		if busy {
			return errors.New("llama-server is still generating")
		}
		return nil
	})
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}
