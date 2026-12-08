package store

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

//go:embed cache_migrations/*.sql
var cacheMigrationsFS embed.FS

type sqlMigration struct {
	version int
	name    string
	sql     string
}

func applyMigrations(ctx context.Context, writer *sql.DB) error {
	return applyMigrationsFromFS(ctx, writer, migrationsFS, "migrations")
}

func applyCacheMigrations(ctx context.Context, writer *sql.DB) error {
	return applyMigrationsFromFS(ctx, writer, cacheMigrationsFS, "cache_migrations")
}

func applyMigrationsFromFS(ctx context.Context, writer *sql.DB, fsys fs.FS, dir string) error {
	migs, err := loadMigrations(fsys, dir)
	if err != nil {
		return err
	}
	if len(migs) == 0 {
		return nil
	}

	var current int
	if err := writer.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}

	latest := migs[len(migs)-1].version
	if current > latest {
		return fmt.Errorf("store: database schema version %d is newer than supported version %d", current, latest)
	}

	for _, mig := range migs {
		if mig.version <= current {
			continue
		}
		tx, err := writer.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin migration %d (%s): %w", mig.version, mig.name, err)
		}
		if _, err := tx.ExecContext(ctx, mig.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: exec migration %d (%s): %w", mig.version, mig.name, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", mig.version)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: set schema version %d: %w", mig.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %d (%s): %w", mig.version, mig.name, err)
		}
	}
	return nil
}

func loadMigrations(fsys fs.FS, dir string) ([]sqlMigration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("store: read migrations dir %q: %w", dir, err)
	}

	var migs []sqlMigration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		ver, err := parseMigrationVersion(entry.Name())
		if err != nil {
			return nil, err
		}
		raw, err := fs.ReadFile(fsys, dir+"/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("store: read migration %q: %w", entry.Name(), err)
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			return nil, fmt.Errorf("store: migration %q is empty", entry.Name())
		}
		migs = append(migs, sqlMigration{
			version: ver,
			name:    entry.Name(),
			sql:     text,
		})
	}

	slices.SortFunc(migs, func(a, b sqlMigration) int {
		return cmp.Compare(a.version, b.version)
	})

	for i, mig := range migs {
		expected := i + 1
		if mig.version != expected {
			return nil, fmt.Errorf("store: migration %q has version %d, expected sequential version %d", mig.name, mig.version, expected)
		}
	}
	return migs, nil
}

func parseMigrationVersion(name string) (int, error) {
	prefix, _, ok := strings.Cut(name, "_")
	if !ok || prefix == "" {
		return 0, fmt.Errorf("store: invalid migration filename %q (expected NNNN_name.sql)", name)
	}
	ver, err := strconv.Atoi(prefix)
	if err != nil || ver < 1 {
		return 0, fmt.Errorf("store: invalid migration version in %q", name)
	}
	return ver, nil
}
