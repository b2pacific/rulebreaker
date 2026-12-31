package store

import (
	"context"
	_ "embed" // for the schema
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Postgres keeps everything in a database.
type Postgres struct {
	pool *pgxpool.Pool
	lock *pgxpool.Conn
}

const lockID = 7_365_201 // any number, the same in every process

// Open connects and creates the tables. The state of the rules lives in one
// process, so a second one on the same database is refused.
func Open(ctx context.Context, url string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	p := &Postgres{pool: pool}
	if p.lock, err = pool.Acquire(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to the database: %w", err)
	}
	var mine bool
	if err = p.lock.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", lockID).Scan(&mine); err == nil && !mine {
		err = errors.New("another rulebreaker uses this database")
	}
	if err == nil {
		_, err = pool.Exec(ctx, schema)
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// Watch returns an error when the connection that holds the lock is gone, as a
// second process can then start. It returns nil when the context ends. Nothing
// else may use that connection: a query that is called off would close it.
func (p *Postgres) Watch(ctx context.Context, every time.Duration) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
		ping, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := p.lock.Ping(ping)
		cancel()
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("lost the database connection that keeps a second rulebreaker away: %w", err)
		}
	}
}

// Close ends all connections and with them the lock.
func (p *Postgres) Close() {
	if p.lock != nil {
		// Closing it for real gives up the lock, returning it to the pool would not.
		_ = p.lock.Hijack().Close(context.Background())
	}
	p.pool.Close()
}

func known(err error) error {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case errors.As(err, &pg) && pg.Code == "23505":
		return ErrExists
	case errors.As(err, &pg) && pg.Code == "23503":
		return ErrNotFound
	}
	return err
}

// rows reads all rows into structs. An empty result is not nil.
func rows[T any](ctx context.Context, p *Postgres, scan func(pgx.CollectableRow) (T, error), sql string, args ...any) ([]T, error) {
	r, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, known(err)
	}
	out, err := pgx.CollectRows(r, scan)
	if out == nil {
		out = []T{}
	}
	return out, known(err)
}

func one[T any](all []T, err error) (T, error) {
	var none T
	if err != nil {
		return none, err
	}
	if len(all) == 0 {
		return none, ErrNotFound
	}
	return all[0], nil
}

// CreateProject implements Store.
func (p *Postgres) CreateProject(ctx context.Context, x Project) error {
	_, err := p.pool.Exec(ctx, "INSERT INTO projects (id, name, created, webhook, secret) VALUES ($1, $2, $3, $4, $5)", x.ID, x.Name, x.Created, x.Webhook, x.Secret)
	return known(err)
}

const projectColumns = "SELECT id, name, created, live, silent, webhook, secret FROM projects "

func scanProject(r pgx.CollectableRow) (x Project, err error) {
	err = r.Scan(&x.ID, &x.Name, &x.Created, &x.Live, &x.Silent, &x.Webhook, &x.Secret)
	return x, err
}

// Projects implements Store.
func (p *Postgres) Projects(ctx context.Context) ([]Project, error) {
	return rows(ctx, p, scanProject, projectColumns+"ORDER BY created, id")
}

// Project implements Store.
func (p *Postgres) Project(ctx context.Context, id string) (Project, error) {
	return one(rows(ctx, p, scanProject, projectColumns+"WHERE id = $1", id))
}

// UpdateProject implements Store.
func (p *Postgres) UpdateProject(ctx context.Context, x Project, e Entry) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE projects SET live = $2, silent = $3, webhook = $4, secret = $5 WHERE id = $1", x.ID, x.Live, x.Silent, x.Webhook, x.Secret)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO log (project, at, who, what) VALUES ($1, $2, $3, $4)", x.ID, e.At, e.Who, e.What)
		}
		return err
	})
}

// AddVersion implements Store.
func (p *Postgres) AddVersion(ctx context.Context, project string, v Version) (Version, error) {
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// The lock on the project keeps the numbers without gaps.
		if err := tx.QueryRow(ctx, "SELECT 1 FROM projects WHERE id = $1 FOR UPDATE", project).Scan(new(int)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO versions (project, number, source, note, author, created)
			SELECT $1, coalesce(max(number), 0) + 1, $2, $3, $4, $5 FROM versions WHERE project = $1 RETURNING number`,
			project, v.Source, v.Note, v.Author, v.Created).Scan(&v.Number)
	})
	return v, known(err)
}

const versionColumns = "SELECT number, source, note, author, created, approver, approved FROM versions WHERE project = $1 "

func scanVersion(r pgx.CollectableRow) (v Version, err error) {
	err = r.Scan(&v.Number, &v.Source, &v.Note, &v.Author, &v.Created, &v.Approver, &v.Approved)
	return v, err
}

// Versions implements Store.
func (p *Postgres) Versions(ctx context.Context, project string) ([]Version, error) {
	if _, err := p.Project(ctx, project); err != nil {
		return nil, err
	}
	return rows(ctx, p, scanVersion, versionColumns+"ORDER BY number DESC", project)
}

// Version implements Store.
func (p *Postgres) Version(ctx context.Context, project string, number int) (Version, error) {
	return one(rows(ctx, p, scanVersion, versionColumns+"AND number = $2", project, number))
}

// Approve implements Store.
func (p *Postgres) Approve(ctx context.Context, project string, number int, by string, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE versions SET approver = CASE WHEN approved IS NULL THEN $3 ELSE approver END,
		approved = coalesce(approved, $4) WHERE project = $1 AND number = $2`, project, number, by, at)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// AddEvent implements Store.
func (p *Postgres) AddEvent(ctx context.Context, project string, e Event, message json.RawMessage) (seq int64, err error) {
	var id *string
	if e.ID != "" {
		id = &e.ID
	}
	if e.Outcomes == nil {
		e.Outcomes = []string{}
	}
	// One statement, so both rows are written or none.
	err = p.pool.QueryRow(ctx, `WITH m AS (INSERT INTO messages (project, body) SELECT $1, $10::jsonb WHERE $10::jsonb IS NOT NULL)
		INSERT INTO events (project, id, at, body, version, decision, silent, watched, outcomes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING seq`,
		project, id, e.At, e.Body, e.Version, e.Decision, e.Silent, optional(e.Watched), e.Outcomes, optional(message)).Scan(&seq)
	return seq, known(err)
}

func optional(b json.RawMessage) any {
	if b == nil {
		return nil
	}
	return b
}

const eventColumns = "SELECT seq, coalesce(id, ''), at, body, version, decision, silent, watched, outcomes FROM events WHERE project = $1 "

func scanEvent(r pgx.CollectableRow) (e Event, err error) {
	err = r.Scan(&e.Seq, &e.ID, &e.At, &e.Body, &e.Version, &e.Decision, &e.Silent, &e.Watched, &e.Outcomes)
	return e, err
}

// EventByID implements Store.
func (p *Postgres) EventByID(ctx context.Context, project, id string) (Event, error) {
	return one(rows(ctx, p, scanEvent, eventColumns+"AND id = $2", project, id))
}

// Events implements Store.
func (p *Postgres) Events(ctx context.Context, project string, f Filter) ([]Event, error) {
	return rows(ctx, p, scanEvent, eventColumns+"AND ($2 = 0 OR seq < $2) AND ($3 = '' OR $3 = ANY(outcomes)) ORDER BY seq DESC LIMIT $4", project, f.Before, f.Outcome, f.Limit)
}

// Each implements Store. It reads in pages, so that a slow reader holds no
// connection.
func (p *Postgres) Each(ctx context.Context, project string, from, to time.Time, f func(Event) error) error {
	at, seq := from, int64(-1)
	for {
		page, err := rows(ctx, p, scanEvent, eventColumns+"AND (at, seq) > ($2, $3) AND at < $4 ORDER BY at, seq LIMIT 5000", project, at, seq, to)
		if err != nil || len(page) == 0 {
			return err
		}
		for _, e := range page {
			if err := f(e); err != nil {
				return err
			}
		}
		at, seq = page[len(page)-1].At, page[len(page)-1].Seq
	}
}

// Waiting implements Store.
func (p *Postgres) Waiting(ctx context.Context, now time.Time) ([]string, error) {
	return rows(ctx, p, pgx.RowTo[string], "SELECT id FROM projects p WHERE EXISTS (SELECT FROM messages WHERE project = p.id AND due <= $1) ORDER BY id", now)
}

// Due implements Store.
func (p *Postgres) Due(ctx context.Context, project string, now, until time.Time, limit int) ([]Message, error) {
	out, err := rows(ctx, p, func(r pgx.CollectableRow) (m Message, err error) {
		err = r.Scan(&m.ID, &m.Project, &m.Body, &m.Attempts)
		return m, err
	}, `UPDATE messages SET due = $2, attempts = attempts + 1 WHERE id IN
		(SELECT id FROM messages WHERE project = $4 AND due <= $1 ORDER BY due, id LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING id, project, body, attempts`, now, until, limit, project)
	slices.SortFunc(out, func(a, b Message) int { return int(a.ID - b.ID) })
	return out, err
}

// Delivered implements Store.
func (p *Postgres) Delivered(ctx context.Context, id int64) error {
	_, err := p.pool.Exec(ctx, "DELETE FROM messages WHERE id = $1", id)
	return err
}

// Failed implements Store.
func (p *Postgres) Failed(ctx context.Context, id int64, next *time.Time, why string) error {
	if next != nil {
		_, err := p.pool.Exec(ctx, "UPDATE messages SET due = $2 WHERE id = $1", id, *next)
		return err
	}
	_, err := p.pool.Exec(ctx, `WITH gone AS (DELETE FROM messages WHERE id = $1 RETURNING project)
		INSERT INTO log (project, at, who, what) SELECT project, now(), 'webhook', $2 FROM gone`, id, "gave up on a message: "+why)
	return err
}

// Log implements Store.
func (p *Postgres) Log(ctx context.Context, project string, limit int) ([]Entry, error) {
	if _, err := p.Project(ctx, project); err != nil {
		return nil, err
	}
	return rows(ctx, p, func(r pgx.CollectableRow) (e Entry, err error) {
		err = r.Scan(&e.At, &e.Who, &e.What)
		return e, err
	}, "SELECT at, who, what FROM log WHERE project = $1 ORDER BY seq DESC LIMIT $2", project, limit)
}
