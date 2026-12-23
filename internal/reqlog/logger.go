package reqlog

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// Sink stores records. *Store implements it.
type Sink interface {
	Insert(ctx context.Context, r Record) error
}

// Logger accepts records without ever blocking the caller: they go into a
// buffered channel and a single background goroutine writes them to the Sink.
// If the buffer is full the record is dropped and counted, because delaying a
// response to log it would be the wrong trade.
type Logger struct {
	sink    Sink
	ch      chan Record
	done    chan struct{}
	mu      sync.RWMutex // guards closed and closing ch against concurrent Log
	closed  bool
	dropped atomic.Int64
	failed  atomic.Int64
}

// NewLogger starts the background writer with room for buffer records.
func NewLogger(sink Sink, buffer int) *Logger {
	if buffer < 1 {
		buffer = 1
	}
	l := &Logger{sink: sink, ch: make(chan Record, buffer), done: make(chan struct{})}
	go l.run()
	return l
}

// Log queues a record. It never blocks. Records logged after Close are dropped.
func (l *Logger) Log(r Record) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.closed {
		l.dropped.Add(1)
		return
	}
	select {
	case l.ch <- r:
	default:
		l.dropped.Add(1)
	}
}

// Dropped is how many records were discarded because the buffer was full or
// the logger was closed.
func (l *Logger) Dropped() int64 { return l.dropped.Load() }

// Failed is how many records the sink failed to store.
func (l *Logger) Failed() int64 { return l.failed.Load() }

// Close stops accepting records, writes what is still queued and waits for the
// writer to finish or for ctx to end, whichever comes first.
func (l *Logger) Close(ctx context.Context) error {
	l.mu.Lock()
	if !l.closed {
		l.closed = true
		close(l.ch)
	}
	l.mu.Unlock()
	select {
	case <-l.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Logger) run() {
	defer close(l.done)
	for r := range l.ch {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := l.sink.Insert(ctx, r); err != nil {
			l.failed.Add(1)
			log.Printf("reqlog: insert %s: %v", r.ID, err)
		}
		cancel()
	}
}
