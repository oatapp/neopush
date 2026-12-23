package storage

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.up.sql
var embeddedMigrations embed.FS

// Migration describes a single embedded SQL schema migration.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// ListEmbeddedMigrations returns all embedded *.up.sql migrations sorted by version ascending.
func ListEmbeddedMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(embeddedMigrations, "migrations")
	if err != nil {
		return nil, fmt.Errorf("storage: read embedded migrations: %w", err)
	}
	var out []Migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		verStr, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			return nil, fmt.Errorf("storage: invalid migration filename %q", e.Name())
		}
		ver, err := strconv.Atoi(verStr)
		if err != nil || ver <= 0 {
			return nil, fmt.Errorf("storage: parse migration version %q: %w", e.Name(), err)
		}
		raw, err := embeddedMigrations.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("storage: read migration %s: %w", e.Name(), err)
		}
		out = append(out, Migration{Version: ver, Name: e.Name(), SQL: string(raw)})
	}
	slices.SortFunc(out, func(a, b Migration) int { return a.Version - b.Version })
	return out, nil
}

// ExpectedSchemaVersion returns the highest embedded migration version.
func ExpectedSchemaVersion() (int, error) {
	migs, err := ListEmbeddedMigrations()
	if err != nil {
		return 0, err
	}
	if len(migs) == 0 {
		return 0, nil
	}
	return migs[len(migs)-1].Version, nil
}

// MigrateUp applies all pending embedded SQL migrations inside a PostgreSQL advisory lock.
func MigrateUp(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	migs, err := ListEmbeddedMigrations()
	if err != nil {
		return 0, err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: acquire migration conn: %w", err)
	}
	defer conn.Release()

	// Advisory lock prevents concurrent replicas from racing on DDL migrations.
	const migrateLockID int64 = 0x4E504D4947 // "NPMIG"
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockID); err != nil {
		return 0, fmt.Errorf("storage: acquire migration advisory lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrateLockID)
	}()

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INT PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`); err != nil {
		return 0, fmt.Errorf("storage: ensure schema_migrations table: %w", err)
	}

	applied := make(map[int]bool)
	rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return 0, fmt.Errorf("storage: query schema_migrations: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return 0, err
		}
		applied[v] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	// Handle legacy docker-entrypoint-initdb databases where 000001 was applied before schema_migrations existed.
	if len(applied) == 0 {
		var appsExists bool
		if err := conn.QueryRow(ctx, `SELECT to_regclass('public.apps') IS NOT NULL`).Scan(&appsExists); err == nil && appsExists {
			if _, err := conn.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES (1, '000001_init_schema.up.sql') ON CONFLICT DO NOTHING`); err != nil {
				return 0, fmt.Errorf("storage: baseline v1 migration: %w", err)
			}
			applied[1] = true
		}
	}

	count := 0
	for _, m := range migs {
		if applied[m.Version] {
			continue
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return count, fmt.Errorf("storage: begin migration v%d: %w", m.Version, err)
		}
		if _, err := tx.Exec(ctx, m.SQL); err != nil {
			_ = tx.Rollback(ctx)
			return count, fmt.Errorf("storage: exec migration v%d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, m.Version, m.Name); err != nil {
			_ = tx.Rollback(ctx)
			return count, fmt.Errorf("storage: record migration v%d: %w", m.Version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return count, fmt.Errorf("storage: commit migration v%d: %w", m.Version, err)
		}
		slog.InfoContext(ctx, "applied database migration", "version", m.Version, "name", m.Name)
		count++
	}
	return count, nil
}

// SchemaVersion returns the highest applied migration version in PostgreSQL (0 if uninitialized).
func SchemaVersion(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return 0, fmt.Errorf("storage: check schema_migrations table: %w", err)
	}
	if !exists {
		return 0, nil
	}
	var ver int
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&ver); err != nil {
		return 0, fmt.Errorf("storage: read schema version: %w", err)
	}
	return ver, nil
}

// VerifySchemaVersion ensures the connected PostgreSQL database matches the expected embedded migration version.
func VerifySchemaVersion(ctx context.Context, pool *pgxpool.Pool) error {
	want, err := ExpectedSchemaVersion()
	if err != nil {
		return err
	}
	got, err := SchemaVersion(ctx, pool)
	if err != nil {
		return err
	}
	if got < want {
		return fmt.Errorf("storage: database schema version %d is behind expected %d (run 'neopush migrate up')", got, want)
	}
	return nil
}
