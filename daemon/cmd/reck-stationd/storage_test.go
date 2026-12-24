package main

import (
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/daemon/internal/usage"
	"github.com/rudie-verweij/reck-connect/proto"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// stationDir builds ~/.config/reck as the station has it before the move:
// projects.toml with two projects and a session file for one of them.
func stationDir(t *testing.T) (cfgDir, configPath, sessDir string) {
	t.Helper()
	// Nothing a test opens may reach the real ~/.config/reck.
	t.Setenv("HOME", t.TempDir())
	cfgDir = t.TempDir()
	configPath = filepath.Join(cfgDir, "projects.toml")
	os.WriteFile(configPath, nil, 0o600)
	for _, id := range []string{"one", "two"} {
		if err := config.AppendProject(configPath, config.Project{ID: id, Name: id, Cwd: t.TempDir(), Shell: []string{"/bin/sh"}}); err != nil {
			t.Fatal(err)
		}
	}
	sessDir = filepath.Join(cfgDir, "sessions")
	os.MkdirAll(sessDir, 0o700)
	os.WriteFile(filepath.Join(sessDir, "one.json"),
		[]byte(`{"entries":[{"session_id":"sid-1","name":"a","cwd":"/w","kind":"shell","slot_id":"s1"}]}`), 0o600)
	return
}

func projectIDs(t *testing.T, s config.ProjectStore) []string {
	t.Helper()
	r, _, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range r.Projects {
		out = append(out, p.ID)
	}
	return out
}

func TestOpenStorage_LocalModeTouchesNoDatabase(t *testing.T) {
	cfgDir, configPath, sessDir := stationDir(t)
	st := openStorage(quietLogger(), false, "local:abcd1234", configPath, sessDir)
	if st.DB != nil {
		t.Fatal("local mode opened a database")
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "reck.db")); !os.IsNotExist(err) {
		t.Fatal("reck.db created in local mode")
	}
	if _, err := os.Stat(configPath); err != nil {
		t.Fatal("projects.toml moved in local mode")
	}
	if len(projectIDs(t, st.Projects)) != 2 || st.Sessions == nil || st.Sessions.Dir() != sessDir {
		t.Fatal("local mode should use the files")
	}
}

func TestOpenStorage_StationImportsThenUsesTables(t *testing.T) {
	cfgDir, configPath, sessDir := stationDir(t)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	if st.DB == nil {
		t.Fatal("no database on the station")
	}
	defer st.DB.Close()
	if _, err := os.Stat(filepath.Join(cfgDir, "reck.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatal("projects.toml not renamed")
	}
	if got := projectIDs(t, st.Projects); len(got) != 2 {
		t.Fatalf("projects = %v", got)
	}
	if st.Sessions.Dir() != "" {
		t.Fatal("station sessions should be the database store")
	}
	if _, ok, _ := st.Sessions.Get("one", "s1"); !ok {
		t.Fatal("imported session missing")
	}
}

func TestOpenStorage_StationSecondStartImportsNothing(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	st.Projects.Append(config.Project{ID: "three", Name: "three", Cwd: t.TempDir(), Shell: []string{"/bin/sh"}})
	st.DB.Close()
	// An install script writes a fresh starter projects.toml.
	os.WriteFile(configPath, []byte("[[project]]\nid = \"starter\"\nname = \"s\"\ncwd = \"/tmp\"\n"), 0o600)
	st2 := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st2.DB.Close()
	if got := projectIDs(t, st2.Projects); len(got) != 3 || got[2] != "three" {
		t.Fatalf("projects = %v", got)
	}
}

func TestOpenStorage_UnopenableDatabaseFallsBack(t *testing.T) {
	cfgDir, configPath, sessDir := stationDir(t)
	os.Mkdir(filepath.Join(cfgDir, "reck.db"), 0o700)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	if st.DB != nil {
		t.Fatal("DB should be nil")
	}
	if st.Sessions != nil {
		t.Fatal("sessions should be off without the database")
	}
	if !st.Degraded {
		t.Fatal("fallback not marked degraded")
	}
	if got := projectIDs(t, st.Projects); len(got) != 2 {
		t.Fatalf("projects = %v", got)
	}
	if err := st.Projects.Append(config.Project{ID: "x", Name: "x", Cwd: t.TempDir()}); err != nil {
		t.Fatalf("projects.toml is still there, so it stays writable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sessDir, "one.json")); err != nil {
		t.Fatal("session file touched")
	}
}

func TestOpenStorage_FallbackReadsTheImportedFileReadOnly(t *testing.T) {
	cfgDir, configPath, sessDir := stationDir(t)
	os.Rename(configPath, configPath+".imported-20261206")
	os.Mkdir(filepath.Join(cfgDir, "reck.db"), 0o700)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	if got := projectIDs(t, st.Projects); len(got) != 2 {
		t.Fatalf("projects = %v", got)
	}
	if err := st.Projects.Append(config.Project{ID: "x", Name: "x", Cwd: t.TempDir()}); err == nil {
		t.Fatal("writes to the imported copy must be refused")
	}
}

// After an import, projects.toml may be back (an installer's starter file,
// or a crash before the rename): it is not the list. The fallback reads
// the imported copy, read-only, and says it is degraded.
func TestOpenStorage_FallbackPrefersTheImportedCopyOverAStarterFile(t *testing.T) {
	cfgDir, configPath, sessDir := stationDir(t)
	os.Rename(configPath, configPath+".imported-20261206")
	os.WriteFile(configPath, []byte("[[project]]\nid = \"scratch\"\nname = \"s\"\ncwd = \"/tmp\"\n"), 0o600)
	os.Mkdir(filepath.Join(cfgDir, "reck.db"), 0o700)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	if got := projectIDs(t, st.Projects); len(got) != 2 || got[0] != "one" {
		t.Fatalf("projects = %v, want the imported copy", got)
	}
	if err := st.Projects.Append(config.Project{ID: "x", Name: "x", Cwd: t.TempDir()}); err == nil {
		t.Fatal("writes must be refused")
	}
	if !st.Degraded {
		t.Fatal("fallback not marked degraded")
	}
}

func TestOpenStorage_HealthyStationIsNotDegraded(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st.DB.Close()
	if st.Degraded {
		t.Fatal("healthy station marked degraded")
	}
	if openStorage(quietLogger(), false, "local:x", configPath, sessDir).Degraded {
		t.Fatal("local mode marked degraded")
	}
}

// withArtifactFile gives chat one/sid-1 a chip in the file store, where
// main keeps it: <state>/artifacts, beside the sessions dir.
func withArtifactFile(t *testing.T, sessDir string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(sessDir), "artifacts")
	if _, err := artifacts.NewStore(dir).Upsert("one", "sid-1",
		proto.PaneArtifact{URL: "https://claude.ai/artifact/AAAAAAAAAAAA", Title: "A"}, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOpenStorage_StationImportsArtifacts(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := withArtifactFile(t, sessDir)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st.DB.Close()
	got, err := st.Artifacts.List("one", "sid-1", 0)
	if err != nil || len(got) != 1 || got[0].Title != "A" {
		t.Fatalf("imported chips = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "one", "sid-1.json")); !os.IsNotExist(err) {
		t.Fatal("artifact file not renamed")
	}
	var n int
	st.DB.R.QueryRow(`SELECT count(*) FROM chat_artifacts`).Scan(&n)
	if n != 1 {
		t.Fatalf("chat_artifacts rows = %d", n)
	}
}

func TestOpenStorage_LocalArtifactsStayFiles(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := withArtifactFile(t, sessDir)
	st := openStorage(quietLogger(), false, "local:abcd1234", configPath, sessDir)
	if got, _ := st.Artifacts.List("one", "sid-1", 0); len(got) != 1 {
		t.Fatalf("local chips = %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "one", "sid-1.json")); err != nil {
		t.Fatal("local mode moved the artifact file")
	}
}

func TestOpenStorage_DegradedHasNoArtifactStrip(t *testing.T) {
	cfgDir, configPath, sessDir := stationDir(t)
	os.Mkdir(filepath.Join(cfgDir, "reck.db"), 0o700)
	if st := openStorage(quietLogger(), true, "station", configPath, sessDir); st.Artifacts != nil {
		t.Fatal("a degraded station would write artifact files a later start never reads")
	}
}

func withInboxFiles(t *testing.T, sessDir string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(sessDir), "inbox")
	s, err := inbox.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	return dir
}

func TestOpenStorage_StationImportsTheInbox(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := withInboxFiles(t, sessDir)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st.DB.Close()
	s := inboxStore(quietLogger(), st, sessDir, "station")
	if s == nil || s.Inbox("issues") == nil {
		t.Fatal("the imported inbox is missing")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("state.json not renamed")
	}
}

func TestInboxStore_LocalKeepsFilesDegradedAfterImportIsOff(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := withInboxFiles(t, sessDir)
	local := openStorage(quietLogger(), false, "local:abcd1234", configPath, sessDir)
	if s := inboxStore(quietLogger(), local, sessDir, "local:abcd1234"); s == nil || s.Inbox("issues") == nil {
		t.Fatal("local mode lost its inbox files")
	}
	// Imported once, then the database is gone: the files are not the
	// truth any more, so the inbox is off rather than starting empty.
	os.Rename(filepath.Join(dir, "state.json"), filepath.Join(dir, "state.json.imported-20261207"))
	os.Rename(filepath.Join(dir, "log.jsonl"), filepath.Join(dir, "log.jsonl.imported-20261207"))
	degraded := storage{Projects: local.Projects, Degraded: true}
	if s := inboxStore(quietLogger(), degraded, sessDir, "station"); s != nil {
		t.Fatal("a degraded station started an empty inbox beside the imported one")
	}
}

func TestOpenStorage_StationImportsSummaries(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := filepath.Join(filepath.Dir(sessDir), "summaries")
	if err := summaries.NewStore(dir).Append("p1", "sid", summaries.Entry{At: time.Now(), Kind: "summary", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st.DB.Close()
	got, err := summaryStore(st.DB, "station", filepath.Dir(sessDir)).List("p1", "sid", time.Time{}, 10)
	if err != nil || len(got) != 1 || got[0].Text != "hello" {
		t.Fatalf("imported summaries: %+v %v", got, err)
	}
}

func TestSettingsBlob_StationImportsLocalKeepsTheFile(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	path := filepath.Join(filepath.Dir(sessDir), "summaries-settings.json")
	os.WriteFile(path, []byte(`{"enabled":true}`), 0o600)
	if raw, err := settingsBlob(quietLogger(), nil, "local:abcd", "summaries-settings", path).Load(); err != nil || string(raw) != `{"enabled":true}` {
		t.Fatalf("local: %s %v", raw, err)
	}
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st.DB.Close()
	b := settingsBlob(quietLogger(), st.DB, "station", "summaries-settings", path)
	if raw, err := b.Load(); err != nil || string(raw) != `{"enabled":true}` {
		t.Fatalf("station: %s %v", raw, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the file is still live")
	}
}

func usageDirOf(sessDir string) string { return filepath.Join(filepath.Dir(sessDir), "usage") }

func TestOpenUsage_StationImportsOnceAndDegradedHasNone(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := usageDirOf(sessDir)
	old, err := usage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.SetSetting("quota_poll_interval", "90"); err != nil {
		t.Fatal(err)
	}
	old.Close()
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	defer st.DB.Close()
	s, err := openUsage(quietLogger(), st, "station", dir)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.Setting("quota_poll_interval"); !ok || v != "90" {
		t.Fatalf("imported setting = %q %v", v, ok)
	}
	if _, err := os.Stat(filepath.Join(dir, usage.DBFilename)); !os.IsNotExist(err) {
		t.Fatal("usage.db still live")
	}
	// Without reck.db: no second history beside the imported one.
	if s, err := openUsage(quietLogger(), storage{Degraded: true}, "station", dir); err == nil {
		s.Close()
		t.Fatal("a degraded station opened a new usage.db")
	}
	if _, err := os.Stat(filepath.Join(dir, usage.DBFilename)); !os.IsNotExist(err) {
		t.Fatal("a degraded station made a new usage.db")
	}
}

func TestOpenUsage_BadUsageDBCostsOnlyUsage(t *testing.T) {
	_, configPath, sessDir := stationDir(t)
	dir := usageDirOf(sessDir)
	os.MkdirAll(dir, 0o700)
	junk := []byte("this is not a database, however long it is, and it stays where it was found")
	os.WriteFile(filepath.Join(dir, usage.DBFilename), junk, 0o600)
	st := openStorage(quietLogger(), true, "station", configPath, sessDir)
	if st.DB == nil || st.Degraded || st.Sessions == nil {
		t.Fatal("a bad usage.db degraded the station")
	}
	defer st.DB.Close()
	if _, err := openUsage(quietLogger(), st, "station", dir); err == nil {
		t.Fatal("opened junk")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, usage.DBFilename)); string(got) != string(junk) {
		t.Fatal("the file was changed")
	}
}
