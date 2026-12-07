package main

import (
	"errors"
	"log/slog"
	"path/filepath"
	"sort"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// storage is where the daemon keeps projects and sessions.
type storage struct {
	DB       *db.DB // nil when not used (local mode) or unavailable
	Projects config.ProjectStore
	Sessions *sessions.Store // nil means no session index: resume flows off
	// Artifacts is the strip store; nil turns the strip off.
	Artifacts *artifacts.Store
	// Degraded: the station could not use reck.db and runs on a copy of
	// the project list that may be old. Held chats it does not recognise
	// are then left running, not stopped.
	Degraded bool
}

// openStorage picks the stores. It never fails.
//
// Local mode (the Mac) keeps projects.toml and the session files, as
// before. The station opens reck.db beside projects.toml, imports
// projects.toml and the session files once (projects first, which chats
// point at), and from then on keeps both in tables.
//
// If reck.db cannot be opened or an import fails, the station runs the
// way it did without a session index (and without the artifact strip): projects from projects.toml, or,
// once that has been imported, read-only from its imported copy, and no
// sessions. It never runs on a database it could not bring up to date.
func openStorage(logger *slog.Logger, station bool, machine, configPath, sessDir string) storage {
	if !station {
		st := storage{Projects: config.FileProjects(configPath), Sessions: fileSessions(logger, sessDir)}
		if dir := artifactsDir(sessDir); dir != "" {
			st.Artifacts = artifacts.NewStore(dir)
		}
		return st
	}
	path := filepath.Join(filepath.Dir(configPath), "reck.db")
	d, err := db.Open(path, db.Options{})
	if err != nil {
		return fallback(logger, configPath, path, err)
	}
	now := time.Now()
	n, err := config.ImportProjectsFile(d, machine, configPath, now)
	if errors.Is(err, db.ErrImportedNotRenamed) {
		logger.Warn("reck.db: projects.toml imported but not renamed; it is no longer read", "err", err)
		err = nil
	}
	if err != nil {
		_ = d.Close()
		return fallback(logger, configPath, path, err)
	}
	if n > 0 {
		logger.Info("reck.db: imported projects.toml", "projects", n)
	}
	if sessDir != "" {
		rep, err := sessions.ImportFiles(d, machine, sessDir, now)
		if errors.Is(err, db.ErrImportedNotRenamed) {
			logger.Warn("reck.db: session files imported but not renamed; they are no longer read", "err", err)
			err = nil
		}
		if err != nil {
			_ = d.Close()
			return fallback(logger, configPath, path, err)
		}
		if rep.Projects > 0 {
			logger.Info("reck.db: imported session files", "files", rep.Projects, "chats", rep.Rows)
		}
		for _, f := range rep.Skipped {
			logger.Warn("reck.db: session file could not be read; left in place, not imported", "file", f)
		}
	}
	if dir := artifactsDir(sessDir); dir != "" {
		rep, err := artifacts.ImportFiles(d, machine, dir, now)
		if errors.Is(err, db.ErrImportedNotRenamed) {
			logger.Warn("reck.db: artifact files imported but not renamed; they are no longer read", "err", err)
			err = nil
		}
		if err != nil {
			_ = d.Close()
			return fallback(logger, configPath, path, err)
		}
		if rep.Files > 0 {
			logger.Info("reck.db: imported artifact files", "files", rep.Files, "chips", rep.Rows)
		}
		for _, f := range rep.Skipped {
			logger.Warn("reck.db: artifact file could not be read; left in place, not imported", "file", f)
		}
	}
	logger.Info("reck.db ready", "path", path)
	return storage{DB: d, Projects: config.DBProjects(d, machine), Sessions: sessions.NewDBStore(d, machine),
		Artifacts: artifacts.NewDBStore(d, machine)}
}

// artifactsDir is where the file store keeps the strips: <state>/artifacts,
// beside the sessions dir. Without one (no HOME) the strip is off.
func artifactsDir(sessDir string) string {
	if sessDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(sessDir), "artifacts")
}

func fileSessions(logger *slog.Logger, sessDir string) *sessions.Store {
	if sessDir == "" {
		return nil
	}
	s, err := sessions.NewStore(sessDir)
	if err != nil {
		logger.Warn("session index unavailable; resume flows disabled", "err", err, "dir", sessDir)
		return nil
	}
	logger.Info("session index ready", "dir", sessDir)
	return s
}

func fallback(logger *slog.Logger, configPath, dbPath string, err error) storage {
	logger.Error("reck.db unavailable; running without it: resume is off and unknown held chats are left running",
		"err", err, "path", dbPath)
	// Once projects.toml has been imported, the table was the list. A
	// projects.toml there now is an installer's starter file or one left by
	// a crash: the imported copy is closer to the truth. Read-only, since
	// the next healthy start reads the table, not that copy.
	if imported := newestImported(configPath); imported != "" {
		logger.Error("projects come read-only from the imported copy of projects.toml", "file", imported)
		return storage{Projects: config.ReadOnlyProjects(config.FileProjects(imported)), Degraded: true}
	}
	return storage{Projects: config.FileProjects(configPath), Degraded: true}
}

func newestImported(configPath string) string {
	m, _ := filepath.Glob(configPath + ".imported-*")
	if len(m) == 0 {
		return ""
	}
	sort.Strings(m)
	return m[len(m)-1]
}
