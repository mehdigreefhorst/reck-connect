package db

import (
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

type step struct {
	version int
	name    string
	sql     string
}

const ledgerDDL = `CREATE TABLE IF NOT EXISTS schema_migrations(
  version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`

// loadSteps reads NNNN_name.sql files, sorted by number. Numbers must run
// 1, 2, 3 … without gaps or repeats: a gap means a file went missing, and
// running past it would skip a schema change.
func loadSteps(fsys fs.FS) ([]step, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, err
	}
	var steps []step
	for _, n := range names {
		num, rest, ok := strings.Cut(n, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v <= 0 {
			return nil, fmt.Errorf("db: migration %q is not NNNN_name.sql", n)
		}
		body, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, err
		}
		steps = append(steps, step{version: v, name: strings.TrimSuffix(rest, ".sql"), sql: string(body)})
	}
	sort.Slice(steps, func(i, j int) bool { return steps[i].version < steps[j].version })
	for i, s := range steps {
		if s.version != i+1 {
			return nil, fmt.Errorf("db: migrations must be numbered 1..n without gaps or repeats; found %04d at position %d", s.version, i+1)
		}
	}
	return steps, nil
}

func currentVersion(w *sql.DB) (int, error) {
	var v sql.NullInt64
	if err := w.QueryRow(`SELECT max(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("db: read version: %w", err)
	}
	return int(v.Int64), nil
}

func migrate(w *sql.DB, path string, opts Options) error {
	steps, err := loadSteps(opts.Migrations)
	if err != nil {
		return err
	}
	if _, err := w.Exec(ledgerDDL); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	cur, err := currentVersion(w)
	if err != nil {
		return err
	}
	if cur > len(steps) {
		return fmt.Errorf("db: database is at version %d, newer than this build knows (%d)", cur, len(steps))
	}
	pending := steps[cur:]
	if len(pending) == 0 {
		return nil
	}
	if cur > 0 {
		backup := fmt.Sprintf("%s.bak-%d-%d", path, cur, opts.Now().Unix())
		if _, err := w.Exec(`VACUUM INTO ?`, backup); err != nil {
			return fmt.Errorf("db: backup to %s before upgrading failed, nothing applied: %w", backup, err)
		}
	}
	for _, s := range pending {
		if err := apply(w, s, opts); err != nil {
			return err
		}
	}
	return nil
}

func apply(w *sql.DB, s step, opts Options) error {
	tx, err := w.Begin()
	if err != nil {
		return fmt.Errorf("db: migration %04d: %w", s.version, err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(s.sql); err != nil {
		return fmt.Errorf("db: migration %04d_%s: %w", s.version, s.name, err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations(version, name, applied_at) VALUES (?,?,?)`,
		s.version, s.name, NowMs(opts.Now())); err != nil {
		return fmt.Errorf("db: migration %04d: record: %w", s.version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("db: migration %04d: commit: %w", s.version, err)
	}
	return nil
}
