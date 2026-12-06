package config

import "errors"

// ProjectStore is where the project registry lives: projects.toml on the
// Mac, the projects table of reck.db on the station. Load applies the same
// rules either way (see normalize). Archive, display name and remove of an
// unknown id are no-ops, as they always were for the file.
type ProjectStore interface {
	Load() (*Registry, []error, error)
	Append(p Project) error
	SetArchived(id string, archived bool) error
	SetDisplayName(id, displayName string) error
	Remove(id string) error
}

// FileProjects is the registry kept in a projects.toml file.
func FileProjects(path string) ProjectStore { return fileProjects(path) }

type fileProjects string

func (f fileProjects) Load() (*Registry, []error, error) { return Load(string(f)) }
func (f fileProjects) Append(p Project) error            { return AppendProject(string(f), p) }
func (f fileProjects) SetArchived(id string, a bool) error {
	return SetProjectArchived(string(f), id, a)
}
func (f fileProjects) SetDisplayName(id, name string) error {
	return SetProjectDisplayName(string(f), id, name)
}
func (f fileProjects) Remove(id string) error { return RemoveProject(string(f), id) }

// ErrReadOnlyProjects is returned by every write to a ReadOnlyProjects.
var ErrReadOnlyProjects = errors.New("projects are read-only: reck.db is unavailable, so changes cannot be saved")

// ReadOnlyProjects serves Load from s and refuses every write. The station
// falls back to it when reck.db cannot be opened and only the imported
// copy of projects.toml is left: a change written there would be lost.
func ReadOnlyProjects(s ProjectStore) ProjectStore { return readOnly{s} }

type readOnly struct{ s ProjectStore }

func (r readOnly) Load() (*Registry, []error, error) { return r.s.Load() }
func (readOnly) Append(Project) error                { return ErrReadOnlyProjects }
func (readOnly) SetArchived(string, bool) error      { return ErrReadOnlyProjects }
func (readOnly) SetDisplayName(string, string) error { return ErrReadOnlyProjects }
func (readOnly) Remove(string) error                 { return ErrReadOnlyProjects }
