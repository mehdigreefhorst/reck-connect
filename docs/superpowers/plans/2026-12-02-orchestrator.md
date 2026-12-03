# Orchestrator Chat and Orchestrate View Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One ordinary Claude pane, the orchestrator, that can find, read, open, resume, close, message and show every chat on the station and on the Mac, plus an Orchestrate view in the satellite that pins it on the left and lists the awake chats on the right.

**Architecture:** Every daemon gains plain chat routes (`/chats…`) over its own panes and sessions. The home daemon (station if configured, else local) additionally runs an `orchestrator.Controller`: a hidden project holding the orchestrator pane, an HTTP MCP endpoint that serves its tools, the view state, and a reporter. The satellite keeps one websocket to the home daemon; it receives view/Show updates over it and executes a fixed list of chat operations against the other daemon on the home daemon's behalf. In the satellite the Orchestrate view is a synthetic layout tree fed to the existing single `PaneLayout`, so a chat's terminal is re-attached there exactly as it is on a project switch today.

**Tech Stack:** Go 1.26 (`daemon/internal/...`, chi, nhooyr websocket, `github.com/modelcontextprotocol/go-sdk`), TypeScript (`proto/proto.ts`, `client-core`, `satellite/renderer`, `satellite/main`), vitest, Playwright.

**Spec:** `docs/superpowers/specs/2026-12-02-orchestrator-design.md`

## Global Constraints

- Branch `feat/orchestrator`, worktree `.claude/worktrees/orchestrator`, based on `main` (it was stacked on `feat/hibernate-idle-panes`, PR #203, which has since merged; the branch was rebased). Commit messages: `<type>: <description>`.
- Hidden project id, exact: `__reck_orchestrator__`. Orchestrator folder: `.orchestrator/` under the home daemon's project root (`Manager.PermittedProjectPrefix()`).
- Home daemon: station when `settings.station.enabled`, otherwise local. One orchestrator per satellite; no failover.
- The orchestrator's tools must not be a child process of its `claude` (a child blocks hibernation). They are an HTTP MCP endpoint in the daemon, server name `reck`.
- The orchestrator launches with `--dangerously-skip-permissions`. No code path may raise a permission dialog for it.
- `DAEMON_TOKEN` is never added to the orchestrator pane's environment. Its tool credential is `RECK_ORCH_TOKEN`, generated in memory at daemon start.
- Report-back: default **on**, held in one place (daemon flag `--report-back-default`, default `true`). Batch window 10 s. Composing window 60 s.
- Report line, exact: `[reck report] <project> / <chat name>: <finished|needs you|failed> — "<last message, shortened to 300 chars>"`
- Awake rule: a Claude chat is awake unless `PaneStateHibernated`. A Codex chat, or any chat when `--hibernate-after 0`, is awake when its last activity is within the hibernate threshold (75 min when the flag is 0). Shell panes are never awake for this purpose.
- The bridge forwards only these operations, exact names: `chats.list`, `chats.search`, `chats.read`, `projects.list`, `pane.create`, `pane.resume`, `pane.close`, `pane.input`, `pane.report_back`, `project.unarchive`.
- Colour for everything Orchestrate: `var(--wes-rose)`. No new colour variables.
- Rail changes keep `docs/reference/sidebar-spec.md` invariants (branch `docs/sidebar-rail-spec`): no layout box changes between expanded and mini, x = 24 centre line, crossfade timings.
- Wire types live in `proto/proto.go`, `proto/proto.ts` and `proto/proto.md` together (`proto_contract_test.go` checks the pair).
- Do not start `reck-stationd` by hand to verify; use `go test`. Set `RECK_E2E_PORT` for Playwright (port 5173 is used by another project).
- Known local failures on clean `main`, not regressions: rsync-copy and project-push tests; usage-view quota-forecast tests between about 22:30 and 08:00.
- PRs go to the `mehdigreefhorst` fork and close their issue with `Closes #N` in the body.

## Review Focus

1. **A report must never be typed into the user's half-written message.** The user is dictating to the orchestrator when a chat finishes. Pinned in Task 7.
2. **The other daemon disappears mid-request.** The Mac sleeps while the orchestrator is searching; the tool must return a clear "Mac not connected" result within a bounded time, not hang the orchestrator's turn. Pinned in Tasks 5 and 6.
3. **The same chat must not get two tabs.** A chat that is both awake and placed, or shown twice in a row, appears once. Pinned in Task 9.
4. **Orchestrate view state must not leak into a project's saved layout.** Opening the view, removing a tab or switching format must leave every project's saved tree byte-identical. Pinned in Task 12.
5. **A report from the orchestrator about itself, or a report loop.** The orchestrator pane never reports; a chat the orchestrator just messaged reports once per finished turn, not once per report delivered. Pinned in Tasks 3 and 7.

---

## Amendments from the plan review (2026-12-02)

A reviewer checked this plan against the code. Where an amendment and a task below disagree, **the amendment wins**. Each names the task it changes.

**Base branch.** `feat/orchestrator` is stacked on `feat/hibernate-idle-panes` (PR #203, built, not yet merged), not on `main`. Rebase when #203 merges. Task 1 Step 1's check is: `grep -c "func (m \*Manager) DeliverInput" daemon/internal/pty/manager_hibernate.go` prints `1`.

**A1 — Awake rule follows the live hibernation setting (Task 1).** Hibernation is a runtime setting, off by default. `Lister.AwakeWithin` is replaced by `Lister.Awake func() (byState bool, within time.Duration)`, evaluated on every `List`: when `Manager.HibernationSettings().Enabled`, a Claude chat is awake unless hibernated; otherwise (and always for Codex) a chat is awake when its last activity is within `within` (`AfterSeconds`, or 75 min when that is 0). Export `func (m *Manager) LastActivity(p *Pane) time.Time` (today `lastActivity`). Add `TestList_AwakeWhenHibernationOff`: setting off, running Claude pane quiet for 3 h → `Awake` false.

**A2 — Chat ids survive restarts (Tasks 1, 5, 9).** A Claude chat's id is always `<machine>|<project>|s:<session_id>`, live or closed. Only Codex chats use `p:<pane_id>`. `Chat.PaneID` still carries the current pane. Placed and Show ids therefore survive a daemon restart. Satellite tab ids become `o_<chatId>`.

**A3 — `Lister` needs `ClaudeProjectsDir string`** (Task 1), from `Manager`'s existing resolution, for `FindTranscriptUnderProject`.

**A4 — Search includes archived projects (Task 2).** Drop `includeArchived` everywhere (route, `Backend`, tool). Hits in archived projects are always returned and marked. `TestSearch_ArchivedOnlyWhenAsked` becomes `TestSearch_ArchivedHitsMarked`.

**A5 — Report wiring is testable (Task 3).** The event-to-report wiring is `func chats.NewEventReporter(m *pty.Manager, log *ReportLog, l *Lister) func(p *pty.Pane, e events.Event)`, registered with `OnPaneEvent` from both `main.go` and the http test server helper. `GET /chats/reports` returns `{"epoch": "<random per process>", "reports": [...]}`; a client whose stored epoch differs resets its cursor to 0 (Task 13 `ReportRelay` test: "resets its cursor when the epoch changes").

**A6 — The controller runs on every daemon (Tasks 4, 5).** A daemon cannot know it is "home"; the satellite decides. `orchestrator.New` and the `/orchestrator/*` routes exist on station and local daemons alike; the pane starts only when a satellite calls `/orchestrator/open`.
- Folder root: `config.ManagedProjectsRoot` in station mode; `<user config dir>/reck/orchestrator-root` in local mode. Not `PermittedProjectPrefix()`.
- Machine id: `"station"` in station mode; in local mode `"local:" + <id>` where `<id>` is a random 8-hex id persisted beside `projects.toml`. `/health` gains `"machine"`. The satellite reads it for `hello`. Not `os.Hostname()`.

**A7 — The hidden project is protected (Task 4).** `EnsureDefaultPane`, `RemoveProject`, `ArchiveProject` and `AddProject` refuse an id for which `IsHiddenProjectID` is true (`GET /projects/__reck_orchestrator__` must not autospawn a plain pane; `DELETE` must not remove the folder). Tests: `TestHiddenProject_NoAutospawn`, `TestHiddenProject_CannotBeRemovedOrArchived`. The tools refuse any chat or project id in a hidden project.

**A8 — Nothing is typed into a terminal that is not ready (Tasks 6, 7).** Add `func (p *pty.Pane) ReadyForInput() bool`: true when the pane is hibernated, or when it has recorded a `session_start` event since its last (re)start and its agent state is not `attention`.
- Reporter delivers only when `ReadyForInput()` and the agent state is not `working`. This keeps a report out of the folder-trust question and out of a permission prompt. Tests: `TestReporter_HoldsBeforeSessionStart`, `TestReporter_HoldsOnAttention`.
- `send_message` to a chat in `attention` is refused with: "That chat is waiting on a question or permission prompt. Answer it there, or tell me exactly what to reply." Test: `TestSendMessage_AttentionRefused`.
- `open_chat` with a first message creates the pane, waits for its `session_start` (15 s limit), then sends. Test with a fake backend that records order and a pane that becomes ready late.
- The bracketed paste and the `"\r"` are two separate writes.

**A9 — Sending has one route with full semantics (Tasks 3, 6, 13).** New `POST /chats/send {chat_id, text}` → `{queued: bool}` implementing the rules above and the Codex-busy refusal. `LocalBackend.SendInput` and the bridge op `pane.input` both use it, so a peer send behaves the same as a local one.

**A10 — The bridge has ten operations (Global Constraints, Task 13).** Add `projects.list`. `list_projects` merges both machines, deduplicated by project id, preferring the station's name (the local daemon mirrors projects with name = id).

**A11 — The channel carries the orchestrator's stoplight and detects a dead peer (Task 5).** `OrchViewMessage` gains `Stoplight Stoplight \`json:"stoplight"\`` and `Machine string \`json:"machine"\`` (the daemon's own machine id); a change of stoplight pushes a view message. The daemon pings each peer every 10 s and drops one that misses a pong, failing its in-flight calls with `ErrPeerUnavailable`. Test: `TestPeer_DroppedAfterMissedPing`. The satellite never fetches `GET /projects/__reck_orchestrator__` for the stoplight.

**A12 — MCP transport (Task 6).** Use the SDK's stateless JSON-response mode, not SSE: the server's 45 s `WriteTimeout` would cut a stream. Task 4 Step 5 additionally verifies that `${RECK_ORCH_TOKEN}` is expanded in a `--mcp-config` file (start `claude -p` against a throwaway HTTP server that logs the `Authorization` header).

**A13 — Satellite corrections (Tasks 9–12).**
- No `Tab.sleeping`: reuse the hibernation branch's `getPaneSleep(paneId)` for the sleeping tab style.
- `buildOrchTabs` takes `hidden: Map<string, number>` (chat id → time hidden).
- Extend `primaryHost` in `config.ts` (line ~438) for the home host; do not add `homeHost`.
- A Show for a chat whose machine is neither the home daemon's nor this satellite's local machine is ignored (two Macs on one station).
- With no other daemon enabled, the bridge answers every request "machine not connected" and the relay does not run.
- The rail mark loses `aria-hidden` in mini mode and gets a 24×24 hit area (a transparent `::before`); the visible diamond stays 11 px.
- The orchestrator's stoplight on the button is the standard stoplight dot with a 2 px `var(--app-bg)` ring, so a red dot stays visible on the rose button.
- Layout assertions (`offsetHeight`, sticky position) are meaningless in jsdom: the Task 10 "sticky" check and the Task 11 "identical layout box" check move to the browser e2e in Task 15. The vitest versions assert classes and attributes only.

**A14 — Every `currentProjectId` site in `boot.ts` (Task 12 Step 4).** In addition to the sites listed there, while the view is open:
- `ProjectRefresher.onResult` (line ~3273): do not auto-select the first project when `currentProjectId` is null.
- These guard on `currentProjectId` and return early; each must resolve the project with `orch.projectIdForPane(paneId) ?? currentProjectId` instead: seen-ack (~341, ~348), `onTreeChange` (~1586, so the split ratio persists to the orchestrate settings), rename (~1659), detach (~1875, ~2445), the title refresher (~1922), transcript and image project ids (~1238, ~1427).
- Before wiring, run `grep -n "currentProjectId" satellite/renderer/src/boot.ts` and classify every hit as "project view only" or "needs the fallback"; record the list in the commit message.
- Add to `controller.test.ts`: "a project refresh while the view is open does not select a project".

**A15 — "One pane, two places" is a re-attach, not a move (Task 12).** The satellite has one `PaneLayout`; switching views disposes the outgoing terminals and attaches new ones, replaying scrollback, exactly as a project switch does today. So a pane never has two terminals at once, which is the property the spec needs. The spec is updated to say this.

**A16 — New Task 15a before Task 15: browser e2e mocks.** `satellite/e2e/` has no daemon mocks (`smoke.spec.ts` only checks settings). Create `satellite/e2e/mock-daemons.ts`: `startMockDaemon(opts: { machine: string; projects: Project[]; chats: Chat[] }): Promise<{ url: string; requests: Recorded[]; pushView(v): void; close(): Promise<void> }>` serving `/health`, `/projects`, `/projects/:id`, `/chats`, `/orchestrator/open`, `/orchestrator/view/remove`, `/ws/orchestrator` and a pane websocket that sends `hello` then idles. Its own test: the satellite boots against two mocks and shows both hosts connected. Commit `test(e2e): mock daemons for two hosts`.

**A17 — Docs corrections (Task 15 Step 4).** The spec's constraint line about a "loopback exemption" and its risk line saying the local daemon "runs without a token" are wrong: the exemption was removed and the local daemon uses a per-spawn token. Correct both in the spec and write `docs/concepts/auth.md` accordingly.

**A18 — New final Task 16: verify in the real app with computer use.** After Task 15, on a satellite built with `pnpm package` and pointed at the real station:
- [ ] Build and install per the satellite macOS install notes (`pnpm package`, not `pnpm dist`), with the station daemon rebuilt from this branch.
- [ ] Using computer use on the Reck Connect Satellite app, take a screenshot after each step and compare with the expected result:
  1. Click "Orchestrate" in the rail → the view opens, the orchestrator tab is pinned at the far left in rose, no project row is selected.
  2. Collapse the rail; click the diamond → the view opens and the rail stays collapsed.
  3. Ask the orchestrator: "Which chats are open right now?" → it lists chats from the station (and the Mac, if a local chat exists) by project and name.
  4. Ask it to find a closed chat by a phrase from its content and show it → a new tab appears right of the orchestrator and becomes active.
  5. Ask it to send a short message to that chat → the text appears in that chat's terminal and the chat responds.
  6. Open the same chat from its project in the rail → same scrollback and input; go back to Orchestrate → still there.
  7. Click × on that chat's tab in Orchestrate → it leaves the view; the chat is still open under its project.
  8. Let a chat with "Report to orchestrator" on finish a turn → within about 15 s a `[reck report]` line reaches the orchestrator and it replies.
  9. Switch the split button → format changes between split and single; the orchestrator tab stays visible while the strip scrolls.
  10. Ask it to edit a file in a project without having asked for that change → it asks first; then confirm → it edits.
  11. Detach the orchestrator pane into its own window and re-attach it → both work.
- [ ] Record every step's outcome, including failures, in the PR description. A failed step is a bug to fix (back through systematic debugging), not a note.

---

## File map

| File | Responsibility |
|---|---|
| `daemon/internal/chats/chats.go` (new) | Chat model, ids, listing over manager + session store, awake rule |
| `daemon/internal/chats/transcript.go` (new) | Read last N messages of a Claude transcript; search transcripts |
| `daemon/internal/chats/reports.go` (new) | Report-back flag resolution and the bounded report log |
| `daemon/internal/http/chats.go` (new) | `/chats`, `/chats/search`, `/chats/read`, `/chats/reports`, `/panes/{id}/report-back` |
| `daemon/internal/orchestrator/controller.go` (new) | Hidden project, pane lifecycle, folder, token |
| `daemon/internal/orchestrator/files.go` (new) | CLAUDE.md template, role prompt, settings + pre-edit hook, MCP config |
| `daemon/internal/orchestrator/view.go` (new) | Placed set, Show sequence, persistence |
| `daemon/internal/orchestrator/peer.go` (new) | Satellite websocket: view pushes, bridge request/response |
| `daemon/internal/orchestrator/tools.go` (new) | The thirteen tools over a `Backend` (local or peer) |
| `daemon/internal/orchestrator/mcp.go` (new) | MCP endpoint wiring the tools |
| `daemon/internal/orchestrator/reporter.go` (new) | Hold, batch and deliver report lines |
| `daemon/internal/http/orchestrator.go` (new) | `/orchestrator/*` routes and `/ws/orchestrator` |
| `satellite/renderer/src/orchestrate/home-host.ts` (new) | Which host is home |
| `satellite/renderer/src/orchestrate/view-model.ts` (new) | Membership, order, pointer freeze |
| `satellite/renderer/src/orchestrate/tree.ts` (new) | Build the format A / B layout tree |
| `satellite/renderer/src/orchestrate/channel.ts` (new) | Websocket to the home daemon |
| `satellite/renderer/src/orchestrate/bridge.ts` (new) | Execute a bridge operation on the other daemon |
| `satellite/renderer/src/ui/pane-layout.ts`, `ui/rail.ts`, `ui/paneControls.ts`, `boot.ts`, `styles.css` | Pinned tab, project tag, button, toggle, wiring |

---

## Phase 1 — Chat routes on every daemon

### Task 1: Chat model and listing

**Files:**
- Create: `daemon/internal/chats/chats.go`, `daemon/internal/chats/chats_test.go`, `daemon/internal/http/chats.go`, `daemon/internal/http/chats_test.go`
- Modify: `proto/proto.go`, `proto/proto.ts`, `proto/proto.md`, `daemon/internal/http/router.go` (route registration, next to `/projects/{id}/sessions`)

**Interfaces:**
- Consumes (hibernation branch): `proto.PaneStateHibernated`, `(*pty.Manager).DeliverInput(pane *pty.Pane, data []byte) error`, `(*pty.Pane).LastInputAt() time.Time`, `(*pty.Pane).StartedAt() time.Time`, the manager's hibernate threshold.
- Produces:

```go
// proto
type ChatState string // "running" | "asleep" | "closed"
type Chat struct {
	ID           string     `json:"id"`            // "<machine>|<project_id>|p:<pane_id>" or "…|s:<session_id>"
	Machine      string     `json:"machine"`       // "station" or "local:<name>"; filled by the caller of chats.List
	ProjectID    string     `json:"project_id"`
	ProjectName  string     `json:"project_name"`
	Archived     bool       `json:"archived,omitempty"`
	Name         string     `json:"name"`
	Kind         PaneKind   `json:"kind"`
	State        ChatState  `json:"state"`
	AgentState   AgentState `json:"agent_state,omitempty"`
	Awake        bool       `json:"awake,omitempty"`
	LastActiveAt string     `json:"last_active_at"` // RFC3339
	PaneID       string     `json:"pane_id,omitempty"`
	SessionID    string     `json:"session_id,omitempty"`
	ReportBack   bool       `json:"report_back,omitempty"`
}
type ChatsListResponse struct{ Chats []Chat `json:"chats"` }

// package chats
type Source interface { // satisfied by *pty.Manager; narrow so tests can fake it
	Projects() []proto.Project
	PanesInProject(id string) []*pty.Pane
	Sessions() *sessions.Store
	SessionLabel(projectID string, e sessions.Entry) string
}
type Lister struct { Src Source; Machine string; AwakeWithin time.Duration; Now func() time.Time; LastActivity func(*pty.Pane) time.Time; ReportBack func(*pty.Pane) bool }
type Filter struct { ProjectID string; States []proto.ChatState; AwakeOnly bool }
func (l *Lister) List(f Filter) ([]proto.Chat, error)
func MakeID(machine, projectID, paneID, sessionID string) string
func ParseID(id string) (machine, projectID, paneID, sessionID string, err error)
```

- [ ] **Step 1: Confirm the hibernation symbols exist**

Run: `grep -n "PaneStateHibernated\|func (m \*Manager) DeliverInput\|func (p \*Pane) LastInputAt" -r proto daemon/internal/pty`
Expected: three hits. If any is missing, stop: this branch has not been rebased onto merged hibernation.

- [ ] **Step 2: Write the failing tests** in `chats_test.go` with a fake `Source`:

```go
func TestList_StatesAndAwake(t *testing.T)
// Source: project "p1" with a running Claude pane, a hibernated Claude pane, a shell pane,
// a Codex pane last active 10m ago, a Codex pane last active 3h ago; session store holds one
// closed Claude session (no live pane). AwakeWithin = 75m.
//   running Claude → State "running", Awake true
//   hibernated     → State "asleep",  Awake false
//   shell          → not listed at all
//   Codex 10m      → Awake true;  Codex 3h → Awake false
//   closed session → State "closed", PaneID "", SessionID set, Awake false
//   a session whose pane is live is listed once (as the pane), not twice.

func TestList_HiddenProjectExcluded(t *testing.T)
// a pane in "__reck_orchestrator__" never appears.

func TestList_Filter(t *testing.T)
// ProjectID filter; States filter {"closed"}; AwakeOnly.

func TestList_ArchivedProjectChatsMarked(t *testing.T)
// project with Archived true → its closed sessions listed with Archived true.

func TestIDRoundTrip(t *testing.T)
// MakeID("local:mbp","p1","","sess") parses back; a project id containing "|" is rejected by MakeID's caller contract (ParseID returns error on wrong field count).
```

- [ ] **Step 3: Run** `go test ./daemon/internal/chats/` — Expected: FAIL, package does not compile.

- [ ] **Step 4: Implement `chats.go`.** `Name` is the pane's display name, else `SessionLabel`. `LastActiveAt` for a live pane is `LastActivity(pane)`; for a closed session `Entry.LastActiveAt`. Results are sorted by `LastActiveAt` descending.

- [ ] **Step 5: Add the route** `GET /chats?project_id=&state=running,asleep,closed&awake=1` in `http/chats.go` (`func (s *Server) handleChats`), with a `Server.Chats *chats.Lister` field built in `cmd/reck-stationd/main.go`. `Machine` is `"station"` in station mode and `"local:" + os.Hostname()` in local mode. Test in `http/chats_test.go`: `TestChatsRoute_ListsAndFilters` (200 with the fake panes from `newServer(t)`; bad `state` value → 400; no bearer → 401).

- [ ] **Step 6: Run** `go test ./daemon/... ./proto/...` — Expected: PASS (including `proto_contract_test.go`).

- [ ] **Step 7: Commit** `feat(daemon): list chats across projects`

### Task 2: Read and search transcripts

**Files:**
- Create: `daemon/internal/chats/transcript.go`, `daemon/internal/chats/transcript_test.go`, fixtures under `daemon/internal/chats/testdata/`
- Modify: `daemon/internal/http/chats.go`, `proto/proto.{go,ts,md}`

**Interfaces:**
- Produces:

```go
type ChatMessage struct { Role string `json:"role"`; Text string `json:"text"`; At string `json:"at,omitempty"` } // role: "user" | "assistant"
type ChatReadResponse struct { Chat Chat `json:"chat"`; Messages []ChatMessage `json:"messages"`; Terminal string `json:"terminal,omitempty"` }
type ChatSearchHit struct { Chat Chat `json:"chat"`; Snippet string `json:"snippet"`; MatchedName bool `json:"matched_name,omitempty"` }
type ChatSearchResponse struct { Hits []ChatSearchHit `json:"hits"`; Truncated bool `json:"truncated,omitempty"` }

func ReadMessages(transcriptPath string, lastN int) ([]proto.ChatMessage, error)
func LastAssistantText(transcriptPath string) (string, error)
func (l *Lister) Search(query string, limit int, includeArchived bool) (hits []proto.ChatSearchHit, truncated bool, err error)
const DefaultSearchLimit = 20
const MaxSearchLimit = 50
```

- [ ] **Step 1: Write the failing tests.** Fixture `testdata/session.jsonl`: real Claude Code transcript lines (copy six lines from any `~/.claude/projects/*/*.jsonl`, scrubbed), containing two user messages, two assistant text messages, one assistant message whose content is only a `tool_use`, and one `summary` line.

```go
func TestReadMessages_LastN(t *testing.T)
// lastN=3 → the last three user/assistant TEXT messages in order; tool_use-only and summary lines skipped;
// an assistant message with text + tool_use contributes its text only.
func TestReadMessages_TruncatedLastLine(t *testing.T)
// file ends mid-line (Claude is appending) → no error, partial line ignored.
func TestLastAssistantText(t *testing.T)
func TestSearch_NameAndContent(t *testing.T)
// two sessions; query matches one's display name and the other's transcript text →
// name match ranked first with MatchedName true; content hit carries a snippet of at most 200 chars around the match.
func TestSearch_CaseInsensitiveAndLimit(t *testing.T)
// 30 matching sessions, limit 20 → 20 hits, truncated true. limit 0 → DefaultSearchLimit; limit 500 → MaxSearchLimit.
func TestSearch_ArchivedOnlyWhenAsked(t *testing.T)
func TestSearch_EmptyQueryRejected(t *testing.T) // error, no scan
```

- [ ] **Step 2: Run** `go test ./daemon/internal/chats/` — Expected: FAIL.

- [ ] **Step 3: Implement.** Transcript location via `sessions.FindTranscriptUnderProject(claudeProjectsDir, cwd, sessionID)`. Search is a streaming, case-insensitive substring scan in Go over each candidate transcript (no shelling out to `rg`: the Pi may not have it and a child process is not needed for a few hundred files). One hit per chat. Stop scanning a file at its first match. Codex chats are searched by name only.

- [ ] **Step 4: Add routes** `GET /chats/read?chat=<id>&messages=<n>` (default 20, max 100; for a live pane also fills `Terminal` from `pane.ReplayTail(8192)`) and `GET /chats/search?q=&limit=&include_archived=1`. Tests: `TestChatsRead_*` (unknown chat → 404; chat id for another machine → 400), `TestChatsSearch_*` (missing `q` → 400).

- [ ] **Step 5: Run** `go test ./daemon/... ./proto/...` — Expected: PASS.

- [ ] **Step 6: Commit** `feat(daemon): read and search chat transcripts`

### Task 3: Report-back flag and report log

**Files:**
- Create: `daemon/internal/chats/reports.go`, `daemon/internal/chats/reports_test.go`
- Modify: `daemon/internal/sessions/sessions.go` (`Entry.ReportBack *bool \`json:"report_back,omitempty"\``, `SetReportBack`), `daemon/internal/pty/manager.go` (`OnPaneEvent`), `daemon/internal/http/router.go` (`handleAgentEvent` calls the callback after `pane.RecordEvent`), `daemon/internal/http/chats.go`, `daemon/cmd/reck-stationd/main.go` (flag), `proto/proto.{go,ts,md}` (`Pane.ReportBack bool \`json:"report_back"\``)

**Interfaces:**
- Produces:

```go
func (s *sessions.Store) SetReportBack(projectID, identity string, v *bool) error
func (m *pty.Manager) OnPaneEvent(cb func(p *pty.Pane, e events.Event)) // one callback; later call replaces
func (m *pty.Manager) PaneReportBack(p *pty.Pane) bool                   // entry override, else the default; false for shell and for the hidden project

// in proto, so websocket messages can carry it without proto importing chats
type ChatReport struct { Seq uint64 `json:"seq"`; ChatID string `json:"chat_id"`; Project string `json:"project"`; ChatName string `json:"chat_name"`; Outcome string `json:"outcome"`; Last string `json:"last"`; At string `json:"at"` } // outcome: "finished" | "needs you" | "failed"
type ReportLog struct{ /* ring of 256 */ }
func NewReportLog() *ReportLog
func (l *ReportLog) Add(r proto.ChatReport) proto.ChatReport          // assigns Seq
func (l *ReportLog) After(seq uint64) []proto.ChatReport
func (l *ReportLog) Subscribe(cb func(proto.ChatReport))     // in-process consumer (the home daemon's reporter)
func OutcomeFor(kind events.Kind) (string, bool)   // stop→finished, stop_failure→failed, permission_request|elicitation→needs you; others → false
```

- [ ] **Step 1: Write the failing tests**

```go
func TestSetReportBack_RoundTrips(t *testing.T) // nil → field omitted; &false persisted across store reload
func TestPaneReportBack_DefaultAndOverride(t *testing.T)
// default true: Claude pane with no override → true; override false → false;
// shell pane → false; pane in "__reck_orchestrator__" → false; default false + override true → true.
func TestOutcomeFor(t *testing.T) // table over every events.Kind
func TestReportLog_AfterAndWrap(t *testing.T) // 300 adds → After(0) returns the last 256, seqs strictly increasing
func TestAgentEvent_ProducesReport(t *testing.T)
// http test: signed stop event for a Claude pane with report-back on and a transcript whose last
// assistant text is 500 chars → GET /chats/reports?after=0 returns one report, Outcome "finished",
// Last is 300 chars. pre_tool event → no report. Pane with report-back off → no report.
func TestReportBackEndpoint(t *testing.T)
// POST /panes/{id}/report-back {"report_back":false} → 200 echo; project detail shows report_back false;
// shell pane → 400; unknown pane → 404.
```

- [ ] **Step 2: Run** `go test ./daemon/...` — Expected: FAIL.

- [ ] **Step 3: Implement.** Flag `--report-back-default` (bool, default `true`) stored on `ManagerConfig.ReportBackDefault`. The event callback is wired in `main.go`: on an event with an outcome and `PaneReportBack(p)`, build the `proto.ChatReport` (`Last` from `chats.LastAssistantText`, empty for Codex) and `Add` it. Routes: `POST /panes/{pane_id}/report-back`, `GET /chats/reports?after=<seq>`.

- [ ] **Step 4: Run** `go test ./daemon/... ./proto/...` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(daemon): per-chat report-back flag and report log`

---

## Phase 2 — The orchestrator on the home daemon

### Task 4: Orchestrator pane, folder and files

**Files:**
- Create: `daemon/internal/orchestrator/controller.go`, `files.go`, `controller_test.go`, `files_test.go`, `daemon/internal/orchestrator/pre-edit-hook.sh` (embedded), `daemon/internal/http/orchestrator.go`, `daemon/internal/http/orchestrator_test.go`
- Modify: `daemon/internal/pty/manager.go` (`EnsureHiddenProject`), `daemon/cmd/reck-stationd/main.go`, `daemon/internal/http/router.go`, `proto/proto.{go,ts,md}`

**Interfaces:**
- Produces:

```go
const ProjectID = "__reck_orchestrator__"
func (m *pty.Manager) EnsureHiddenProject(id, name, cwd, preamble string) error // in-memory only; never written to projects.toml; id must satisfy IsHiddenProjectID

type Controller struct{ /* … */ }
type Config struct { Manager *pty.Manager; Root string /* project root */; DaemonURL string; Now func() time.Time }
func New(cfg Config) (*Controller, error)       // registers the hidden project, generates the token; starts no process
func (c *Controller) Folder() string            // <Root>/.orchestrator
func (c *Controller) Token() string
func (c *Controller) Ensure(cols, rows int) (*pty.Pane, error) // idempotent; concurrent calls share one start
func (c *Controller) Pane() (*pty.Pane, bool)
func (c *Controller) Reset() error               // close the pane, forget the stored session; next Ensure starts fresh

// proto
type OrchestratorOpenResponse struct { ProjectID string `json:"project_id"`; PaneID string `json:"pane_id"` }
```

- [ ] **Step 1: Write the failing tests** (fake-claude script, as `restore_orphans_test.go` does)

```go
func TestEnsure_WritesFilesOnceAndStarts(t *testing.T)
// first Ensure: Folder() exists; CLAUDE.md contains the three headings "## Projects", "## How I work",
// "## How I want things handled"; .claude/settings.json has a PreToolUse hook with matcher
// "Edit|Write|MultiEdit|NotebookEdit"; mcp.json is
//   {"mcpServers":{"reck":{"type":"http","url":"<DaemonURL>/orchestrator/mcp","headers":{"Authorization":"Bearer ${RECK_ORCH_TOKEN}"}}}}
// argv contains "--dangerously-skip-permissions", "--mcp-config", "<Folder>/mcp.json";
// child env has RECK_ORCH_TOKEN=<Token()> and no DAEMON_TOKEN.
func TestEnsure_NeverOverwritesClaudeMd(t *testing.T) // user-edited CLAUDE.md survives a second Ensure and a Reset
func TestEnsure_Idempotent(t *testing.T)              // 10 concurrent Ensure calls → one pane, one process start
func TestEnsure_ResumesStoredSession(t *testing.T)    // after pane exit, Ensure passes --resume <same session id>
func TestReset_StartsFresh(t *testing.T)              // new session id; old transcript untouched
func TestHiddenProject_NotListedNotPersisted(t *testing.T) // absent from Projects() and from projects.toml after a config rewrite
func TestPreEditHook(t *testing.T)
// run the embedded script with stdin JSON {session_id:"s", tool_name:"Edit", tool_input:{file_path:P}}:
//   P = <Folder>/CLAUDE.md                → exit 0, empty stdout
//   P = /other/file.go, first call        → stdout JSON with permissionDecision "deny" and the exact reason below
//   same P, same session, second call     → exit 0, empty stdout
//   same P after 10 minutes (fake clock via RECK_HOOK_NOW env) → deny again
func TestOpenAndResetRoutes(t *testing.T) // POST /orchestrator/open → 200 with pane id; twice → same pane id; POST /orchestrator/reset → 200
```

- [ ] **Step 2: Run** `go test ./daemon/internal/orchestrator/ ./daemon/internal/http/` — Expected: FAIL.

- [ ] **Step 3: Implement.**
  - Launch goes through `Manager.CreatePaneWith(ProjectID, proto.PaneKindClaude, cols, rows, CreatePaneOptions{ExtraArgs, ExtraEnv, ResumeSessionID})`. If `ValidateClaudeExtraArgs` rejects `--mcp-config` or the permission flag, add an internal allowance for the hidden project only; do not loosen validation for user panes.
  - The role prompt is the hidden project's preamble. Its text states: the role; that the `mcp__reck__*` tools are how it acts; the six rules under "Rules of conduct" in the spec, verbatim in meaning; that lines starting `[reck report]` are notifications.
  - Pre-edit hook: a deny-once gate. Claude Code delivers a reminder-only hook result after the edit has run, so the question has to arrive as a refusal the model reads before retrying. State is a file per session under `<Folder>/.hook-state/`, keyed by file path, valid 10 minutes. Deny reason, exact:
    `Reck check: did the user actually ask for this change to <path>? If they did, retry the same edit. If they did not, ask them first.`
    Hook output shape: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"…"}}`.
  - The daemon does not edit `~/.claude.json`. The first time the orchestrator starts in its new folder, Claude Code shows its own folder-trust question inside the pane; the user answers it once there.

- [ ] **Step 4: Run the tests** — Expected: PASS.

- [ ] **Step 5: Verify the hook against real Claude Code** (docs do not state that PreToolUse hooks run in bypass mode). In a scratch folder containing the generated `.claude/settings.json`:
  Run: `claude -p --dangerously-skip-permissions "create a file named probe.txt containing hi"`
  Expected: the first Write is refused with the Reck check reason and `probe.txt` exists only after a retry. If the hook does not run in bypass mode, stop and report: the pre-edit check needs a different mechanism and that is a design question.

- [ ] **Step 6: Commit** `feat(daemon): orchestrator pane, folder and pre-edit check`

### Task 5: View state and the satellite channel

**Files:**
- Create: `daemon/internal/orchestrator/view.go`, `peer.go`, `view_test.go`, `peer_test.go`
- Modify: `daemon/internal/http/orchestrator.go`, `daemon/internal/http/router.go` (`/ws/orchestrator` uses the same subprotocol bearer check as `/ws/{id}/{pane_id}`), `proto/proto.{go,ts,md}`

**Interfaces:**
- Produces:

```go
// proto — websocket messages, discriminated by "type"
type OrchViewMessage struct { Type string `json:"type"` /* "view" */; PaneID string `json:"pane_id,omitempty"`; Placed []string `json:"placed"`; Show *OrchShow `json:"show,omitempty"` }
type OrchShow struct { ChatID string `json:"chat_id"`; Seq uint64 `json:"seq"` }
type OrchHello struct { Type string `json:"type"` /* "hello" */; Machine string `json:"machine"` /* the satellite's local machine id, "" if no local daemon */ }
type OrchBridgeRequest struct { Type string `json:"type"` /* "bridge_request" */; ID string `json:"id"`; Op string `json:"op"`; Args json.RawMessage `json:"args"` }
type OrchBridgeResponse struct { Type string `json:"type"` /* "bridge_response" */; ID string `json:"id"`; OK bool `json:"ok"`; Result json.RawMessage `json:"result,omitempty"`; Error string `json:"error,omitempty"` }
type OrchReports struct { Type string `json:"type"` /* "reports" */; Reports []proto.ChatReport `json:"reports"` }

// package orchestrator
type View struct{ /* … */ }
func NewView(path string) (*View, error)                 // path: <Folder>/view.json
func (v *View) Place(chatID string)                      // idempotent
func (v *View) Remove(chatID string)
func (v *View) Placed() []string                         // insertion order
func (v *View) Show(chatID string) OrchShow              // places it, bumps Seq
func (v *View) OnChange(cb func())

type Peers struct{ /* connected satellites */ }
var ErrPeerUnavailable = errors.New("machine not connected")
const BridgeTimeout = 15 * time.Second
func (p *Peers) Serve(ctx context.Context, conn *websocket.Conn, view *View, paneID func() string) error
func (p *Peers) Call(ctx context.Context, machine, op string, args any, out any) error // ErrPeerUnavailable if no satellite with that machine; context deadline BridgeTimeout
func (p *Peers) Machines() []string
func (p *Peers) OnReports(cb func([]proto.ChatReport))
```

- [ ] **Step 1: Write the failing tests** (`httptest` server + a real websocket client)

```go
func TestView_PlaceRemovePersist(t *testing.T) // Place twice → one entry; survives NewView on the same path; Remove of an unknown id is a no-op
func TestView_ShowBumpsSeq(t *testing.T)
func TestPeer_ReceivesViewOnConnectAndOnChange(t *testing.T) // first message is "view"; Place → another "view" with the id
func TestPeer_ShowReachesEveryPeer(t *testing.T)             // two clients both get the show
func TestPeer_CallRoundTrip(t *testing.T)                    // client hellos machine "local:mbp", answers a bridge_request → Call returns the result
func TestPeer_CallUnknownMachine(t *testing.T)               // ErrPeerUnavailable, immediately
func TestPeer_CallTimesOutAndDisconnectFails(t *testing.T)
// client never answers → Call returns context deadline (test uses a 50ms override);
// client disconnects with a call in flight → that Call returns ErrPeerUnavailable at once.
func TestPeer_ReportsDelivered(t *testing.T)                 // client sends "reports" → OnReports callback
func TestViewRoutes(t *testing.T)                            // POST /orchestrator/view/remove {"chat_id":…} → 200 and peers get a view without it
```

- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** One writer goroutine per connection. Bridge request ids are random; a response for an unknown id is ignored.
- [ ] **Step 4: Run** `go test ./daemon/...` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(daemon): orchestrate view state and satellite channel`

### Task 6: The tools and the MCP endpoint

**Files:**
- Create: `daemon/internal/orchestrator/tools.go`, `mcp.go`, `tools_test.go`, `mcp_test.go`
- Modify: `go.mod` (`github.com/modelcontextprotocol/go-sdk`), `daemon/internal/http/router.go` (mount `/orchestrator/mcp`; exempt it from the bearer middleware the way `isAgentEventPath` is, and check `Authorization: Bearer <Controller.Token()>` in the handler with a constant-time compare)

**Interfaces:**
- Consumes: Tasks 1–5.
- Produces:

```go
type Backend interface { // one per machine
	Machine() string
	ListChats(ctx context.Context, f chats.Filter) ([]proto.Chat, error)
	SearchChats(ctx context.Context, q string, limit int, includeArchived bool) ([]proto.ChatSearchHit, bool, error)
	ReadChat(ctx context.Context, chatID string, n int) (proto.ChatReadResponse, error)
	CreatePane(ctx context.Context, projectID string, firstMessage string) (paneID string, err error)
	ResumeChat(ctx context.Context, projectID, sessionID string) (paneID string, err error)
	ClosePane(ctx context.Context, projectID, paneID string) error
	SendInput(ctx context.Context, paneID, text string) (queued bool, err error) // queued = the chat was mid-turn
	SetReportBack(ctx context.Context, paneID string, on bool) error
	UnarchiveProject(ctx context.Context, projectID string) error
	ListProjects(ctx context.Context) ([]proto.Project, error)
}
func NewLocalBackend(m *pty.Manager, l *chats.Lister) Backend
func NewPeerBackend(p *Peers, machine string) Backend // every method is Peers.Call with the fixed op name

type Tools struct { Local Backend; Peers *Peers; View *View }
// one method per tool; each returns (text string, err error) — the text is what the model reads
func (t *Tools) ListProjects(ctx) ; ListChats(ctx, project, states) ; SearchChats(ctx, query, includeArchived)
func (t *Tools) ReadChat(ctx, chat, messages) ; OpenChat(ctx, machine, project, firstMessage) ; ResumeChat(ctx, chat)
func (t *Tools) CloseChat(ctx, chat) ; SendMessage(ctx, chat, text) ; PlaceChat(ctx, chat) ; RemoveChat(ctx, chat)
func (t *Tools) ShowChat(ctx, chat) ; SetReportBack(ctx, chat, on) ; UnarchiveProject(ctx, machine, project)
```

MCP tool names, exact: `list_projects`, `list_chats`, `search_chats`, `read_chat`, `open_chat`, `resume_chat`, `close_chat`, `send_message`, `place_chat`, `remove_chat`, `show_chat`, `set_report_back`, `unarchive_project`.

- [ ] **Step 1: Confirm the SDK surface before writing code.** Read the current README of `github.com/modelcontextprotocol/go-sdk` for: creating a server, registering a typed tool, and the streamable-HTTP handler. Use those names; do not guess them.

- [ ] **Step 2: Write the failing tests** with two fake `Backend`s ("station", "local:mbp"):

```go
func TestListChats_MergesMachines(t *testing.T)        // both machines' chats, newest first; each line shows project, name, state, age, id
func TestListChats_PeerDown(t *testing.T)
// local backend returns ErrPeerUnavailable → result still lists station chats and ends with the exact line
// "Note: local:mbp is not connected; its chats are not included."
func TestSearch_MergesAndCaps(t *testing.T)            // at most 20 lines across machines; archived hits marked "(archived project)"
func TestSendMessage_RoutesByChatID(t *testing.T)      // chat id with machine "local:mbp" → local backend only, text + "\r"
func TestSendMessage_Queued(t *testing.T)              // backend reports queued → result says "The chat is mid-turn; your message will reach it at its next pause."
func TestSendMessage_ClosedChatRefused(t *testing.T)   // closed chat → error text telling it to resume_chat first
func TestResume_ArchivedProjectUnarchivesFirst(t *testing.T) // UnarchiveProject then ResumeChat, in that order
func TestShow_PlacesAndBumps(t *testing.T)             // View.Placed contains it; Seq increased; unknown chat → error
func TestOpenChat_FirstMessage(t *testing.T)           // CreatePane then SendInput with the message
func TestMCP_AuthAndToolList(t *testing.T)
// no header → 401; wrong token → 401; DAEMON_TOKEN → 401; orchestrator token → initialize + tools/list returns the 13 names.
func TestMCP_CallSearch(t *testing.T)                  // tools/call search_chats over HTTP returns the Tools text
```

- [ ] **Step 3: Run** — Expected: FAIL.

- [ ] **Step 4: Implement.** `LocalBackend.SendInput` goes through `Manager.DeliverInput` (this is what wakes a sleeping chat); `queued` is `pane.AgentState() == proto.AgentStateWorking`. For a Codex pane that is working, `SendInput` returns an error ("Codex chat is busy") until someone has checked how Codex treats input typed mid-turn. `ResumeChat` uses `CreatePaneWith` with `ResumeSessionID` and the session's stored `Launch` extras.

- [ ] **Step 5: Run** `go test ./daemon/...` — Expected: PASS.
- [ ] **Step 6: Commit** `feat(daemon): orchestrator tools over MCP`

### Task 7: Reporter

**Files:**
- Create: `daemon/internal/orchestrator/reporter.go`, `reporter_test.go`
- Modify: `daemon/internal/pty/pane.go` (`UnsubmittedInputAt`), `daemon/cmd/reck-stationd/main.go` (wire `ReportLog.Subscribe` and `Peers.OnReports` into the reporter)

**Interfaces:**
- Produces:

```go
func (p *pty.Pane) UnsubmittedInputAt() (time.Time, bool) // true when user input has arrived since the last "\r"; time of the latest such input
type Reporter struct{ /* … */ }
type ReporterConfig struct { Pane func() (*pty.Pane, bool); Deliver func(*pty.Pane, []byte) error; Now func() time.Time; AfterFunc func(time.Duration, func()) (stop func()) }
const BatchWindow = 10 * time.Second
const ComposingWindow = 60 * time.Second
func NewReporter(cfg ReporterConfig) *Reporter
func (r *Reporter) Add(rep proto.ChatReport)
func FormatReport(rep proto.ChatReport) string
```

- [ ] **Step 1: Write the failing tests** (fake clock and fake pane state)

```go
func TestFormatReport(t *testing.T)
// → `[reck report] CyborgStudio / video-page: finished — "The Escape fix is merged."`; a quote or newline in Last is flattened to a space.
func TestReporter_BatchesWithinWindow(t *testing.T)   // 3 reports within 10s → one Deliver, three lines, wrapped in bracketed paste (\x1b[200~ … \x1b[201~) then "\r"
func TestReporter_HoldsWhileWorking(t *testing.T)     // agent state working at flush → nothing delivered; delivered when state becomes idle
func TestReporter_HoldsWhileComposing(t *testing.T)   // UnsubmittedInputAt 5s ago → held; rechecked; delivered once it is >60s old or cleared by a submit
func TestReporter_NoPaneDrops(t *testing.T)           // Pane() false → reports discarded, no panic, nothing queued
func TestReporter_WakesSleepingOrchestrator(t *testing.T) // pane hibernated → Deliver still called (DeliverInput wakes it)
func TestReporter_OwnDeliveryIsNotComposing(t *testing.T) // after a delivery ends in "\r", UnsubmittedInputAt reports false
func TestReporter_OneReportPerFinishedTurn(t *testing.T)
// a chat stop event → one report delivered. The orchestrator's own stop event after reading it
// produces no report (hidden project, Task 3). Second stop from the chat → exactly one more.
func TestPane_UnsubmittedInputAt(t *testing.T)        // "abc" → true; "abc\r" → false; focus report "\x1b[I" alone → false
```

- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** Held reports are capped at 50; beyond that the oldest are dropped and the delivered batch starts with `[reck report] (N earlier reports dropped)`.
- [ ] **Step 4: Run** `go test ./daemon/...` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(daemon): deliver report-backs to the orchestrator`

---

## Phase 3 — Satellite

### Task 8: Wire types and API client

**Files:**
- Modify: `proto/proto.ts`, `client-core/src/api/client.ts`, `client-core/src/api/client.test.ts`

**Interfaces:**
- Produces on `ApiClient`: `listChats(filter?: { projectId?: string; states?: ChatState[]; awake?: boolean })`, `searchChats(q: string, opts?: { limit?: number; includeArchived?: boolean })`, `readChat(chatId: string, messages?: number)`, `chatReports(after: number)`, `setPaneReportBack(paneId: string, on: boolean)`, `sendPaneInput(paneId: string, text: string, submit: boolean)`, `openOrchestrator()`, `resetOrchestrator()`, `removeFromOrchestrateView(chatId: string)`, `orchestratorWsUrl(): string`.

- [ ] **Step 1: Write failing tests** in `client.test.ts`, one per method, asserting method, path, query and body (same style as the existing `renamePane` test).
- [ ] **Step 2: Run** `pnpm -C client-core test` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `pnpm -C client-core test && pnpm -C satellite typecheck` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(client): chat and orchestrator API methods`

### Task 9: View model and tree builder

**Files:**
- Create: `satellite/renderer/src/orchestrate/home-host.ts`, `view-model.ts`, `tree.ts` and a `.test.ts` beside each
- Modify: `satellite/renderer/src/layout/split-tree.ts` (`Tab` gains `pinned?: boolean`, `projectId?: string`, `projectTag?: string`, `sleeping?: boolean`; `isValidTab` accepts them)

**Interfaces:**
- Produces:

```ts
export function homeHost(settings: Settings): HostRef | null; // "station" if station.enabled, else "local" if local.enabled, else null
export interface OrchTab { chatId: string; host: HostRef; projectId: string; projectTag: string; paneId: string; title: string; kind: PaneKind; sleeping: boolean; lastActiveAt: number; placed: boolean }
export function buildOrchTabs(input: { chats: Record<HostRef, Chat[]>; placed: string[]; hidden: Set<string>; projectName: (id: string) => string }): OrchTab[];
export function applyFrozenOrder(next: OrchTab[], previousOrder: string[], frozen: boolean): OrchTab[];
export type OrchFormat = "split" | "single";
export const ORCH_LEAF_LEFT = "l_orch"; export const ORCH_LEAF_RIGHT = "l_orch_chats"; export const ORCH_SPLIT = "s_orch";
export function buildOrchTree(input: { orchestratorPaneId: string; home: HostRef; tabs: OrchTab[]; format: OrchFormat; previous: TreeNode | null; ratio: number }): TreeNode;
```

- [ ] **Step 1: Write the failing tests**

```ts
describe("homeHost", …)        // station+local → "station"; local only → "local"; neither → null
describe("buildOrchTabs", () => {
  it("includes awake chats from both hosts and every placed chat", …)   // an asleep placed chat is included with sleeping true
  it("lists a chat that is awake and placed once", …)
  it("excludes shell chats, closed chats and hidden ids", …)            // a hidden id returns when its lastActiveAt is newer than when it was hidden
  it("orders by lastActiveAt, newest first", …)
  it("uses projectInitials for the tag", …)                              // same function the mini rail uses, from ui/rail-collapse
});
describe("applyFrozenOrder", …) // frozen: keeps previousOrder, appends newcomers at the end, drops leavers; not frozen: returns next unchanged
describe("buildOrchTree", () => {
  it("split: left leaf holds only the pinned orchestrator tab, right leaf the chats", …) // leaf ids are the exported constants
  it("single: one leaf, orchestrator tab first and pinned", …)
  it("keeps the previously active tab active when it is still present", …)
  it("with no chats, split format still renders the orchestrator alone", …) // a single leaf, no empty right leaf
  it("tab ids are stable: o_<host>_<paneId>", …)
});
```

- [ ] **Step 2: Run** `pnpm -C satellite test orchestrate` — Expected: FAIL.
- [ ] **Step 3: Implement.** All three files are pure; no DOM, no network.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(satellite): orchestrate view model and tree`

### Task 10: Pinned tab, project tag and view-specific tab bar

**Files:**
- Modify: `satellite/renderer/src/ui/pane-layout.ts` (`renderTabBar`, around line 950), `satellite/renderer/src/ui/pane-layout.test.ts`, `satellite/renderer/src/styles.css`

**Interfaces:**
- Consumes: `Tab.pinned`, `Tab.projectTag`, `Tab.sleeping` (Task 9).
- Produces: `PaneLayoutCallbacks.tabBarMode?: () => "project" | "orchestrate"` (default `"project"`); `PaneLayoutCallbacks.onTabStripHover?: (hovering: boolean) => void`; `PaneLayoutCallbacks.onResetOrchestrator?: () => void`.

- [ ] **Step 1: Write the failing tests**

```ts
it("renders a pinned tab first, sticky, with no close button and not draggable", …) // class "tab-pinned"; CSS position sticky; left 0
it("ignores reorder and move gestures that would displace a pinned tab", …)
it("renders the project tag chip when projectTag is set", …)                          // ".tab-project-tag" text "cy"
it("hides the new-tab button in orchestrate mode", …)
it("marks a sleeping tab with the hibernation styling", …)                            // Tab.sleeping → class "tab-hibernated", same as a hibernated pane's tab
it("marks a tab that lives on the local daemon", …)                                  // Tab.host "local" in orchestrate mode → ".tab-project-tag" has data-host="local"
it("offers New conversation on the pinned tab's context menu only", …)               // fires cb.onResetOrchestrator; absent on other tabs
it("reports tab strip hover", …)                                                      // pointerenter/leave on the strip → callback true/false
it("leaves project-mode tab bars unchanged", …)                                       // snapshot of an existing fixture is identical
```

- [ ] **Step 2: Run** `pnpm -C satellite test pane-layout` — Expected: FAIL.
- [ ] **Step 3: Implement.** Styles: `.tab-pinned` uses `var(--wes-rose)` for text and underline with a right-edge shadow so scrolled tabs visibly pass under it; `.tab-project-tag` is a 1px-bordered chip in `var(--app-border-strong)`.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(satellite): pinned orchestrator tab and project tags`

### Task 11: Orchestrate button in the rail

**Files:**
- Modify: `satellite/renderer/src/ui/rail.ts`, `satellite/renderer/src/ui/rail.test.ts`, `satellite/renderer/src/styles.css`

**Interfaces:**
- Produces: `RailProps.onOrchestrate?: () => void`; `Rail.setOrchestrate(state: { enabled: boolean; active: boolean; stoplight: Stoplight; disabledReason?: string }): void`.

- [ ] **Step 1: Write the failing tests**

```ts
it("renders an Orchestrate button in the header, right of the Projects label", …)       // <button class="rail-orchestrate">
it("fires onOrchestrate from the button and, in mini mode, from the header mark", …)
it("a click on the header mark in mini mode does not expand the rail", …)                // onExpand not called
it("a click on the header mark in expanded mode does nothing", …)                        // mark is invisible there
it("active state: aria-pressed true, no project row selected styling change", …)
it("disabled state: button disabled, title is disabledReason, clicks ignored in both modes", …)
it("shows the orchestrator stoplight on the button and on the mark", …)                  // data-stoplight attribute
it("the header's layout box is identical in expanded and mini", …)                       // same offsetHeight; the button uses visibility, not display
```

- [ ] **Step 2: Run** `pnpm -C satellite test rail` — Expected: FAIL.
- [ ] **Step 3: Implement.** The mark becomes focusable in mini mode only (`tabindex`, `role="button"`, `aria-label="Orchestrate"`), following the sidebar spec's mini-mode inert rule. The button joins the "hidden in mini" crossfade list; the mark keeps its existing crossfade. Active mark: background `var(--wes-rose)` plus a 1px ring.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(satellite): Orchestrate button in the rail`

### Task 12: Wire the view into boot

**Files:**
- Create: `satellite/renderer/src/orchestrate/channel.ts`, `channel.test.ts`, `satellite/renderer/src/orchestrate/controller.ts`, `controller.test.ts`
- Modify: `satellite/renderer/src/boot.ts`, `satellite/renderer/src/config.ts` (persist `orchestrate: { format: OrchFormat; ratio: number }`), `satellite/main/main.ts` + `satellite/preload` (IPC `window:raise`)

**Interfaces:**
- Consumes: Tasks 8–11.
- Produces:

```ts
// channel.ts — reconnecting websocket to the home daemon
export class OrchChannel { constructor(opts: { url: () => string; protocols: () => string[]; machine: string; onView: (v: OrchViewMessage) => void; onBridge: (req: OrchBridgeRequest) => Promise<OrchBridgeResponse>; }); start(): void; stop(): void; sendReports(r: ChatReport[]): void; }
// controller.ts — everything boot needs, testable without the DOM
export class OrchestrateController {
  constructor(deps: { home: HostRef; api: (h: HostRef) => ApiClient; setTree: (t: TreeNode) => void; getTree: () => TreeNode | null; raiseWindow: (paneId?: string) => void; persist: (s: { format: OrchFormat; ratio: number }) => void; initial: { format: OrchFormat; ratio: number } });
  open(): Promise<void>;            // openOrchestrator(), then render
  close(): void;                    // leaving the view
  isOpen(): boolean;
  onChats(host: HostRef, chats: Chat[]): void;   // fed by the existing 2 s poll
  onView(v: OrchViewMessage): void;              // placed list and Show
  removeTab(tabId: string): void;                // the × in this view
  toggleFormat(): void;
  reset(): Promise<void>;           // confirm dialog, then resetOrchestrator() and open() again
  setStripHover(h: boolean): void;
  projectIdForPane(paneId: string): string | null;
}
// preload: window.reck.window.raise(paneId?: string): Promise<void>
```

- [ ] **Step 1: Write the failing tests** (`controller.test.ts`, fake `ApiClient`s)

```ts
it("open() calls openOrchestrator on the home host and sets a tree with the pinned tab", …)
it("re-renders when chats or placed change, keeping the active tab", …)
it("does not reorder while the strip is hovered, and catches up on leave", …)
it("removeTab hides an awake chat until its next activity and removes a placed chat via the API", …) // removeFromOrchestrateView called; deletePane never called
it("Show: places the chat, activates its tab, opens the view if closed, raises the window", …)
it("Show for a detached pane raises with that pane id", …)
it("the same Show seq is applied once", …)                    // reconnect replays the view message
it("toggleFormat switches split/single and persists", …)
it("reset asks for confirmation, calls resetOrchestrator and shows the new pane", …)
it("never calls the project layout persistence", …)           // inject a saveLayout spy into boot's onTreeChange path: zero calls while open
it("projectIdForPane resolves tabs of other projects", …)
```

`channel.test.ts`: `it("reconnects with backoff and resends hello")`, `it("answers a bridge request with the handler's result")`, `it("a handler rejection becomes ok:false with the message")`.

- [ ] **Step 2: Run** `pnpm -C satellite test orchestrate` — Expected: FAIL.

- [ ] **Step 3: Implement the controller and channel.**

- [ ] **Step 4: Wire `boot.ts`.** These are the touch points; each must branch on `orch.isOpen()`:
  - `selectProject` (line ~2664): entering a project calls `orch.close()`. New `selectOrchestrate()`: stops read-aloud, calls `selectSeq.next()`, sets `currentProjectId = null`, clears the rail selection, calls `orch.open()`.
  - `buildWsUrl` (line ~1291): `apiForHost(host).wsUrl(orch.projectIdForPane(paneId) ?? currentProjectId!, paneId)`; the orchestrator pane's project is `__reck_orchestrator__`.
  - `onTreeChange` (line ~1585): while open, never `saveLayout`; a ratio change goes to `orch` persistence.
  - `closeTabAt` (line ~2318): while open, `orch.removeTab(tabId)` and return before the confirm dialog.
  - `onSplitRight` / `onSplitDown`: while open, `orch.toggleFormat()`.
  - `onNewTab`, `onMoveTab`, `onSplitWithTab`, `closeLeafAt`: no-ops while open.
  - Rename, dictation, transcript view, read-aloud, detach: unchanged, but every place they pass `currentProjectId` uses the same `projectIdForPane` fallback.
  - The poll loop passes each host's `listChats({ awake: true })` plus the chats named in `placed` to `orch.onChats`; it runs only while the view is open or a Show is pending.
  - `rail.setOrchestrate(...)`: `enabled` is `homeHost(settings) !== null`; `disabledReason` "Connect a station or enable the local daemon to use Orchestrate."; `stoplight` from the orchestrator pane.
  - The channel starts at boot when a home host exists, so Show works from any view.

- [ ] **Step 5: Implement `window:raise`** in `main.ts`: with a pane id that has a popout window, show and focus that window; otherwise restore, show and focus `mainWindow` and call `app.focus({ steal: true })`. Validate the argument in `ipc-validation.ts` like the other handlers.

- [ ] **Step 6: Run** `pnpm -C satellite test && pnpm -C satellite typecheck` — Expected: PASS apart from the known local failures.

- [ ] **Step 7: Commit** `feat(satellite): Orchestrate view`

### Task 13: Bridge to the other daemon

**Files:**
- Create: `satellite/renderer/src/orchestrate/bridge.ts`, `bridge.test.ts`
- Modify: `satellite/renderer/src/boot.ts` (pass `handleBridge` to the channel; relay the other daemon's reports)

**Interfaces:**
- Produces: `export const BRIDGE_OPS: readonly string[]` (the nine names in Global Constraints); `export async function handleBridge(req: OrchBridgeRequest, other: ApiClient | null): Promise<OrchBridgeResponse>`; `export class ReportRelay { constructor(other: ApiClient, send: (r: ChatReport[]) => void); tick(): Promise<void> }`.

- [ ] **Step 1: Write the failing tests** (two fake clients)

```ts
it.each(BRIDGE_OPS)("%s maps to the right client call", …)   // e.g. "pane.input" {pane_id,text} → sendPaneInput(pane_id, text, true)
it("refuses an operation outside the list", …)                // ok false, error "operation not allowed"; no client call made
it("refuses when the other daemon is not enabled", …)         // other === null → ok false, error "machine not connected"
it("turns a client error into ok:false with its message", …)
it("pane.resume passes the current launch extras", …)         // same extras the satellite uses for a manual resume
describe("ReportRelay", () => {
  it("forwards new reports once and advances its cursor", …)
  it("after a failed poll, retries from the same cursor", …)
  it("starts from the newest seq, not from 0, on first tick", …) // old reports are not replayed after a satellite restart
});
```

- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** The relay ticks on the existing 2 s poll. The other daemon is the non-home host when it is enabled.
- [ ] **Step 4: Run** `pnpm -C satellite test orchestrate` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(satellite): bridge the orchestrator to the other daemon`

### Task 14: Report-back toggle

**Files:**
- Modify: `satellite/renderer/src/ui/paneControls.ts`, `paneControls.test.ts`, `satellite/renderer/src/boot.ts`

**Interfaces:**
- Consumes: `Pane.report_back`, `ApiClient.setPaneReportBack` (Task 8). Mirrors the keep-awake toggle the hibernation work adds to the same file.

- [ ] **Step 1: Write the failing tests**

```ts
it("shows the toggle checked for a Claude pane with report_back true", …)
it("click posts the opposite value to the pane's own host", …)
it("is absent on shell panes and on the orchestrator pane", …)
it("reverts and toasts when the request fails", …)
```

- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement.** Label "Report to orchestrator".
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(satellite): per-chat report-back toggle`

---

## Phase 4 — End to end and docs

### Task 15: End-to-end tests and documentation

**Files:**
- Create: `satellite/e2e/orchestrate.spec.ts`, `satellite/e2e-electron/orchestrate.spec.ts`, `docs/concepts/orchestrator.md`
- Modify: `docs/architecture.md`, `docs/concepts/protocol.md`, `docs/concepts/auth.md`, `docs/reference/file-map.md`, `docs/reference/glossary.md`, `SECURITY.md`

- [ ] **Step 1: Write the browser e2e** against the mocked daemons the existing `smoke.spec.ts` uses, with both hosts enabled:

```ts
test("Orchestrate opens with the orchestrator pinned and one chat from each machine", …)
// click .rail-orchestrate → first tab has .tab-pinned; tabs include one station chat and one local chat with their project tags
test("the pinned tab stays visible when the strip scrolls", …)   // 30 chats; scroll the strip right; pinned tab boundingBox.x unchanged
test("× removes a chat from the view without closing it", …)     // no DELETE request recorded
test("a Show message switches to the view and activates the tab", …)
test("mini rail: the mark opens the view and does not expand the rail", …)
test("opening and leaving Orchestrate leaves the project's saved layout unchanged", …)
```

- [ ] **Step 2: Write the Electron e2e** using `e2e-electron/harness.ts`: Show raises a minimised main window.

- [ ] **Step 3: Run** `RECK_E2E_PORT=5273 pnpm -C satellite test:e2e orchestrate` and `pnpm -C satellite test:e2e:electron orchestrate` — Expected: PASS. Both suites must be run; they are separate and there is no CI.

- [ ] **Step 4: Write the docs.** `docs/concepts/orchestrator.md` covers: what it is, home daemon, the tool list, the bridge and its fixed operation list, report-back and its flag, the pre-edit check and why it refuses once, the folder and CLAUDE.md, and the first-run folder-trust question. `SECURITY.md` records that the bridge lets the home daemon act on the other machine's chats and that the orchestrator runs with prompts bypassed.

- [ ] **Step 5: Full verification.** Run `go build ./... && go vet ./... && go test ./... -count=1`, `pnpm typecheck`, `pnpm test`, both e2e suites. Expected: PASS apart from the known local failures listed in Global Constraints.

- [ ] **Step 6: Manual check on a rebuilt satellite** (`pnpm package`), recorded in the PR: open Orchestrate; ask it to find a closed chat and show it; ask it to message a sleeping station chat and confirm it wakes; ask it to message a local chat; close the Mac's local daemon and confirm the "not connected" note; ask it to edit a project file without having asked for that and confirm it asks first.

- [ ] **Step 7: Commit** `docs: orchestrator concept and protocol`
