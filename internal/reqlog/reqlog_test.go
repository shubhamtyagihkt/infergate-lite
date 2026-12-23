package reqlog

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"
)

func openStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func ptr[T any](v T) *T { return &v }

func TestStoreRoundTrip(t *testing.T) {
	s, _ := openStore(t)
	ctx := context.Background()
	full := Record{
		ID: "a", Time: time.UnixMilli(1_700_000_000_000), Model: "m", Backend: "ollama",
		Status: 200, Stream: true, PromptTokens: ptr(12), CompletionTokens: ptr(34),
		TTFT: ptr(250 * time.Millisecond), Total: 2 * time.Second,
		TokensPerSec: ptr(19.5), Cancelled: false,
	}
	sparse := Record{ID: "b", Time: time.UnixMilli(1_700_000_001_000), Model: "m", Backend: "ollama",
		Status: 502, Total: 5 * time.Millisecond, Cancelled: true}
	for _, r := range []Record{full, sparse} {
		if err := s.Insert(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "a" { // newest first
		t.Fatalf("list = %+v", got)
	}
	if !reflect.DeepEqual(got[1], full) {
		t.Errorf("full record round trip:\n got %+v\nwant %+v", got[1], full)
	}
	if !reflect.DeepEqual(got[0], sparse) {
		t.Errorf("sparse record round trip (nil fields must stay nil):\n got %+v\nwant %+v", got[0], sparse)
	}
}

func TestDuplicateIDRejected(t *testing.T) {
	s, _ := openStore(t)
	r := Record{ID: "dup", Time: time.Now(), Model: "m", Backend: "b", Status: 200}
	if err := s.Insert(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err := s.Insert(context.Background(), r); err == nil {
		t.Error("second insert with the same ID should fail")
	}
}

// The schema is the privacy guarantee: no column can hold prompt or
// completion text.
func TestSchemaHasNoContentColumns(t *testing.T) {
	_, path := openStore(t)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM pragma_table_info('requests')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	sort.Strings(cols)
	want := []string{"backend", "cancelled", "completion_tokens", "id", "model", "prompt_tokens",
		"status", "stream", "time_ms", "tokens_per_sec", "total_ms", "ttft_ms"}
	if !reflect.DeepEqual(cols, want) {
		t.Errorf("columns = %v, want %v", cols, want)
	}
}

func TestReopenKeepsRows(t *testing.T) {
	s, path := openStore(t)
	if err := s.Insert(context.Background(), Record{ID: "x", Time: time.Now(), Model: "m", Backend: "b", Status: 200}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.List(context.Background(), 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("after reopen: %v, %v", got, err)
	}
}

func TestTokensPerSec(t *testing.T) {
	if v := TokensPerSec(50, time.Second, 6*time.Second); v == nil || *v != 10 {
		t.Errorf("got %v, want 10", v)
	}
	for _, c := range []struct {
		n         int
		ttft, tot time.Duration
	}{{0, 0, time.Second}, {10, time.Second, time.Second}, {10, 2 * time.Second, time.Second}} {
		if v := TokensPerSec(c.n, c.ttft, c.tot); v != nil {
			t.Errorf("TokensPerSec(%d,%v,%v) = %v, want nil", c.n, c.ttft, c.tot, *v)
		}
	}
}

func TestNewIDUnique(t *testing.T) {
	a, b := NewID(), NewID()
	if len(a) != 32 || a == b {
		t.Errorf("ids %q %q", a, b)
	}
}

func TestLoggerWritesAndDrainsOnClose(t *testing.T) {
	s, _ := openStore(t)
	l := NewLogger(s, 100)
	for i := 0; i < 50; i++ {
		l.Log(Record{ID: NewID(), Time: time.Now(), Model: "m", Backend: "b", Status: 200})
	}
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := s.List(context.Background(), 100)
	if len(got) != 50 || l.Dropped() != 0 || l.Failed() != 0 {
		t.Errorf("rows=%d dropped=%d failed=%d", len(got), l.Dropped(), l.Failed())
	}
}

// blockingSink holds every Insert until released, to fill the buffer.
type blockingSink struct {
	release chan struct{}
	mu      sync.Mutex
	n       int
}

func (b *blockingSink) Insert(context.Context, Record) error {
	<-b.release
	b.mu.Lock()
	b.n++
	b.mu.Unlock()
	return nil
}

func TestLoggerNeverBlocksWhenFull(t *testing.T) {
	sink := &blockingSink{release: make(chan struct{})}
	l := NewLogger(sink, 2)

	finished := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ { // far more than the buffer holds
			l.Log(Record{ID: NewID()})
		}
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Log blocked on a full buffer")
	}
	if l.Dropped() < 90 {
		t.Errorf("dropped = %d, want most of 100", l.Dropped())
	}
	close(sink.release)
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLogAfterCloseIsDroppedNotPanic(t *testing.T) {
	s, _ := openStore(t)
	l := NewLogger(s, 4)
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	l.Log(Record{ID: "late"})
	if l.Dropped() != 1 {
		t.Errorf("dropped = %d", l.Dropped())
	}
	// Close is idempotent.
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCloseHonoursContext(t *testing.T) {
	sink := &blockingSink{release: make(chan struct{})}
	l := NewLogger(sink, 4)
	l.Log(Record{ID: "stuck"})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := l.Close(ctx); err == nil {
		t.Error("Close should return the context error while the sink is stuck")
	}
	close(sink.release)
}

func TestConcurrentLogAndClose(t *testing.T) {
	s, _ := openStore(t)
	l := NewLogger(s, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				l.Log(Record{ID: NewID(), Time: time.Now(), Model: "m", Backend: "b", Status: 200})
			}
		}()
	}
	_ = l.Close(context.Background())
	wg.Wait()
}
