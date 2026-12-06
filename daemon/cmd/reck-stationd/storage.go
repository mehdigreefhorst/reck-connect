package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// storage is where the daemon keeps projects and sessions.
type storage struct {
	DB       *db.DB // nil when not used (local mode) or unavailable
	Projects config.ProjectStore
	Sessions *sessions.Store // nil means no session index: resume flows off
}

// openStorage picks the stores. It never fails.
//
// Local mode (the Mac) keeps projects.toml and the session files, as
// before. The station opens reck.db beside projects.toml, imports
// projects.toml and the session files once (projects first, which chats
// point at), and from then on keeps both in tables.
//
// If reck.db cannot be opened or an import fails, the station runs the
// way it did without a session index: projects from projects.toml, or,
// once that has been imported, read-only from its imported copy, and no
// sessions. It never runs on a database it could not bring up to date.
func openStorage(logger *slog.Logger, station bool, machine, configPath, sessDir string) storage {
	if !station {
		return storage{Projects: config.FileProjects(configPath), Sessions: fileSessions(logger, sessDir)}
	}
	path := filepath.Join(filepath.Dir(configPath), "reck.db")
	d, err := db.Open(path, db.Options{})
	if err != nil {
		return fallback(logger, configPath, path, err)
	}
	now := time.Now()
	n, err := config.ImportProjectsFile(d, machine, configPath, now)
	if err != nil {
		_ = d.Close()
		return fallback(logger, configPath, path, err)
	}
	if n > 0 {
		logger.Info("reck.db: imported projects.toml", "projects", n)
	}
	if sessDir != "" {
		rep, err := sessions.ImportFiles(d, machine, sessDir, now)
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
	logger.Info("reck.db ready", "path", path)
	return storage{DB: d, Projects: config.DBProjects(d, machine), Sessions: sessions.NewDBStore(d, machine)}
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
	logger.Error("reck.db unavailable; running without it: resume is off and project changes may not be saved",
		"err", err, "path", dbPath)
	if imported := newestImported(configPath); imported != "" && !fileExists(configPath) {
		logger.Error("projects come read-only from the imported copy of projects.toml", "file", imported)
		return storage{Projects: config.ReadOnlyProjects(config.FileProjects(imported))}
	}
	return storage{Projects: config.FileProjects(configPath)}
}

func newestImported(configPath string) string {
	m, _ := filepath.Glob(configPath + ".imported-*")
	if len(m) == 0 {
		return ""
	}
	sort.Strings(m)
	return m[len(m)-1]
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
