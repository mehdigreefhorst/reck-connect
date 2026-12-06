package pty

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// The station hands the Manager reck.db's projects table: every project
// change lands there, and projects.toml is never written.
func TestManager_ProjectChangesGoToTheStore(t *testing.T) {
	tmp := t.TempDir()
	origRoot := config.ManagedProjectsRoot
	config.ManagedProjectsRoot = filepath.Join(tmp, "projects")
	t.Cleanup(func() { config.ManagedProjectsRoot = origRoot })

	d, err := db.Open(filepath.Join(tmp, "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := config.DBProjects(d, "station")
	configPath := filepath.Join(tmp, "projects.toml")
	mgr := NewManagerFromConfig(ManagerConfig{
		ClaudeCmd: []string{"/bin/echo"}, ConfigPath: configPath, ProjectStore: store,
	})

	p, err := mgr.AddProject(proto.AddProjectRequest{Name: "Demo Project"})
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	if err := mgr.SetProjectDisplayName(p.ID, "Shown"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.ArchiveProject(p.ID); err != nil {
		t.Fatal(err)
	}
	reg, _, err := store.Load()
	if err != nil || len(reg.Projects) != 1 {
		t.Fatalf("store = %+v, %v", reg, err)
	}
	if got := reg.Projects[0]; got.ID != p.ID || got.DisplayName != "Shown" || !got.Archived {
		t.Fatalf("stored = %+v", got)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatal("projects.toml was written although the store is reck.db")
	}
	if err := mgr.RemoveProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if reg, _, _ := store.Load(); len(reg.Projects) != 0 {
		t.Fatalf("after remove = %+v", reg.Projects)
	}
}
