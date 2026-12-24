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
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/daemon/internal/settingsdb"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/daemon/internal/usage"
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
	if dir := inboxDir(sessDir); dir != "" {
		n, err := inbox.ImportFiles(d, machine, dir, now)
		if errors.Is(err, db.ErrImportedNotRenamed) {
			logger.Warn("reck.db: inbox files imported but not renamed; they are no longer read", "err", err)
			err = nil
		}
		if err != nil {
			_ = d.Close()
			return fallback(logger, configPath, path, err)
		}
		if n > 0 {
			logger.Info("reck.db: imported the inbox")
		}
	}
	if sessDir != "" {
		dir := filepath.Join(filepath.Dir(sessDir), "summaries")
		rep, err := summaries.ImportFiles(d, machine, dir, now)
		if errors.Is(err, db.ErrImportedNotRenamed) {
			logger.Warn("reck.db: summary files imported but not renamed; they are no longer read", "err", err)
			err = nil
		}
		if err != nil {
			_ = d.Close()
			return fallback(logger, configPath, path, err)
		}
		if rep.Files > 0 {
			logger.Info("reck.db: imported summary files", "files", rep.Files, "summaries", rep.Rows)
		}
		for _, f := range rep.Skipped {
			logger.Warn("reck.db: summary file could not be read; left in place, not imported", "file", f)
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

// inboxDir is where the inbox files live: beside the sessions folder.
func inboxDir(sessDir string) string {
	if sessDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(sessDir), "inbox")
}

// inboxStore opens the inbox: in reck.db on the station, in its files
// otherwise. A degraded station whose inbox was imported before has no
// inbox (POST /inbox answers 503) rather than an empty one beside it.
// Nil when there is none.
func inboxStore(logger *slog.Logger, st storage, sessDir, machine string) *inbox.Store {
	dir := inboxDir(sessDir)
	if dir == "" {
		return nil
	}
	var s *inbox.Store
	var err error
	switch {
	case st.DB != nil:
		s, err = inbox.OpenDB(st.DB, machine, nil)
	case st.Degraded && importedBefore(dir):
		logger.Warn("inbox off: it lives in reck.db, which is unavailable", "dir", dir)
		return nil
	default:
		s, err = inbox.Open(dir, nil)
	}
	if err != nil {
		logger.Warn("inbox unavailable", "err", err, "dir", dir)
		return nil
	}
	return s
}

func importedBefore(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "state.json.imported-*"))
	return len(m) > 0 || inbox.MovedToDB(dir)
}

// summaryStore keeps the chats' summaries in reck.db on the station, in
// files under stateDir otherwise (and on a degraded station: summaries
// written then stay in files the next healthy start imports).
func summaryStore(d *db.DB, machine, stateDir string) *summaries.Store {
	if d != nil {
		return summaries.NewDBStore(d, machine)
	}
	return summaries.NewStore(filepath.Join(stateDir, "summaries"))
}

// settingsBlob is where a settings document is kept: a row of reck.db's
// settings table on the station (the file at path imported once), the
// file otherwise.
func settingsBlob(logger *slog.Logger, d *db.DB, machine, key, path string) settingsdb.Blob {
	if d == nil {
		return settingsdb.File(path)
	}
	if _, err := settingsdb.ImportFile(d, machine, key, path, time.Now()); err != nil {
		if !errors.Is(err, db.ErrImportedNotRenamed) {
			logger.Warn("reck.db: settings import failed; using the file", "file", path, "err", err)
			return settingsdb.File(path)
		}
		logger.Warn("reck.db: settings imported but not renamed; the file is no longer read", "err", err)
	}
	return settingsdb.Row(d, machine, key)
}

// openUsage opens the usage store: in reck.db on the station (usage.db
// imported once), in its own usage.db otherwise. A usage.db that cannot be
// imported costs only usage, never the station's other records, and is
// used as it is. A degraded station whose usage was imported before has
// none, rather than a second history that nothing would read later.
func openUsage(logger *slog.Logger, st storage, machine, dir string) (*usage.Store, error) {
	if st.DB == nil {
		if st.Degraded && usage.ImportedBefore(dir) {
			return nil, errors.New("it lives in reck.db, which is unavailable")
		}
		return usage.Open(dir)
	}
	n, err := usage.ImportFile(st.DB, machine, dir, time.Now())
	switch {
	case errors.Is(err, db.ErrImportedNotRenamed):
		logger.Warn("reck.db: usage.db imported but not renamed; it is no longer read", "err", err)
	case err != nil:
		logger.Warn("reck.db: usage import failed; using usage.db", "err", err, "dir", dir)
		return usage.Open(dir)
	case n > 0:
		logger.Info("reck.db: imported usage.db", "rows", n)
	}
	return usage.OpenOn(st.DB, machine)
}
