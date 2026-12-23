package reqlog

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

const schema = `
CREATE TABLE IF NOT EXISTS requests (
	id                TEXT PRIMARY KEY,
	time_ms           INTEGER NOT NULL,
	model             TEXT NOT NULL,
	backend           TEXT NOT NULL,
	status            INTEGER NOT NULL,
	stream            INTEGER NOT NULL,
	prompt_tokens     INTEGER,
	completion_tokens INTEGER,
	ttft_ms           REAL,
	total_ms          REAL NOT NULL,
	tokens_per_sec    REAL,
	cancelled         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS requests_time ON requests(time_ms);
`

// Store persists records in a SQLite database file.
type Store struct{ db *sql.DB }

// Open opens (creating if needed) the database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	// One writer: the logger has a single goroutine, and SQLite serialises writes anyway.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Insert writes one record.
func (s *Store) Insert(ctx context.Context, r Record) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO requests
		(id, time_ms, model, backend, status, stream, prompt_tokens, completion_tokens,
		 ttft_ms, total_ms, tokens_per_sec, cancelled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Time.UnixMilli(), r.Model, r.Backend, r.Status, boolInt(r.Stream),
		intOrNil(r.PromptTokens), intOrNil(r.CompletionTokens),
		msOrNil(r.TTFT), ms(r.Total), floatOrNil(r.TokensPerSec), boolInt(r.Cancelled))
	return err
}

// List returns up to limit records, newest first.
func (s *Store) List(ctx context.Context, limit int) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, time_ms, model, backend, status, stream,
		prompt_tokens, completion_tokens, ttft_ms, total_ms, tokens_per_sec, cancelled
		FROM requests ORDER BY time_ms DESC, id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var (
			r                  Record
			timeMS             int64
			stream, cancelled  int
			prompt, completion sql.NullInt64
			ttft, tokensPerSec sql.NullFloat64
			totalMS            float64
		)
		if err := rows.Scan(&r.ID, &timeMS, &r.Model, &r.Backend, &r.Status, &stream,
			&prompt, &completion, &ttft, &totalMS, &tokensPerSec, &cancelled); err != nil {
			return nil, err
		}
		r.Time = time.UnixMilli(timeMS)
		r.Stream, r.Cancelled = stream != 0, cancelled != 0
		if prompt.Valid {
			v := int(prompt.Int64)
			r.PromptTokens = &v
		}
		if completion.Valid {
			v := int(completion.Int64)
			r.CompletionTokens = &v
		}
		if ttft.Valid {
			d := time.Duration(ttft.Float64 * float64(time.Millisecond))
			r.TTFT = &d
		}
		r.Total = time.Duration(totalMS * float64(time.Millisecond))
		if tokensPerSec.Valid {
			v := tokensPerSec.Float64
			r.TokensPerSec = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func msOrNil(d *time.Duration) any {
	if d == nil {
		return nil
	}
	return ms(*d)
}

func intOrNil(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func floatOrNil(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}
