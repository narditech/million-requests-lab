package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/narditech/million-requests-lab/internal/event"
)

// The primary key is what makes a duplicate harmless, in every cloud.
const schema = `
CREATE TABLE IF NOT EXISTS events (
	id           text PRIMARY KEY,
	account      text        NOT NULL,
	amount_cents bigint      NOT NULL CHECK (amount_cents > 0),
	accepted_at  timestamptz NOT NULL,
	stored_at    timestamptz NOT NULL
)`

const insert = `
INSERT INTO events (id, account, amount_cents, accepted_at, stored_at)
SELECT * FROM unnest($1::text[], $2::text[], $3::bigint[], $4::timestamptz[], $5::timestamptz[])
ON CONFLICT (id) DO NOTHING`

// Postgres is the local adapter.
type Postgres struct{ pool *pgxpool.Pool }

// NewPostgres connects and creates the table if it is not there yet.
func NewPostgres(ctx context.Context, url string, conns int32) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = conns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	// The API and the workers start together, so only one may create the table.
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(4711)"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

// Close releases the connections.
func (p *Postgres) Close() { p.pool.Close() }

// Insert implements Store.
func (p *Postgres) Insert(ctx context.Context, batch []event.Event) (int, error) {
	n := len(batch)
	ids, accounts := make([]string, n), make([]string, n)
	amounts := make([]int64, n)
	accepted, stored := make([]time.Time, n), make([]time.Time, n)
	now := time.Now()
	for i, e := range batch {
		ids[i], accounts[i], amounts[i], accepted[i], stored[i] = e.ID, e.Account, e.AmountCents, e.AcceptedAt, now
	}
	tag, err := p.pool.Exec(ctx, insert, ids, accounts, amounts, accepted, stored)
	if err != nil {
		return 0, fmt.Errorf("insert: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// Row is what verify needs from each stored event.
type Row struct {
	ID          string
	AmountCents int64
	AcceptedAt  time.Time
	StoredAt    time.Time
}

// Scan calls fn for every event whose id starts with prefix.
func (p *Postgres) Scan(ctx context.Context, prefix string, fn func(Row) error) error {
	rows, err := p.pool.Query(ctx,
		`SELECT id, amount_cents, accepted_at, stored_at FROM events WHERE starts_with(id, $1)`, prefix)
	if err != nil {
		return err
	}
	var r Row
	_, err = pgx.ForEachRow(rows, []any{&r.ID, &r.AmountCents, &r.AcceptedAt, &r.StoredAt}, func() error { return fn(r) })
	return err
}
