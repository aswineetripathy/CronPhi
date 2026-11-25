// Package db owns the PostgreSQL pool, migrations and transaction helper.
package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/aswineetripathy/cronphi/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
)

// DB wraps the pool so modules can run typed queries and transactions.
type DB struct {
	Pool *pgxpool.Pool
}

func Open(ctx context.Context, url string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
		// Decode timestamptz as UTC regardless of the host's local zone (all API times are UTC).
		c.TypeMap().RegisterType(&pgtype.Type{
			Name: "timestamptz", OID: pgtype.TimestamptzOID,
			Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
		})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &DB{Pool: pool}, nil
}

func (d *DB) Close() { d.Pool.Close() }

// Q returns non-transactional queries.
func (d *DB) Q() *dbgen.Queries { return dbgen.New(d.Pool) }

// Tx runs fn in one READ COMMITTED transaction; it commits when fn returns nil and rolls back otherwise.
func (d *DB) Tx(ctx context.Context, fn func(q *dbgen.Queries) error) error {
	tx, err := d.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // no-op after commit
	if err := fn(dbgen.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Migrate runs goose against the embedded migrations. command is "up", "down", "status" or "version".
func Migrate(ctx context.Context, d *DB, command string) error {
	sub, err := fs.Sub(db.Migrations, "migrations")
	if err != nil {
		return err
	}
	sqldb := stdlib.OpenDBFromPool(d.Pool)
	defer sqldb.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqldb, sub)
	if err != nil {
		return err
	}
	switch command {
	case "up":
		_, err = provider.Up(ctx)
	case "down":
		_, err = provider.Down(ctx)
	case "status", "version":
		var v int64
		v, err = provider.GetDBVersion(ctx)
		if err == nil {
			fmt.Printf("database schema version: %d\n", v)
		}
	default:
		err = fmt.Errorf("unknown migrate command %q (use up, down, status)", command)
	}
	return err
}

// Postgres error helpers.

func IsNotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func pgCode(err error) (string, string) {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code, pe.ConstraintName
	}
	return "", ""
}

// IsUniqueViolation reports a unique violation, optionally on a specific constraint/index.
func IsUniqueViolation(err error, constraint ...string) bool {
	code, c := pgCode(err)
	if code != "23505" {
		return false
	}
	if len(constraint) == 0 {
		return true
	}
	for _, want := range constraint {
		if c == want {
			return true
		}
	}
	return false
}

func IsForeignKeyViolation(err error) bool { code, _ := pgCode(err); return code == "23503" }
func IsCheckViolation(err error) bool      { code, _ := pgCode(err); return code == "23514" }

// ConstraintName returns the violated constraint, if any.
func ConstraintName(err error) string { _, c := pgCode(err); return c }
