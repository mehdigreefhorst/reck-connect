package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rudie-verweij/reck-connect/proto"
)

// The artifact strip's tools. Reck pins a chat's published artifacts to
// its pane by itself (from the publish tool call); these let the chat pin
// one the daemon did not see, and unpin one that is finished with.
const (
	toolPresentArtifact = "present_artifact"
	toolDismissArtifact = "dismiss_artifact"
)

func artifactTools() []any {
	return []any{
		map[string]any{
			"name":        toolPresentArtifact,
			"description": "Pin a Claude artifact as a chip at the bottom of this chat's pane, so the user can open it without scrolling back. Publishing an artifact from this chat pins it already: use this for one that is missing from the strip, or to bring one back to the front.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":   map[string]any{"type": "string", "description": "The artifact's link: https://claude.ai/artifact/<id>."},
					"title": map[string]any{"type": "string", "description": "A short title for the chip. Omit to keep the one it has."},
				},
				"required": []string{"url"},
			},
		},
		map[string]any{
			"name":        toolDismissArtifact,
			"description": "Take an artifact's chip off this chat's pane once it is finished with, for example a decision page whose decisions are made. The artifact itself is not deleted.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"artifact": map[string]any{"type": "string", "description": "The artifact's link, its slug, or the id at the end of its link."},
				},
				"required": []string{"artifact"},
			},
		},
	}
}

func (s *server) presentArtifact(ctx context.Context, args json.RawMessage) (string, bool) {
	var req proto.ArtifactPresentRequest
	_ = json.Unmarshal(args, &req)
	if strings.TrimSpace(req.URL) == "" {
		return "url is required: the artifact's link, https://claude.ai/artifact/<id>.", true
	}
	resp, err := s.client.presentArtifact(ctx, req)
	if err != nil {
		return "The artifact could not be pinned: " + err.Error(), true
	}
	return "Pinned to this chat's pane. " + formatStrip(resp.Artifacts), false
}

func (s *server) dismissArtifact(ctx context.Context, args json.RawMessage) (string, bool) {
	var req proto.ArtifactRef
	_ = json.Unmarshal(args, &req)
	if strings.TrimSpace(req.Artifact) == "" {
		return "artifact is required: its link, its slug, or the id at the end of its link.", true
	}
	resp, err := s.client.dismissArtifact(ctx, req)
	if err != nil {
		return "The artifact could not be taken off the strip: " + err.Error(), true
	}
	if !resp.Removed {
		return "That artifact was not on this chat's strip. " + formatStrip(resp.Artifacts), false
	}
	return "Taken off this chat's pane (the artifact itself is untouched). " + formatStrip(resp.Artifacts), false
}

// formatStrip lists what the strip holds now, newest first.
func formatStrip(list []proto.PaneArtifact) string {
	if len(list) == 0 {
		return "The strip is now empty."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The strip now holds %d:", len(list))
	for _, a := range list {
		fmt.Fprintf(&b, "\n- %s (%s)", a.Title, a.URL)
	}
	return b.String()
}
