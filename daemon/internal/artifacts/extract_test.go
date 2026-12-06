package artifacts

import "testing"

const publishResult = `{"contract":"0.0.0","icon":"Checklist","read":"owner","slug":"698e950d-fade-430c-b57e-35700d0c8f4c","title":"Usage dashboard","url":"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w","version":"1796565078-66ae"}`

func quoted(s string) string {
	out := []byte{'"'}
	for i := 0; i < len(s); i++ {
		if s[i] == '"' || s[i] == '\\' {
			out = append(out, '\\')
		}
		out = append(out, s[i])
	}
	return string(append(out, '"'))
}

func TestExtract(t *testing.T) {
	const want = "https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w"
	cases := []struct {
		name    string
		payload string
		ok      bool
		change  Change
	}{
		{
			name:    "response is the result object",
			payload: `{"tool_name":"mcp__claude-artifacts__publish_files","tool_input":{"title":"ignored"},"tool_response":` + publishResult + `}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Usage dashboard", Slug: "698e950d-fade-430c-b57e-35700d0c8f4c"},
		},
		{
			name:    "response is content blocks holding JSON text",
			payload: `{"tool_name":"mcp__claude-artifacts__publish_version","tool_input":{},"tool_response":[{"type":"text","text":` + quoted(publishResult) + `},{"type":"text","text":"Once this session's watch connects..."}]}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Usage dashboard", Slug: "698e950d-fade-430c-b57e-35700d0c8f4c"},
		},
		{
			name:    "response is a JSON string",
			payload: `{"tool_name":"mcp__claude-artifacts__edit_version","tool_input":{},"tool_response":` + quoted(publishResult) + `}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Usage dashboard", Slug: "698e950d-fade-430c-b57e-35700d0c8f4c"},
		},
		{
			name:    "plain text with a link takes title and slug from the input",
			payload: `{"tool_name":"Artifact","tool_input":{"title":"  Deploy\n plan ","slug":"abc"},"tool_response":"Published at https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w?x=1 for you."}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Deploy plan", Slug: "abc"},
		},
		{
			name:    "no title anywhere gets the default",
			payload: `{"tool_name":"Artifact","tool_input":{},"tool_response":{"url":"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w"}}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: DefaultTitle},
		},
		{
			name:    "delete names the slug",
			payload: `{"tool_name":"mcp__claude-artifacts__delete_artifact","tool_input":{"slug":"698e950d"},"tool_response":{"ok":true}}`,
			ok:      true,
			change:  Change{Op: OpRemove, Ref: "698e950d"},
		},
		{
			name:    "the connector under another server name",
			payload: `{"tool_name":"mcp__claude_ai_Claude_Artifacts__publish_version","tool_input":{},"tool_response":` + publishResult + `}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Usage dashboard", Slug: "698e950d-fade-430c-b57e-35700d0c8f4c"},
		},
		{
			name:    "delete by URL when the input has no slug",
			payload: `{"tool_name":"mcp__claude-artifacts__delete_artifact","tool_input":{"url":"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w"},"tool_response":{}}`,
			ok:      true,
			change:  Change{Op: OpRemove, Ref: want},
		},
		{
			name:    "two artifacts in one response: the one the call named wins",
			payload: `{"tool_name":"mcp__claude-artifacts__edit_version","tool_input":{"slug":"mine"},"tool_response":{"previous":{"url":"https://claude.ai/artifact/OTHEROTHEROTHER","title":"Other","slug":"other"},"zz":{"url":"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w","title":"Mine","slug":"mine"}}}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Mine", Slug: "mine"},
		},
		{
			name:    "two artifacts, none named: the result's own url before a link in its page text",
			payload: `{"tool_name":"mcp__claude-artifacts__publish_version","tool_input":{},"tool_response":{"aaa":"see https://claude.ai/artifact/OTHEROTHEROTHER","result":{"url":"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w","title":"Mine"}}}`,
			ok:      true,
			change:  Change{Op: OpUpsert, URL: want, Title: "Mine"},
		},
		{name: "a tool with a publish name on a server that is not the connector", payload: `{"tool_name":"mcp__notes__publish_version","tool_input":{},"tool_response":` + publishResult + `}`},
		{name: "no server segment", payload: `{"tool_name":"mcp__publish_version","tool_input":{},"tool_response":` + publishResult + `}`},
		{name: "delete without a slug", payload: `{"tool_name":"mcp__claude-artifacts__delete_artifact","tool_input":{},"tool_response":{}}`},
		{name: "a read tool is not a publish", payload: `{"tool_name":"mcp__claude-artifacts__read_artifact","tool_input":{},"tool_response":` + publishResult + `}`},
		{name: "another tool that prints a link", payload: `{"tool_name":"Bash","tool_input":{},"tool_response":"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w"}`},
		{name: "a publish with no link", payload: `{"tool_name":"mcp__claude-artifacts__publish_files","tool_input":{},"tool_response":{"error":"refused"}}`},
		{name: "a link on another host", payload: `{"tool_name":"mcp__claude-artifacts__publish_files","tool_input":{},"tool_response":{"url":"https://claude.ai.evil.example/artifact/E31UVbqKBfY1v9A9yiJ22w"}}`},
		{name: "malformed JSON", payload: `{"tool_name":`},
		{name: "not an object", payload: `[]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Extract([]byte(tc.payload))
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (%+v)", ok, tc.ok, got)
			}
			if got != tc.change {
				t.Fatalf("change = %+v, want %+v", got, tc.change)
			}
		})
	}
}

func TestNormalizeURL(t *testing.T) {
	good := map[string]string{
		"https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w":            "https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w",
		" https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w#c-x ":      "https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w",
		"https://claude.ai/public/artifacts/698e950d-fade-430c-b57e?a": "https://claude.ai/public/artifacts/698e950d-fade-430c-b57e",
	}
	for in, want := range good {
		if got, ok := NormalizeURL(in); !ok || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	bad := []string{
		"", "claude.ai/artifact/E31UVbqKBfY1", "http://claude.ai/artifact/E31UVbqKBfY1",
		"https://evil.example/artifact/E31UVbqKBfY1", "https://user@claude.ai/artifact/E31UVbqKBfY1",
		"https://claude.ai/chat/E31UVbqKBfY1", "https://claude.ai/artifact/../chat", "javascript:alert(1)",
		"https://claude.ai/artifact/E31UVbqKBfY1/extra",
	}
	for _, in := range bad {
		if got, ok := NormalizeURL(in); ok {
			t.Errorf("NormalizeURL(%q) accepted as %q", in, got)
		}
	}
}

func TestCleanTitle(t *testing.T) {
	if got := CleanTitle(" \n\t "); got != DefaultTitle {
		t.Errorf("empty title = %q", got)
	}
	// Control and text-direction characters never reach the chip.
	if got := CleanTitle("Deploy\u202e plan\x00\x1b[31m\u200b"); got != "Deploy plan[31m" {
		t.Errorf("hostile title = %q", got)
	}
	long := ""
	for i := 0; i < 200; i++ {
		long += "é"
	}
	if got := []rune(CleanTitle(long)); len(got) != maxTitleRunes {
		t.Errorf("long title has %d runes, want %d", len(got), maxTitleRunes)
	}
}
