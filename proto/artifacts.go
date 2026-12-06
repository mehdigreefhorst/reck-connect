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
