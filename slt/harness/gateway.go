// Package harness holds the infrastructure of the infergate service level
// tests (SLTs): the real infergate binary and the real inference backends it
// talks to. Every piece implements arena.LifeCycle, so TestMain starts them
// with arena.StartAll and stops them with arena.StopAll.
package harness

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.versusclub.in/arena"
	"go.versusclub.in/arena/pkg/arenahttp"
	"go.versusclub.in/arena/pkg/arenasqlite"
	_ "modernc.org/sqlite" // driver for the request log
)

// Backend is one backend entry of the generated gateway config.
type Backend struct {
	Name    string
	Kind    string // "ollama", "llamacpp" or "sdcpp"
	URL     string
	Timeout string // e.g. "30s"; "" uses the gateway default
}

// Config is the gateway config for one test case. Models maps a public model
// name to a backend name.
type Config struct {
	Backends []Backend
	Models   map[string]string
}

func (c Config) yaml(listen, logDB string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "listen: %q\nlog_db: %q\nbackends:\n", listen, logDB)
	for _, be := range c.Backends {
		fmt.Fprintf(&b, "  %s:\n    kind: %s\n    base_url: %q\n", be.Name, be.Kind, be.URL)
		if be.Timeout != "" {
			fmt.Fprintf(&b, "    timeout: %s\n", be.Timeout)
		}
	}
	b.WriteString("models:\n")
	names := make([]string, 0, len(c.Models))
	for m := range c.Models {
		names = append(names, m)
	}
	sort.Strings(names)
	for _, m := range names {
		fmt.Fprintf(&b, "  %q: {backend: %s}\n", m, c.Models[m])
	}
	return b.String()
}

// Gateway builds the real infergate binary once (Start) and runs one instance
// of it per test case: a stub launches it with a config (Launch), the action
// talks to it through Client, and a cleaner stops it (Stop).
type Gateway struct {
	// Module is the repository root (holds the main go.mod).
	Module string

	tmp string
	bin string
	db  *arenasqlite.DB

	mu   sync.Mutex
	proc *process
}

var _ arena.LifeCycle = (*Gateway)(nil)

// Start builds ./cmd/infergate.
func (g *Gateway) Start(ctx context.Context) error {
	tmp, err := os.MkdirTemp("", "infergate-slt-*")
	if err != nil {
		return err
	}
	g.tmp = tmp
	g.bin = filepath.Join(tmp, "infergate")
	sqlDB, err := sql.Open("sqlite", "file:"+g.LogPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	sqlDB.SetMaxIdleConns(0)
	g.db = arenasqlite.Wrap(sqlDB)
	cmd := exec.CommandContext(ctx, "go", "build", "-o", g.bin, "./cmd/infergate")
	cmd.Dir = g.Module
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("building infergate: %v\n%s", err, out)
	}
	return nil
}

// Stop stops a still-running instance and removes the binary.
func (g *Gateway) Stop(context.Context) error {
	_ = g.StopInstance()
	if g.db != nil {
		_ = g.db.Close()
	}
	if g.tmp != "" {
		return os.RemoveAll(g.tmp)
	}
	return nil
}

// LogPath is the SQLite file the gateway writes its request log to. Each
// Launch starts with it empty.
func (g *Gateway) LogPath() string { return filepath.Join(g.tmp, "requests.db") }

// DB gives access to the request log for assertions. Reads open a fresh
// connection each time, so they see the file of the current instance.
func (g *Gateway) DB() *arenasqlite.DB { return g.db }

// Launch is an arena Stub that starts an instance with cfg on a free port and
// waits until it accepts connections.
func (g *Gateway) Launch(cfg Config) arena.Stub {
	return arena.StubFunc(func() error { return g.launch(cfg) })
}

// Cleaner is an arena Cleaner that stops the instance Launch started.
func (g *Gateway) Cleaner() arena.Cleaner {
	return arena.CleanerFunc(g.StopInstance)
}

// Client returns an HTTP client for the running instance.
func (g *Gateway) Client() *arenahttp.Client {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.proc == nil {
		return arenahttp.NewClient("http://gateway-not-launched.invalid")
	}
	return arenahttp.NewClient("http://" + g.proc.addr)
}

// Logs returns what the running (or last) instance wrote to stderr.
func (g *Gateway) Logs() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.proc == nil {
		return ""
	}
	return g.proc.stderr.String()
}

type process struct {
	cmd    *exec.Cmd
	addr   string
	stderr *syncBuffer
	done   chan struct{}
}

func (g *Gateway) launch(cfg Config) error {
	if err := g.StopInstance(); err != nil {
		return err
	}
	addr, err := freeAddr()
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(g.tmp, "config.yaml")
	// Start every instance with an empty request log.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(g.LogPath() + suffix)
	}
	if err := os.WriteFile(cfgPath, []byte(cfg.yaml(addr, g.LogPath())), 0o600); err != nil {
		return err
	}
	p := &process{addr: addr, stderr: &syncBuffer{}, done: make(chan struct{})}
	p.cmd = exec.Command(g.bin, "-config", cfgPath)
	p.cmd.Stderr = p.stderr
	if err := p.cmd.Start(); err != nil {
		return err
	}
	go func() { _ = p.cmd.Wait(); close(p.done) }()

	g.mu.Lock()
	g.proc = p
	g.mu.Unlock()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-p.done:
			return fmt.Errorf("infergate exited during startup:\n%s", p.stderr)
		default:
		}
		if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			c.Close()
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("infergate did not listen on %s within 10s:\n%s", addr, p.stderr)
}

// StopInstance stops the running instance with SIGINT (graceful shutdown),
// killing it if it does not exit. It is a no-op when none is running.
func (g *Gateway) StopInstance() error {
	g.mu.Lock()
	p := g.proc
	g.mu.Unlock()
	if p == nil {
		return nil
	}
	select {
	case <-p.done:
		return nil
	default:
	}
	_ = p.cmd.Process.Signal(syscall.SIGINT)
	select {
	case <-p.done:
	case <-time.After(15 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		return errors.New("infergate did not shut down within 15s and was killed")
	}
	return nil
}

// ClosedAddr returns a loopback address nothing listens on, for backend-down
// tests.
func ClosedAddr() (string, error) { return freeAddr() }

func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func jsonBody(body any) ([]byte, error) {
	switch b := body.(type) {
	case string:
		return []byte(b), nil
	case []byte:
		return b, nil
	default:
		return json.Marshal(b)
	}
}
