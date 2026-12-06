package http

import (
	"bytes"
	"encoding/json"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	artURL  = "https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w"
	artURL2 = "https://claude.ai/artifact/ZZZZZZZZZZZZ"
	artSlug = "698e950d-fade-430c-b57e-35700d0c8f4c"
)

// artifactServer is a server with the strip on. raw has no bearer added
// (the channel's routes); authed adds it (the app's routes).
func artifactServer(t *testing.T) (s *Server, pane *pty.Pane, raw, authed *httptest.Server) {
	t.Helper()
	s, pane = newServerWithReporting(t)
	dir := t.TempDir()
	s.Artifacts = artifacts.NewStore(filepath.Join(dir, "artifacts"))
	s.ArtifactSettings = artifacts.NewSettingsStore(filepath.Join(dir, "artifacts-settings.json"))
	raw = httptest.NewServer(s.Router())
	t.Cleanup(raw.Close)
	authed = httptest.NewServer(newTestHandler(t, s))
	t.Cleanup(authed.Close)
	return s, pane, raw, authed
}

// postSigned posts body to a pane route, signed with secret ("" unsigned).
func postSigned(t *testing.T, srv *httptest.Server, path, secret string, body []byte) (int, []byte) {
	t.Helper()
	req, _ := nethttp.NewRequest("POST", srv.URL+path, bytes.NewReader(body))
	if secret != "" {
		sig, ts, nonce := signHookRequest(t, secret, "POST", path, body)
		req.Header.Set(HookAuthHeaderSig, sig)
		req.Header.Set(HookAuthHeaderTs, ts)
		req.Header.Set(HookAuthHeaderNonce, nonce)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func paneArtifacts(t *testing.T, authed *httptest.Server, paneID string) []proto.PaneArtifact {
	t.Helper()
	var d proto.ProjectDetail
	getJSON(t, authed.URL+"/projects/p1?autospawn=false", &d)
	for _, p := range d.Panes {
		if p.ID == paneID {
			return p.Artifacts
		}
	}
	t.Fatalf("pane %s not in project detail", paneID)
	return nil
}

func publishEvent(tool, url, title, slug string) []byte {
	result, _ := json.Marshal(map[string]string{"url": url, "title": title, "slug": slug})
	body, _ := json.Marshal(map[string]any{
		"project_id":    "p1",
		"tool_name":     tool,
		"tool_input":    map[string]any{},
		"tool_response": []map[string]string{{"type": "text", "text": string(result)}},
	})
	return body
}

func TestArtifacts_APublishToolCallPutsAChipOnThePane(t *testing.T) {
	_, pane, raw, authed := artifactServer(t)
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 0 {
		t.Fatalf("a fresh pane has artifacts: %+v", got)
	}
	q := "?kind=post_tool&agent=claude-code"
	if code := postAgentEvent(t, raw.URL, pane, q, publishEvent("mcp__claude-artifacts__publish_files", artURL, "Usage dashboard", artSlug)); code != 200 {
		t.Fatalf("publish event: %d", code)
	}
	if code := postAgentEvent(t, raw.URL, pane, q, publishEvent("mcp__claude-artifacts__publish_files", artURL2, "Deploy plan", "s2")); code != 200 {
		t.Fatalf("second publish event: %d", code)
	}
	got := paneArtifacts(t, authed, pane.ID)
	if len(got) != 2 || got[0].URL != artURL2 || got[1].URL != artURL || got[1].Title != "Usage dashboard" || got[1].Slug != artSlug {
		t.Fatalf("artifacts = %+v", got)
	}

	// A republish moves it to the front without a second chip.
	if code := postAgentEvent(t, raw.URL, pane, q, publishEvent("mcp__claude-artifacts__edit_version", artURL, "Usage dashboard v2", artSlug)); code != 200 {
		t.Fatalf("republish event: %d", code)
	}
	got = paneArtifacts(t, authed, pane.ID)
	if len(got) != 2 || got[0].Title != "Usage dashboard v2" {
		t.Fatalf("after republish = %+v", got)
	}

	// Deleting the artifact takes its chip away.
	del, _ := json.Marshal(map[string]any{"project_id": "p1", "tool_name": "mcp__claude-artifacts__delete_artifact",
		"tool_input": map[string]string{"slug": artSlug}, "tool_response": map[string]bool{"ok": true}})
	if code := postAgentEvent(t, raw.URL, pane, q, del); code != 200 {
		t.Fatalf("delete event: %d", code)
	}
	if got = paneArtifacts(t, authed, pane.ID); len(got) != 1 || got[0].URL != artURL2 {
		t.Fatalf("after delete = %+v", got)
	}
}

func TestArtifacts_OtherEventsAddNothing(t *testing.T) {
	_, pane, raw, authed := artifactServer(t)
	body := publishEvent("mcp__claude-artifacts__publish_files", artURL, "x", "")
	for _, q := range []string{"?kind=pre_tool&agent=claude-code", "?kind=post_tool&agent=codex"} {
		if code := postAgentEvent(t, raw.URL, pane, q, body); code != 200 {
			t.Fatalf("%s: %d", q, code)
		}
	}
	if code := postAgentEvent(t, raw.URL, pane, "?kind=post_tool&agent=claude-code", publishEvent("Bash", artURL, "x", "")); code != 200 {
		t.Fatal(code)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 0 {
		t.Fatalf("artifacts = %+v", got)
	}
}

func TestArtifacts_TheCapIsTheSetting(t *testing.T) {
	_, pane, raw, authed := artifactServer(t)
	if code, body := putJSONStatus(t, authed.URL+"/settings/artifacts", `{"max_per_chat":1}`); code != 200 {
		t.Fatalf("put: %d %s", code, body)
	}
	var st proto.ArtifactSettings
	getJSON(t, authed.URL+"/settings/artifacts", &st)
	if st.MaxPerChat != 1 {
		t.Fatalf("setting = %+v", st)
	}
	if st.MaxPerOrchestrator != artifacts.DefaultMaxPerOrchestrator {
		t.Fatalf("a PUT of the chat limit changed the orchestrator's: %+v", st)
	}
	if code, body := putJSONStatus(t, authed.URL+"/settings/artifacts", `{"max_per_orchestrator":75}`); code != 200 {
		t.Fatalf("put orchestrator limit: %d %s", code, body)
	}
	getJSON(t, authed.URL+"/settings/artifacts", &st)
	if st.MaxPerChat != 1 || st.MaxPerOrchestrator != 75 {
		t.Fatalf("after the orchestrator PUT = %+v", st)
	}
	for _, bad := range []string{`{"max_per_chat":0}`, `{"max_per_chat":101}`, `{"max_per_orchestrator":0}`, `{"max_per_orchestrator":201}`} {
		if code, _ := putJSONStatus(t, authed.URL+"/settings/artifacts", bad); code != 400 {
			t.Errorf("%s: want 400, got %d", bad, code)
		}
	}
	q := "?kind=post_tool&agent=claude-code"
	postAgentEvent(t, raw.URL, pane, q, publishEvent("Artifact", artURL, "one", ""))
	postAgentEvent(t, raw.URL, pane, q, publishEvent("Artifact", artURL2, "two", ""))
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 1 || got[0].Title != "two" {
		t.Fatalf("artifacts = %+v", got)
	}
}

func TestArtifacts_ThePresentAndDismissTools(t *testing.T) {
	_, pane, raw, authed := artifactServer(t)
	present := "/panes/" + pane.ID + "/artifacts/present"
	dismiss := "/panes/" + pane.ID + "/artifacts/dismiss"
	body := []byte(`{"url":"` + artURL + `?utm=1","title":"Decision page"}`)

	code, out := postSigned(t, raw, present, pane.HookSecret, body)
	var resp proto.ArtifactsResponse
	if code != 200 || json.Unmarshal(out, &resp) != nil || len(resp.Artifacts) != 1 || resp.Artifacts[0].URL != artURL || resp.Artifacts[0].Title != "Decision page" {
		t.Fatalf("present: %d %s", code, out)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 1 {
		t.Fatalf("pane artifacts = %+v", got)
	}

	if code, _ := postSigned(t, raw, present, "", body); code != 401 {
		t.Errorf("unsigned present: want 401, got %d", code)
	}
	if code, _ := postSigned(t, raw, present, "0000", body); code != 401 {
		t.Errorf("another secret: want 401, got %d", code)
	}
	// The signature covers the body: the same headers do not carry another one.
	sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", present, body)
	req, _ := nethttp.NewRequest("POST", raw.URL+present, bytes.NewReader([]byte(`{"url":"`+artURL2+`"}`)))
	req.Header.Set(HookAuthHeaderSig, sig)
	req.Header.Set(HookAuthHeaderTs, ts)
	req.Header.Set(HookAuthHeaderNonce, nonce)
	if r, err := nethttp.DefaultClient.Do(req); err != nil || r.StatusCode != 401 {
		t.Errorf("a swapped body: want 401, got %v %v", r, err)
	}
	for _, bad := range []string{`{"url":"https://evil.example/artifact/E31UVbqKBfY1"}`, `{"url":""}`, `{"url":"javascript:alert(1)"}`} {
		if code, _ := postSigned(t, raw, present, pane.HookSecret, []byte(bad)); code != 400 {
			t.Errorf("present %s: want 400, got %d", bad, code)
		}
	}
	if code, _ := postSigned(t, raw, "/panes/nope/artifacts/present", pane.HookSecret, body); code != 404 {
		t.Errorf("unknown pane: want 404, got %d", code)
	}

	code, out = postSigned(t, raw, dismiss, pane.HookSecret, []byte(`{"artifact":"E31UVbqKBfY1v9A9yiJ22w"}`))
	resp = proto.ArtifactsResponse{}
	if code != 200 || json.Unmarshal(out, &resp) != nil || !resp.Removed || len(resp.Artifacts) != 0 {
		t.Fatalf("dismiss: %d %s", code, out)
	}
	code, out = postSigned(t, raw, dismiss, pane.HookSecret, []byte(`{"artifact":"E31UVbqKBfY1v9A9yiJ22w"}`))
	resp = proto.ArtifactsResponse{}
	if code != 200 || json.Unmarshal(out, &resp) != nil || resp.Removed {
		t.Fatalf("dismissing again: %d %s", code, out)
	}
	if code, _ := postSigned(t, raw, dismiss, pane.HookSecret, []byte(`{"artifact":" "}`)); code != 400 {
		t.Errorf("empty dismiss: want 400, got %d", code)
	}
}

func TestArtifacts_TheAppRemovesAChip(t *testing.T) {
	_, pane, raw, authed := artifactServer(t)
	postAgentEvent(t, raw.URL, pane, "?kind=post_tool&agent=claude-code", publishEvent("Artifact", artURL, "one", ""))
	path := "/projects/p1/panes/" + pane.ID + "/artifacts/remove"

	// The app's route is behind the bearer, and not open to the pane's secret.
	if code, _ := postSigned(t, raw, path, pane.HookSecret, []byte(`{"artifact":"`+artURL+`"}`)); code != 401 {
		t.Errorf("remove without the bearer: want 401, got %d", code)
	}
	if code, _ := postJSONStatus(t, authed.URL+"/projects/other/panes/"+pane.ID+"/artifacts/remove", `{"artifact":"`+artURL+`"}`); code != 404 {
		t.Errorf("another project: want 404, got %d", code)
	}
	code, out := postJSONStatus(t, authed.URL+path, `{"artifact":"`+artURL+`"}`)
	var resp proto.ArtifactsResponse
	if code != 200 || json.Unmarshal([]byte(out), &resp) != nil || !resp.Removed {
		t.Fatalf("remove: %d %s", code, out)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 0 {
		t.Fatalf("artifacts = %+v", got)
	}
}

func TestArtifacts_OffWithoutAStore(t *testing.T) {
	s, pane := newServerWithReporting(t)
	raw := httptest.NewServer(s.Router())
	defer raw.Close()
	authed := httptest.NewServer(newTestHandler(t, s))
	defer authed.Close()
	if code := postAgentEvent(t, raw.URL, pane, "?kind=post_tool&agent=claude-code", publishEvent("Artifact", artURL, "one", "")); code != 200 {
		t.Fatalf("event: %d", code)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 0 {
		t.Fatalf("artifacts = %+v", got)
	}
	if code, _ := postSigned(t, raw, "/panes/"+pane.ID+"/artifacts/present", pane.HookSecret, []byte(`{"url":"`+artURL+`"}`)); code != 503 {
		t.Errorf("present: want 503, got %d", code)
	}
	var st proto.ArtifactSettings
	getJSON(t, authed.URL+"/settings/artifacts", &st)
	if st.MaxPerChat != artifacts.DefaultMaxPerChat {
		t.Errorf("default setting = %+v", st)
	}
}

// The hook names the session a tool call belongs to: a call from another
// chat signed with this pane's secret (a `claude` run from its shell, or
// an event replayed after /clear) is not filed under this pane's chat.
func TestArtifacts_AnEventIsFiledUnderTheSessionItNames(t *testing.T) {
	s, pane, raw, authed := artifactServer(t)
	q := "?kind=post_tool&agent=claude-code"
	withSession := func(session string) []byte {
		var m map[string]any
		if err := json.Unmarshal(publishEvent("mcp__claude-artifacts__publish_files", artURL, "Other chat", artSlug), &m); err != nil {
			t.Fatal(err)
		}
		m["session_id"] = session
		b, _ := json.Marshal(m)
		return b
	}
	if code := postAgentEvent(t, raw.URL, pane, q, withSession("another-session")); code != 200 {
		t.Fatalf("event: %d", code)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 0 {
		t.Fatalf("another chat's artifact is on this pane: %+v", got)
	}
	if got, err := s.Artifacts.List(pane.ProjectID, "another-session", 0); err != nil || len(got) != 1 {
		t.Fatalf("not filed under its own session: %+v, %v", got, err)
	}
	own, _ := pane.CurrentSession()
	if code := postAgentEvent(t, raw.URL, pane, q, withSession(own)); code != 200 {
		t.Fatalf("own event: %d", code)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 1 {
		t.Fatalf("the pane's own publish is missing: %+v", got)
	}
}

// Only the two channel routes skip the bearer, and only for POST.
func TestArtifacts_TheAppRoutesNeedTheBearer(t *testing.T) {
	// raw is the router itself: nothing adds a bearer for the caller.
	_, pane, raw, _ := artifactServer(t)
	bare := func(method, path string, body string) int {
		req, _ := nethttp.NewRequest(method, raw.URL+path, bytes.NewReader([]byte(body)))
		resp, err := (&nethttp.Client{}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	cases := []struct{ method, path, body string }{
		{"POST", "/projects/p1/panes/" + pane.ID + "/artifacts/remove", `{"artifact":"x"}`},
		{"GET", "/settings/artifacts", ""},
		{"PUT", "/settings/artifacts", `{"max_per_chat":5}`},
		{"GET", "/panes/" + pane.ID + "/artifacts/present", ""},
		{"POST", "/projects/p1/panes/" + pane.ID + "/artifacts/present", `{}`},
	}
	for _, c := range cases {
		if code := bare(c.method, c.path, c.body); code != nethttp.StatusUnauthorized {
			t.Errorf("%s %s without a bearer = %d, want 401", c.method, c.path, code)
		}
	}
}

func TestArtifacts_ALoweredLimitAppliesToWhatIsShown(t *testing.T) {
	s, pane, raw, authed := artifactServer(t)
	q := "?kind=post_tool&agent=claude-code"
	for _, u := range []string{artURL, artURL2} {
		if code := postAgentEvent(t, raw.URL, pane, q, publishEvent("mcp__claude-artifacts__publish_files", u, "T", "")); code != 200 {
			t.Fatalf("publish: %d", code)
		}
	}
	if err := s.ArtifactSettings.Set(artifacts.Settings{MaxPerChat: 1, MaxPerOrchestrator: 50}); err != nil {
		t.Fatal(err)
	}
	if got := paneArtifacts(t, authed, pane.ID); len(got) != 1 || got[0].URL != artURL2 {
		t.Fatalf("shown after lowering the limit = %+v", got)
	}
}

// The chats list carries each Claude chat's artifacts, for the
// Orchestrate view and the orchestrator's strip.
func TestArtifacts_TheChatsListCarriesThem(t *testing.T) {
	_, pane, raw, authed := artifactServer(t)
	q := "?kind=post_tool&agent=claude-code"
	if code := postAgentEvent(t, raw.URL, pane, q, publishEvent("mcp__claude-artifacts__publish_files", artURL, "Usage dashboard", artSlug)); code != 200 {
		t.Fatalf("publish: %d", code)
	}
	var list proto.ChatsListResponse
	getJSON(t, authed.URL+"/chats", &list)
	found := false
	for _, c := range list.Chats {
		if c.PaneID != pane.ID {
			if len(c.Artifacts) != 0 {
				t.Errorf("chat %s has another chat's artifacts: %+v", c.ID, c.Artifacts)
			}
			continue
		}
		found = true
		if len(c.Artifacts) != 1 || c.Artifacts[0].URL != artURL || c.Artifacts[0].Title != "Usage dashboard" {
			t.Fatalf("chat artifacts = %+v", c.Artifacts)
		}
	}
	if !found {
		t.Fatalf("the pane's chat is not listed: %+v", list.Chats)
	}
}
