package harness

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"go.versusclub.in/arena"
)

// Relay is a transparent TCP relay placed between the gateway and a real
// backend. It forwards bytes untouched and only observes the connection, so
// tests can see what the gateway does to its backend connection: whether it
// is still open and whether the backend is still sending.
type Relay struct {
	// Target returns the backend base URL, resolved when the relay starts.
	Target func() string

	ln        net.Listener
	target    string
	active    atomic.Int64
	fromBack  atomic.Int64
	lastData  atomic.Int64 // unix nanos of the last backend byte
	lastClose atomic.Int64 // unix nanos when the last relayed connection ended
	wg        sync.WaitGroup
}

var _ arena.LifeCycle = (*Relay)(nil)

// Start listens on a free loopback port.
func (r *Relay) Start(context.Context) error {
	u, err := url.Parse(r.Target())
	if err != nil {
		return err
	}
	r.target = u.Host
	r.ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	r.wg.Add(1)
	go r.accept()
	return nil
}

// Stop closes the listener and waits for the connections to end.
func (r *Relay) Stop(context.Context) error {
	err := r.ln.Close()
	r.wg.Wait()
	return err
}

// URL is the base URL to give the gateway instead of the backend's.
func (r *Relay) URL() string { return "http://" + r.ln.Addr().String() }

// Backend is a gateway backend entry that goes through the relay.
func (r *Relay) Backend(name, kind, timeout string) Backend {
	return Backend{Name: name, Kind: kind, URL: r.URL(), Timeout: timeout}
}

// Reset clears the counters; use it as a Stub before a test case.
func (r *Relay) Reset() arena.Stub {
	return arena.StubFunc(func() error {
		r.fromBack.Store(0)
		r.lastData.Store(0)
		r.lastClose.Store(0)
		return nil
	})
}

func (r *Relay) accept() {
	defer r.wg.Done()
	for {
		c, err := r.ln.Accept()
		if err != nil {
			return
		}
		r.wg.Add(1)
		go r.serve(c)
	}
}

func (r *Relay) serve(front net.Conn) {
	defer r.wg.Done()
	back, err := net.Dial("tcp", r.target)
	if err != nil {
		front.Close()
		return
	}
	r.active.Add(1)
	defer func() {
		r.lastClose.Store(time.Now().UnixNano())
		r.active.Add(-1)
	}()

	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(back, front); done <- struct{}{} }()
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := back.Read(buf)
			if n > 0 {
				r.fromBack.Add(int64(n))
				r.lastData.Store(time.Now().UnixNano())
				if _, werr := front.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	<-done // either side closing ends the connection
	front.Close()
	back.Close()
	<-done
}

// AssertBackendIdle asserts that no relayed connection is open and that the
// backend has sent nothing for quiet, i.e. generation is no longer being
// delivered. Wrap it in arena.Try to wait for it to become true.
func (r *Relay) AssertBackendIdle(quiet time.Duration) arena.Assertion {
	return arena.AssertionFunc(func() error {
		if n := r.active.Load(); n != 0 {
			return fmt.Errorf("%d backend connection(s) still open", n)
		}
		if last := r.lastData.Load(); last != 0 {
			if since := time.Since(time.Unix(0, last)); since < quiet {
				return fmt.Errorf("backend sent data %v ago, want quiet for %v", since, quiet)
			}
		}
		return nil
	})
}

// BackendBytes is how many bytes the backend has sent through the relay.
func (r *Relay) BackendBytes() int64 { return r.fromBack.Load() }

// ClosedAt is when the most recent relayed connection ended (zero if none has).
func (r *Relay) ClosedAt() time.Time {
	if n := r.lastClose.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}
