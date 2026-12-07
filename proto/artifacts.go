package proto

import "time"

// PaneArtifact is one Claude artifact a chat published, shown as a chip on
// the chat's pane (see Pane.Artifacts).
type PaneArtifact struct {
	// URL is the artifact's page: always https://claude.ai/artifact/<id>.
	URL   string `json:"url"`
	Title string `json:"title"`
	// Slug is the artifact's server-assigned id, when the publish gave one.
	Slug      string    `json:"slug,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ArtifactSettings is the body of GET and PUT /settings/artifacts.
type ArtifactSettings struct {
	// MaxPerChat is how many artifacts one chat keeps on its strip; the
	// oldest drops off.
	MaxPerChat int `json:"max_per_chat"`
	// MaxPerOrchestrator is how many artifacts an orchestrator's strip
	// shows, newest first, of those of the chats in its view.
	MaxPerOrchestrator int `json:"max_per_orchestrator"`
}

// ArtifactSettingsUpdate is the body of PUT /settings/artifacts: a field
// left out keeps its value.
type ArtifactSettingsUpdate struct {
	MaxPerChat         *int `json:"max_per_chat,omitempty"`
	MaxPerOrchestrator *int `json:"max_per_orchestrator,omitempty"`
}

// ArtifactRef names one artifact of a chat: its URL, its slug, or the id
// at the end of its URL. Body of the remove and dismiss routes.
type ArtifactRef struct {
	Artifact string `json:"artifact"`
}

// ArtifactPresentRequest is the body of POST /panes/{id}/artifacts/present.
type ArtifactPresentRequest struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// ArtifactsResponse is a chat's artifacts after a change, newest first.
type ArtifactsResponse struct {
	Artifacts []PaneArtifact `json:"artifacts"`
	// Removed is set by the remove and dismiss routes: whether the named
	// artifact was on the strip.
	Removed bool `json:"removed,omitempty"`
}

// OrchArtifact is one chip on an orchestrator's strip: an artifact of a
// chat in its panel (or its own chat), with every such chat that holds it.
type OrchArtifact struct {
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Slug      string    `json:"slug,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	// Sources are the chats holding it, the newest publisher first.
	Sources []OrchArtifactSource `json:"sources"`
}

// OrchArtifactSource is one chat holding an orchestrator strip's chip.
type OrchArtifactSource struct {
	ChatID    string    `json:"chat_id"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OrchArtifactsResponse is the body of GET /orchestrator/artifacts.
type OrchArtifactsResponse struct {
	Artifacts []OrchArtifact `json:"artifacts"`
}

// OrchPanelRequest is the body of PUT /orchestrator/panel: the chats the
// app's side panel shows for an orchestrator, placed or awake.
type OrchPanelRequest struct {
	// Orchestrator is whose panel; empty means the first's.
	Orchestrator string   `json:"orchestrator,omitempty"`
	ChatIDs      []string `json:"chat_ids"`
}
