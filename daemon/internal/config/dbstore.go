package config

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// DBProjects is the registry kept in reck.db's projects table, for one
// machine. Rows hold what was written, unnormalised; Load normalises them
// like the file, so a project skipped today for a bad shell comes back once
// the shell resolves.
func DBProjects(d *db.DB, machine string) ProjectStore {
	return &dbProjects{d: d, machine: machine}
}

type dbProjects struct {
	d       *db.DB
	machine string
}

const projectCols = `id, name, cwd, default_pane, shell, preamble, archived, display_name`

func (s *dbProjects) Load() (*Registry, []error, error) {
	rows, err := s.d.R.Query(`SELECT `+projectCols+` FROM projects WHERE machine=? AND removed_at IS NULL ORDER BY sort`, s.machine)
	if err != nil {
		return nil, nil, fmt.Errorf("projects: load: %w", err)
	}
	defer rows.Close()
	var list []Project
	for rows.Next() {
		var p Project
		var pane, shell, pre, disp sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &p.Cwd, &pane, &shell, &pre, &p.Archived, &disp); err != nil {
			return nil, nil, fmt.Errorf("projects: scan: %w", err)
		}
		p.DefaultPane, p.Preamble, p.DisplayName = pane.String, pre.String, disp.String
		if shell.String != "" {
			if err := json.Unmarshal([]byte(shell.String), &p.Shell); err != nil {
				return nil, nil, fmt.Errorf("projects: %s shell: %w", p.ID, err)
			}
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("projects: load: %w", err)
	}
	reg, warns := normalize(list)
	return reg, warns, nil
}

func (s *dbProjects) Append(p Project) error {
	tx, err := s.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertProject(tx, s.machine, p, -1, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// insertProject adds p. sort < 0 puts it after the machine's last project.
// An id that was removed earlier gets its row back with p's values.
func insertProject(tx *sql.Tx, machine string, p Project, sort int, now time.Time) error {
	var removed sql.NullInt64
	err := tx.QueryRow(`SELECT removed_at FROM projects WHERE machine=? AND id=?`, machine, p.ID).Scan(&removed)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if exists && !removed.Valid {
		return fmt.Errorf("project %q already exists", p.ID)
	}
	if sort < 0 {
		if err := tx.QueryRow(`SELECT coalesce(max(sort)+1, 0) FROM projects WHERE machine=?`, machine).Scan(&sort); err != nil {
			return err
		}
	}
	var shell any
	if len(p.Shell) > 0 {
		raw, err := json.Marshal(p.Shell)
		if err != nil {
			return err
		}
		shell = string(raw)
	}
	ms := db.NowMs(now)
	if exists {
		_, err = tx.Exec(`UPDATE projects SET name=?, cwd=?, default_pane=?, shell=?, preamble=?, archived=?,
			display_name=?, sort=?, updated_at=?, removed_at=NULL WHERE machine=? AND id=?`,
			p.Name, p.Cwd, nullIfEmpty(p.DefaultPane), shell, nullIfEmpty(p.Preamble), p.Archived,
			nullIfEmpty(p.DisplayName), sort, ms, machine, p.ID)
	} else {
		_, err = tx.Exec(`INSERT INTO projects(machine, `+projectCols+`, sort, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			machine, p.ID, p.Name, p.Cwd, nullIfEmpty(p.DefaultPane), shell, nullIfEmpty(p.Preamble),
			p.Archived, nullIfEmpty(p.DisplayName), sort, ms, ms)
	}
	if err != nil {
		return fmt.Errorf("projects: insert %s: %w", p.ID, err)
	}
	return nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *dbProjects) SetArchived(id string, archived bool) error {
	return s.exec(`UPDATE projects SET archived=?, updated_at=? WHERE machine=? AND id=? AND removed_at IS NULL`, archived, id)
}

func (s *dbProjects) SetDisplayName(id, name string) error {
	return s.exec(`UPDATE projects SET display_name=?, updated_at=? WHERE machine=? AND id=? AND removed_at IS NULL`, nullIfEmpty(name), id)
}

func (s *dbProjects) Remove(id string) error {
	_, err := s.d.W.Exec(`UPDATE projects SET removed_at=?, updated_at=? WHERE machine=? AND id=? AND removed_at IS NULL`,
		db.NowMs(time.Now()), db.NowMs(time.Now()), s.machine, id)
	if err != nil {
		return fmt.Errorf("projects: remove %s: %w", id, err)
	}
	return nil
}

func (s *dbProjects) exec(q string, v any, id string) error {
	if _, err := s.d.W.Exec(q, v, db.NowMs(time.Now()), s.machine, id); err != nil {
		return fmt.Errorf("projects: update %s: %w", id, err)
	}
	return nil
}

// ImportProjectsFile copies projects.toml into the projects table once:
// rows as written, in file order. After the commit the file is renamed to
// <path>.imported-YYYYMMDD and kept as a backup. A path already imported,
// or a missing file, does nothing; a file that does not parse is left
// where it is and returns the error.
func ImportProjectsFile(d *db.DB, machine, path string, now time.Time) (int, error) {
	done, err := d.Imported("projects", path)
	if err != nil || done {
		return 0, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("projects import: %w", err)
	}
	var r Registry
	if err := toml.Unmarshal(raw, &r); err != nil {
		return 0, fmt.Errorf("projects import: parse %s: %w", path, err)
	}
	tx, err := d.W.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for i, p := range r.Projects {
		if err := insertProject(tx, machine, p, i, now); err != nil {
			// A duplicate id in the file (Load skips the second one) or a row
			// left by an earlier run that crashed before the rename: keep the
			// first, as Load would.
			var c int
			tx.QueryRow(`SELECT count(*) FROM projects WHERE machine=? AND id=?`, machine, p.ID).Scan(&c)
			if c > 0 {
				continue
			}
			return 0, err
		}
		n++
	}
	if err := db.RecordImport(tx, "projects", path, n, now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if err := os.Rename(path, path+".imported-"+now.Format("20060102")); err != nil {
		return n, fmt.Errorf("projects import: committed, but renaming %s failed: %w", path, err)
	}
	return n, nil
}
