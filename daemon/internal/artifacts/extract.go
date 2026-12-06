// Package artifacts keeps, per chat, the Claude artifacts the chat
// published, so the app can show them as chips on the chat's pane.
//
// The daemon learns of an artifact in two ways: from the PostToolUse hook
// payload of an artifact tool call (Extract), and from the Reck channel's
// present_artifact and dismiss_artifact tools.
package artifacts

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// artifactHost is the only host an artifact URL may be on.
	artifactHost = "claude.ai"
	// mcpPrefix and mcpSep frame an MCP tool's name: mcp__<server>__<tool>.
	mcpPrefix = "mcp__"
	mcpSep    = "__"
	// serverMark is what the artifact connector's server name contains,
	// whatever it is installed as ("claude-artifacts", a claude.ai
	// connector's longer name, ...).
	serverMark = "artifacts"
	// builtinTool is Claude Code's own artifact tool.
	builtinTool = "Artifact"
	deleteTool  = "delete_artifact"
	// DefaultTitle labels an artifact whose publish gave no title.
	DefaultTitle = "Artifact"
	// maxTitleRunes bounds a stored title.
	maxTitleRunes = 120
	// maxWalkDepth bounds how deep a tool response is searched.
	maxWalkDepth = 12
)

// publishTools are the artifact connector's tools whose result names an
// artifact the chat just published or changed. Its read-only tools
// (read_artifact, list_artifacts, db_*) are deliberately not here.
var publishTools = map[string]bool{
	"publish_version":      true,
	"publish_files":        true,
	"edit_version":         true,
	"create_from_type":     true,
	"declare_capabilities": true,
}

// firstKeys are the fields of a tool result searched before the rest, in
// this order; the rest follow sorted, so the search never depends on Go's
// map order.
var firstKeys = []string{"url", "artifact", "result", "structuredContent", "content"}

// toolKind says what a hook's tool_name is to the strip: a publish, a
// delete, or neither.
func toolKind(name string) (publish, remove bool) {
	if name == builtinTool {
		return true, false
	}
	rest, ok := strings.CutPrefix(name, mcpPrefix)
	if !ok {
		return false, false
	}
	i := strings.LastIndex(rest, mcpSep)
	if i <= 0 {
		return false, false
	}
	server, tool := rest[:i], rest[i+len(mcpSep):]
	if !strings.Contains(strings.ToLower(server), serverMark) {
		return false, false
	}
	return publishTools[tool], tool == deleteTool
}

var (
	artifactPath = regexp.MustCompile(`^/(?:public/)?artifacts?/[A-Za-z0-9_-]{6,64}$`)
	urlInText    = regexp.MustCompile(`https://claude\.ai/(?:public/)?artifacts?/[A-Za-z0-9_-]{6,64}`)
)

// Op is what a tool call did to the chat's artifacts.
type Op int

const (
	// OpUpsert: the artifact was published or republished.
	OpUpsert Op = iota + 1
	// OpRemove: the artifact was deleted.
	OpRemove
)

// Change is one change to a chat's artifacts. For OpUpsert URL is set
// (normalized) and Title and Slug as far as known; for OpRemove only Ref,
// which names the artifact as Store.Remove takes it.
type Change struct {
	Op    Op
	URL   string
	Title string
	Slug  string
	Ref   string
}

// NormalizeURL returns raw as a bare artifact URL (no query, no fragment)
// when it is one: https, on claude.ai, with an artifact path. Anything
// else is refused.
func NormalizeURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host != artifactHost || u.User != nil {
		return "", false
	}
	if !artifactPath.MatchString(u.Path) {
		return "", false
	}
	return "https://" + artifactHost + u.Path, true
}

// CleanTitle makes a title fit for a chip: one line, bounded, never empty,
// and without control or text-direction characters (the title comes from
// tool output, and is shown to the user and read back to the chat).
func CleanTitle(raw string) string {
	visible := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, raw)
	t := strings.Join(strings.Fields(visible), " ")
	if t == "" {
		return DefaultTitle
	}
	if utf8.RuneCountInString(t) > maxTitleRunes {
		t = string([]rune(t)[:maxTitleRunes-1]) + "…"
	}
	return t
}

// Extract reads a PostToolUse hook payload. ok is false unless it is the
// result of an artifact tool call that published, changed or deleted one.
func Extract(payload []byte) (Change, bool) {
	var head struct {
		ToolName string `json:"tool_name"`
	}
	if err := json.Unmarshal(payload, &head); err != nil {
		return Change{}, false
	}
	// Every tool call of every chat passes here: leave at once unless it
	// is one of the few that matter.
	publish, remove := toolKind(head.ToolName)
	if !publish && !remove {
		return Change{}, false
	}
	var p struct {
		ToolInput json.RawMessage `json:"tool_input"`
		Response  json.RawMessage `json:"tool_response"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return Change{}, false
	}
	var input struct {
		Slug  string `json:"slug"`
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal(p.ToolInput, &input)
	slug := strings.TrimSpace(input.Slug)
	if remove {
		ref := slug
		if ref == "" {
			ref = strings.TrimSpace(input.URL)
		}
		if ref == "" {
			return Change{}, false
		}
		return Change{Op: OpRemove, Ref: ref}, true
	}
	var resp any
	if err := json.Unmarshal(p.Response, &resp); err != nil {
		return Change{}, false
	}
	f := &finder{}
	f.walk(resp, 0)
	found, ok := f.pick(slug)
	if !ok {
		return Change{}, false
	}
	if found.title == "" {
		found.title = input.Title
	}
	if found.slug == "" {
		found.slug = slug
	}
	return Change{Op: OpUpsert, URL: found.url, Title: CleanTitle(found.title), Slug: found.slug}, true
}

// candidate is one artifact a tool response names.
type candidate struct{ url, title, slug string }

// finder searches a tool response for the artifacts it names, in a fixed
// order. An object with its own "url" is a structured candidate (it
// carries title and slug); a link found in plain text is the fallback.
type finder struct {
	structured []candidate
	inText     string
}

// pick chooses the artifact the call was about: the one with the slug the
// call named, else the first structured one, else the first link in text.
func (f *finder) pick(inputSlug string) (candidate, bool) {
	if inputSlug != "" {
		for _, c := range f.structured {
			if c.slug == inputSlug {
				return c, true
			}
		}
	}
	if len(f.structured) > 0 {
		return f.structured[0], true
	}
	if f.inText != "" {
		return candidate{url: f.inText}, true
	}
	return candidate{}, false
}

func (f *finder) walk(v any, depth int) {
	if depth > maxWalkDepth {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		if raw, ok := x["url"].(string); ok {
			if u, ok := NormalizeURL(raw); ok {
				title, _ := x["title"].(string)
				slug, _ := x["slug"].(string)
				f.structured = append(f.structured, candidate{url: u, title: title, slug: slug})
			}
		}
		for _, k := range orderedKeys(x) {
			f.walk(x[k], depth+1)
		}
	case []any:
		for _, child := range x {
			f.walk(child, depth+1)
		}
	case string:
		f.walkString(x, depth)
	}
}

// orderedKeys lists m's keys: firstKeys that are present, then the rest
// sorted.
func orderedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	first := map[string]bool{}
	for _, k := range firstKeys {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
			first[k] = true
		}
	}
	rest := make([]string, 0, len(m))
	for k := range m {
		if !first[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

// walkString handles text: a tool result is often JSON carried as a
// string inside a content block.
func (f *finder) walkString(s string, depth int) {
	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		var inner any
		if err := json.Unmarshal([]byte(t), &inner); err == nil {
			f.walk(inner, depth+1)
			return
		}
	}
	if f.inText != "" {
		return
	}
	if m := urlInText.FindString(s); m != "" {
		if u, ok := NormalizeURL(m); ok {
			f.inText = u
		}
	}
}
