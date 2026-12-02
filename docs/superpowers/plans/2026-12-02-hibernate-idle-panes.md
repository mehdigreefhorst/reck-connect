# Hibernate Idle Panes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Keep a `claude` process alive only for panes in use: hibernate Claude panes idle for 75 minutes, wake them on input, and restore them hibernated at daemon boot.

**Architecture:** A hibernated pane is the same `*pty.Pane` object (same id, subscribers, replay buffer) with no child process. `Pane` gains `Hibernate` and `Restart`; `Manager` gains `HibernatePane`, `WakePane` and `DeliverInput`, and every input path goes through `DeliverInput`. A `Hibernator` ticker applies a pure policy function. `restoreProjectOrphans` registers Claude panes dormant instead of spawning them.

**Tech Stack:** Go (daemon, `daemon/internal/pty`, `daemon/internal/http`, `daemon/internal/ws`, `daemon/internal/sessions`), TypeScript (`proto/proto.ts`, `client-core`, `satellite/renderer`), vitest.

**Spec:** `docs/superpowers/specs/2026-12-02-hibernate-idle-panes-design.md`

## Global Constraints

- Threshold flag: `--hibernate-after`, default `75m`; `0` disables hibernation **and** lazy restore (boot behaves exactly as today).
- Only `proto.PaneKindClaude` panes hibernate or restore dormant. Shell and Codex are untouched.
- Hibernate check interval: 60 s.
- Never hibernate when agent state is `working` or `attention`, when child-process count is > 0, or when the count cannot be read.
- Hibernating sends no `exit` message, closes no websocket, and does not run `onExit` callbacks or `cleanupFuncs`.
- Sleeping line, exact text: `Sleeping to save memory. Start typing to resume.`
- Wake input queue cap: 64 KiB; flush on `events.KindSessionStart` or after 10 s.
- Wire: `PaneState` gains `"hibernated"`; `Pane` gains `keep_awake` (omitempty). Both must stay in `proto/proto.go`, `proto/proto.ts` and `proto/proto.md` (`proto_contract_test.go` checks the pair).
- Do not start `reck-stationd` by hand to verify; use `go test` (ad-hoc daemons trigger macOS permission prompts on this machine).
- Known local failures on clean `main`, not regressions: rsync-copy and project-push tests; usage-view quota-forecast tests between about 22:30 and 08:00.
- Work on branch `feat/hibernate-idle-panes` in worktree `.claude/worktrees/hibernate`. Commit messages: `<type>: <description>`.

## Review Focus

1. **Terminal chatter must not wake a pane.** Clicking a sleeping pane makes xterm send `ESC [ I`; a wake there defeats the feature. Pinned in Task 2.
2. **Input typed during a wake arrives once, in order.** Fast typists send many frames before Claude is up. Pinned in Task 4.
3. **A pane that starts working between the check and the kill is not killed.** Pinned in Task 4 (`HibernatePane` re-checks under the pane lock).
4. **A failed wake ends cleanly.** Transcript or worktree deleted while asleep: pane becomes `exited`, error reaches subscribers, no retry loop. Pinned in Task 4.
5. **Closing, archiving or removing a project with sleeping panes does not hang.** `WaitForExit` on a dormant pane must return at once and cleanup must still run. Pinned in Task 1.

---

### Task 1: Pane can lose and regain its child

**Files:**
- Create: `daemon/internal/pty/hibernate.go`
- Modify: `daemon/internal/pty/pane.go` (`Pane` struct, `New`, `Start`, `finalizeExit`, `Write`, `Resize`, `Kill`, `Info`)
- Modify: `proto/proto.go`, `proto/proto.ts`, `proto/proto.md`
- Test: `daemon/internal/pty/hibernate_test.go`

**Interfaces:**
- Produces:
  - `proto.PaneStateHibernated PaneState = "hibernated"`
  - `var ErrPaneHibernated = errors.New("pane is hibernated")`
  - `const SleepingLine = "Sleeping to save memory. Start typing to resume."`
  - `func NewDormant(projectID string, kind proto.PaneKind) *Pane` — state hibernated, `exited` already closed, replay buffer holds the sleeping banner.
  - `func (p *Pane) Hibernate(timeout time.Duration) error` — error if not running or child does not exit in time (pane then stays running).
  - `func (p *Pane) Restart(argv []string, cwd string, extraEnv []string) error` — only from hibernated; reuses stored cols/rows (80x24 if never set).
  - `func (p *Pane) IsHibernated() bool`
  - `func (p *Pane) Pid() (int, bool)`
  - `func (p *Pane) LastInputAt() time.Time`, `func (p *Pane) StartedAt() time.Time`
  - `func (p *Pane) FailWake(msg string)` — hibernated → exited with code -1, sends `msg` on subscriber `Err` then `Exit`, runs `onExit` and cleanup.

- [ ] **Step 1: Write the failing tests** in `hibernate_test.go`, using the same direct-spawn helper `pane_test.go` uses (a `sh -c` child):

```go
func TestHibernate_KeepsSubscribersAndSendsNoExit(t *testing.T)
// spawn `sh -c 'cat'`, Subscribe, Hibernate(5s):
//   err == nil; p.State() == proto.PaneStateHibernated; p.IsStarted() == false
//   nothing received on exit chan within 200ms
//   output chan received bytes containing SleepingLine and "\x1b[?1004l"
//   bytes.Contains(p.ReplayTail(4096), []byte(SleepingLine))
//   Info().Pid == nil; Info().Stoplight == proto.StoplightGray

func TestHibernate_DoesNotRunCleanupOrOnExit(t *testing.T)
// AddCleanup + OnExit counters stay 0 after Hibernate; both become 1 after Kill.

func TestRestart_ResumesOutputToSameSubscriber(t *testing.T)
// Hibernate, then Restart([]string{"sh","-c","echo woke; cat"}, dir, nil):
//   State()==Running; same subscriber's output chan receives "woke"
//   StartedAt() is after the Restart call; p.ID unchanged.

func TestRestart_RejectsRunningPane(t *testing.T)   // error, pane untouched

func TestWrite_OnHibernatedReturnsErrPaneHibernated(t *testing.T)

func TestResize_OnHibernatedIsStoredForRestart(t *testing.T)
// Resize(120,40) while hibernated returns nil; after Restart with
// `sh -c 'stty size'` output contains "40 120".

func TestDormant_WaitForExitReturnsImmediately(t *testing.T)
// NewDormant(...).WaitForExit(5*time.Second) returns true in < 100ms.

func TestKill_OnHibernatedRunsCleanupAndNotifiesExit(t *testing.T)
// state becomes Exited, exit chan receives a code, cleanup counter == 1.

func TestFailWake_ExitsWithError(t *testing.T)
// errCh receives msg, exit chan receives -1, State()==Exited.

func TestWrite_UpdatesLastInputAt(t *testing.T)
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./daemon/internal/pty/ -run 'Hibernat|Restart|Dormant|FailWake|LastInputAt' -count=1`
Expected: FAIL, undefined `Hibernate`, `NewDormant`, `Restart`.

- [ ] **Step 3: Implement.**

Add `PaneStateHibernated` to `proto.go`, `proto.ts` (`"running" | "hibernated" | "exited"`) and `proto.md`.

In `pane.go`: add fields `hibernating bool`, `lastInputAt time.Time`, `startedAt time.Time`, `launchEnv []string`. `Start` records `startedAt` and `launchEnv`. `Write` sets `lastInputAt` and returns `ErrPaneHibernated` when state is hibernated. `Resize` on a hibernated pane only stores cols/rows. `Kill` on a hibernated pane goes straight to exit fan-out plus cleanup.

`finalizeExit` is the one place the two exits diverge. When `hibernating` is set it takes this branch instead of the existing body:

```go
// under p.mu:
p.hibernating = false
p.state = proto.PaneStateHibernated
p.Cmd, p.Tty, p.launcherHandle = nil, nil, nil
p.agentState = proto.AgentStateUnknown
p.stoplight = proto.StoplightGray
p.awaitingApproval = false
// then, outside the lock: close(exited); write the banner to replay
// and to every subscriber's Output; fire onStoplightChange(gray).
// No Exit send, no onExit callbacks, no runCleanup.
```

Banner bytes: `"\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\r\n\x1b[2m" + SleepingLine + "\x1b[0m\r\n"`.

`Hibernate` sets `hibernating`, stops the child the way `Kill` does but without `runCleanup`, then waits on `exited` up to `timeout`; on timeout it clears `hibernating` and returns an error. `Restart` allocates a fresh `exited` channel and calls `Start` with the stored size.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./daemon/internal/pty/ ./proto/ -count=1`
Expected: PASS (existing pane tests included).

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/pty/hibernate.go daemon/internal/pty/hibernate_test.go daemon/internal/pty/pane.go proto/
git commit -m "feat: pane can hibernate and restart in place"
```

---

### Task 2: Decide which input is real

**Files:**
- Create: `daemon/internal/pty/wake_input.go`
- Test: `daemon/internal/pty/wake_input_test.go`

**Interfaces:**
- Produces: `func IsUserInput(data []byte) bool` — false when `data` consists only of terminal-generated sequences.

- [ ] **Step 1: Write the failing table test**

```go
func TestIsUserInput(t *testing.T) {
	cases := []struct{ name, in string; want bool }{
		{"empty", "", false},
		{"focus in", "\x1b[I", false},
		{"focus out", "\x1b[O", false},
		{"focus out then in", "\x1b[O\x1b[I", false},
		{"sgr mouse press", "\x1b[<0;10;5M", false},
		{"sgr mouse release", "\x1b[<0;10;5m", false},
		{"device attributes reply", "\x1b[?1;2c", false},
		{"secondary DA reply", "\x1b[>0;276;0c", false},
		{"cursor position reply", "\x1b[12;40R", false},
		{"status report reply", "\x1b[0n", false},
		{"osc colour reply BEL", "\x1b]11;rgb:0000/0000/0000\x07", false},
		{"osc colour reply ST", "\x1b]10;rgb:ffff/ffff/ffff\x1b\\", false},
		{"dcs reply", "\x1bP1$r0m\x1b\\", false},
		{"letter", "a", true},
		{"enter", "\r", true},
		{"lone escape", "\x1b", true},
		{"arrow up", "\x1b[A", true},
		{"bracketed paste", "\x1b[200~hi\x1b[201~", true},
		{"ctrl-c", "\x03", true},
		{"focus then letter", "\x1b[Ia", true},
		{"utf8", "é", true},
	}
	for _, c := range cases {
		if got := IsUserInput([]byte(c.in)); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./daemon/internal/pty/ -run TestIsUserInput -count=1`
Expected: FAIL, undefined `IsUserInput`.

- [ ] **Step 3: Implement `IsUserInput`** as a single left-to-right scan that skips the listed sequence shapes and returns true on the first byte that is not part of one.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./daemon/internal/pty/ -run TestIsUserInput -count=1`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/pty/wake_input.go daemon/internal/pty/wake_input_test.go
git commit -m "feat: tell user input apart from terminal chatter"
```

---

### Task 3: Idle policy and child-process count

**Files:**
- Create: `daemon/internal/pty/idle.go`, `daemon/internal/pty/procs.go`
- Test: `daemon/internal/pty/idle_test.go`, `daemon/internal/pty/procs_test.go`

**Interfaces:**
- Produces:

```go
type IdleSignals struct {
	Kind         proto.PaneKind
	State        proto.PaneState
	AgentState   proto.AgentState
	KeepAwake    bool
	ChildCount   int   // -1 = unknown
	LastActivity time.Time
}
func ShouldHibernate(sig IdleSignals, now time.Time, after time.Duration) bool
func childCount(pid int) (int, error)   // direct + indirect descendants
```

- [ ] **Step 1: Write the failing tests**

```go
func TestShouldHibernate(t *testing.T)
// base: Claude, Running, AgentStateIdle, KeepAwake=false, ChildCount=0,
// LastActivity = now-76m, after = 75m  → true. Then one field changed each:
//   LastActivity now-74m            → false
//   LastActivity exactly now-75m    → true
//   AgentStateUnknown               → true
//   AgentStateWorking               → false
//   AgentStateAttention             → false
//   ChildCount 1                    → false
//   ChildCount -1                   → false
//   KeepAwake                       → false
//   Kind Shell                      → false
//   Kind Codex                      → false
//   State Hibernated                → false
//   State Exited                    → false
//   after == 0                      → false

func TestChildCount_CountsGrandchildren(t *testing.T)
// start `sh -c 'sh -c "sleep 30" & wait'`; poll until childCount(pid) == 2.

func TestChildCount_ZeroForLeaf(t *testing.T)     // `sleep 30` → 0
func TestChildCount_ErrorsForDeadPid(t *testing.T)
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./daemon/internal/pty/ -run 'ShouldHibernate|ChildCount' -count=1`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement.** `childCount` runs `ps -axo pid=,ppid=` (same output on Linux and macOS), builds the parent map and counts descendants of `pid`; returns an error if `pid` is not in the listing.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./daemon/internal/pty/ -run 'ShouldHibernate|ChildCount' -count=1`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/pty/idle.go daemon/internal/pty/idle_test.go daemon/internal/pty/procs.go daemon/internal/pty/procs_test.go
git commit -m "feat: idle policy for pane hibernation"
```

---

### Task 4: Manager hibernates, wakes and delivers input

**Files:**
- Create: `daemon/internal/pty/manager_hibernate.go`
- Modify: `daemon/internal/pty/manager.go` (extract the Claude-resume planning out of `CreatePaneWith`; `ManagerConfig` gains `HibernateAfter time.Duration`)
- Modify: `daemon/internal/pty/pane.go` (`RecordEvent` notifies a per-pane `onSessionStart` callback on `events.KindSessionStart`)
- Modify: `daemon/internal/ws/handler.go` (`readPump` input case), `daemon/internal/http/router.go` (`handlePaneInput`), `daemon/internal/http/clipboard.go` (the `pane.Write(ctrlVByte)` call)
- Test: `daemon/internal/pty/manager_hibernate_test.go`

**Interfaces:**
- Consumes: Task 1 (`Hibernate`, `Restart`, `FailWake`, `IsHibernated`, `ErrPaneHibernated`), Task 2 (`IsUserInput`).
- Produces:
  - `func (m *Manager) HibernatePane(paneID string) error`
  - `func (m *Manager) WakePane(paneID string) error` — idempotent; concurrent calls share one wake.
  - `func (m *Manager) DeliverInput(pane *Pane, data []byte) error` — running: `pane.Write`. Hibernated: drop if `!IsUserInput(data)`, else queue and wake.
  - `func (m *Manager) resumePlan(proj config.Project, e sessions.Entry, launch *sessions.LaunchSpec) (argv []string, cwd string, err error)` — the shared Claude-resume planning (`resolveResumeCwd`, empty-transcript handling, `adapter.BuildSpawn`), used by `CreatePaneWith` and `WakePane`.
  - `const wakeQueueLimit = 64 * 1024`, `const wakeFlushTimeout = 10 * time.Second`, `const hibernateKillTimeout = 10 * time.Second`

- [ ] **Step 1: Write the failing tests.** Use the fake-claude setup `restore_orphans_test.go` already uses (manager with a script standing in for `claude`, a sessions store and a transcript on disk). The fake script echoes its argv, then `cat`s stdin.

```go
func TestHibernatePane_ThenInputWakesWithResume(t *testing.T)
// create a Claude pane, HibernatePane; DeliverInput(pane, "hi\r"):
//   pane becomes Running under the SAME pane id
//   fake claude's argv contains "--resume", <the pane's session id>
//   after the flush, pane output contains "hi"
//   sessions entry: WasLive true, LastPaneID == pane.ID

func TestDeliverInput_ChatterDoesNotWake(t *testing.T)
// hibernated; DeliverInput(pane, "\x1b[I") → nil error, still hibernated after 300ms.

func TestDeliverInput_QueuedInOrderDeliveredOnce(t *testing.T)
// hibernated; DeliverInput "a","b","c" back to back before the flush;
// output shows exactly "abc" once.

func TestDeliverInput_FlushesOnSessionStartEvent(t *testing.T)
// fake claude that never signals: nothing delivered at 1s;
// pane.RecordEvent(KindSessionStart) → delivered within 200ms.

func TestDeliverInput_QueueCapDropsOverflow(t *testing.T)
// queue 70 KiB before flush → error returned for the frame that would
// exceed wakeQueueLimit; the first 64 KiB are delivered intact.

func TestWakePane_ConcurrentCallsSpawnOnce(t *testing.T)
// 10 goroutines call WakePane; fake claude start counter == 1.

func TestWakePane_TranscriptGoneFailsCleanly(t *testing.T)
// delete the transcript while hibernated; DeliverInput("x"):
//   pane.State()==Exited; subscriber Err received a message containing "resume"
//   a second DeliverInput does not spawn anything.

func TestHibernatePane_RefusesWorkingPane(t *testing.T)
// RecordEvent(KindUserPrompt) then HibernatePane → error, pane still Running.

func TestHibernatePane_RefusesNonClaude(t *testing.T)

func TestWakePane_KeepsLaunchExtras(t *testing.T)
// pane created with ExtraArgs ["--model","opus"]; after hibernate+wake
// fake claude's argv still contains them.
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./daemon/internal/pty/ -run 'HibernatePane|WakePane|DeliverInput' -count=1`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement.**

Extract `resumePlan` from the `opts.ResumeSessionID != ""` Claude branch and the `BuildSpawn` call in `CreatePaneWith`; `CreatePaneWith` keeps its reservation and registration logic and calls the helper. Run the existing suite before going further: `go test ./daemon/internal/pty/ -count=1` must still pass.

`HibernatePane` re-reads kind, state and agent state under the pane lock immediately before calling `pane.Hibernate(hibernateKillTimeout)`, and refuses `working`/`attention`.

`WakePane`: look up the session entry (`m.sessions.Get`), take launch extras from `m.recordedLaunchFor`, call `resumePlan`, then `pane.Restart(argv, cwd, pane.launchEnv)`; on success upsert the entry (`LastActiveAt`, `LastPaneID`, `WasLive`); on any error call `pane.FailWake("resume failed: " + err.Error())`. Guard with a per-pane in-flight flag so concurrent callers wait on the first.

Queue and flush state live on the pane, guarded by `p.mu`. The flush fires on the `onSessionStart` callback or `wakeFlushTimeout`, whichever is first, exactly once per wake.

Replace the three direct `pane.Write` input call sites (ws `readPump`, `handlePaneInput`, clipboard ctrl-V) with `Manager.DeliverInput`. Confirm none remain:

Run: `grep -rn 'pane\.Write(' daemon/internal --include='*.go' | grep -v _test`
Expected: matches only inside `daemon/internal/pty/`.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./daemon/... -count=1`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/pty daemon/internal/ws daemon/internal/http
git commit -m "feat: wake hibernated panes on input"
```

---

### Task 5: Keep-awake flag

**Files:**
- Modify: `daemon/internal/sessions/sessions.go` (`Entry.KeepAwake bool` with `json:"keep_awake,omitempty"`; `func (s *Store) SetKeepAwake(projectID, identity string, keep bool) error`)
- Modify: `daemon/internal/pty/manager.go` (`func (m *Manager) SetPaneKeepAwake(projectID, paneID string, keep bool) error`; `ProjectDetail` fills `proto.Pane.KeepAwake` from the entry, next to where it fills `DisplayName`)
- Modify: `proto/proto.go`, `proto/proto.ts`, `proto/proto.md` (`Pane.KeepAwake bool` `json:"keep_awake,omitempty"`; `KeepAwakeRequest{ KeepAwake bool `json:"keep_awake"` }`)
- Modify: `daemon/internal/http/router.go` (`r.Post("/projects/{id}/panes/{pane_id}/keep-awake", s.handlePaneKeepAwake)`, mirroring `handleRenamePane`)
- Test: `daemon/internal/sessions/sessions_test.go`, `daemon/internal/http/` router test file that covers `handleRenamePane`

**Interfaces:**
- Produces: `Manager.PaneKeepAwake(pane *Pane) bool` for Task 6.

- [ ] **Step 1: Write the failing tests**

```go
func TestSetKeepAwake_RoundTrips(t *testing.T)
// Upsert entry; SetKeepAwake(true); Get → KeepAwake true;
// reload store from disk → still true; SetKeepAwake(false) → field omitted from JSON.

func TestKeepAwakeEndpoint(t *testing.T)
// POST {"keep_awake":true} → 200, body echoes {"keep_awake":true};
// GET project detail shows keep_awake true on that pane;
// unknown pane → 404; shell pane → 400.
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./daemon/internal/sessions/ ./daemon/internal/http/ -run KeepAwake -count=1`
Expected: FAIL

- [ ] **Step 3: Implement** using `mutateEntry` for the store method.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./daemon/... ./proto/ -count=1`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/sessions daemon/internal/pty daemon/internal/http proto
git commit -m "feat: per-pane keep-awake flag"
```

---

### Task 6: Hibernator ticker and the flag

**Files:**
- Create: `daemon/internal/pty/hibernator.go`
- Modify: `daemon/cmd/reck-stationd/main.go` (flag `--hibernate-after`, default `75*time.Minute`; pass into `ManagerConfig.HibernateAfter`; `startBackground` the ticker next to `RunLivenessTicker`)
- Test: `daemon/internal/pty/hibernator_test.go`

**Interfaces:**
- Consumes: Task 3 (`ShouldHibernate`, `childCount`), Task 4 (`HibernatePane`), Task 5 (`PaneKeepAwake`).
- Produces:
  - `func (m *Manager) RunHibernator(ctx context.Context, interval time.Duration)` — returns at once when `HibernateAfter == 0`.
  - `func (m *Manager) hibernateSweep(now time.Time) int` — one pass, returns how many panes it hibernated.
  - `func (m *Manager) lastActivity(p *Pane) time.Time` — latest of transcript mtime (`sessions.FindTranscript` on the pane's current session), `p.LastInputAt()`, `p.StartedAt()`.

- [ ] **Step 1: Write the failing tests**

```go
func TestHibernateSweep_HibernatesOnlyQuietIdlePanes(t *testing.T)
// manager with HibernateAfter=75m and three Claude panes, all agent-idle,
// all just started. Sweep at T = time.Now().Add(76*time.Minute):
//   A: nothing else set (started 76m before T)              → hibernated
//   B: lastInputAt set to T-10m (same-package field write)  → running
//   C: transcript mtime set to T-10m (os.Chtimes)           → running
// returns 1.

func TestHibernateSweep_SkipsPaneWithChild(t *testing.T)
// fake claude that forks `sleep 60` → stays running.

func TestHibernateSweep_SkipsKeepAwake(t *testing.T)

func TestHibernateSweep_DisabledWhenZero(t *testing.T)   // HibernateAfter=0 → 0, nothing touched
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./daemon/internal/pty/ -run HibernateSweep -count=1`
Expected: FAIL, undefined.

- [ ] **Step 3: Implement.** The sweep logs one `slog.Info("hibernate pane", "pane", id, "idle_for", d)` per pane and a warning when `HibernatePane` fails; a failure never stops the sweep. In `main.go` use a 60 s interval.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./daemon/... -count=1 && go vet ./daemon/...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/pty/hibernator.go daemon/internal/pty/hibernator_test.go daemon/cmd/reck-stationd/main.go
git commit -m "feat: hibernate claude panes idle for 75 minutes"
```

---

### Task 7: Lazy restore at boot

**Files:**
- Modify: `daemon/internal/pty/manager.go` (`restoreProjectOrphans`; `RestoreOrphansResult` gains `Dormant int`)
- Create in `daemon/internal/pty/manager_hibernate.go`: `func (m *Manager) registerDormant(projectID string, e sessions.Entry) (*Pane, error)`
- Modify: `daemon/cmd/reck-stationd/main.go` (log `dormant` in the restore summary)
- Test: `daemon/internal/pty/restore_orphans_test.go`

**Interfaces:**
- Consumes: Task 1 (`NewDormant`), Task 4 (`WakePane`, `resumePlan`).

- [ ] **Step 1: Write the failing tests**

```go
func TestRestoreOrphans_ClaudeComesBackDormant(t *testing.T)
// HibernateAfter=75m; sessions store holds one live Claude entry with a transcript,
// one live shell entry. RestoreOrphans(0,0):
//   result.Dormant == 1, result.Restored == 1 (the shell)
//   fake claude start counter == 0
//   the Claude pane: State()==Hibernated, CurrentSession()==entry.SessionID,
//     appears in PanesInProject, ReplayTail contains SleepingLine
//   entry.LastPaneID == new pane id, entry.WasLive == true
//   a second RestoreOrphans does not register it twice.

func TestRestoreOrphans_DormantPaneWakesOnInput(t *testing.T)
// after the above, DeliverInput(pane,"x") → fake claude started once with --resume.

func TestRestoreOrphans_WorktreeGoneStaysReadOnly(t *testing.T)
// entry cwd no longer exists → result.ReadOnly == 1, no pane registered, WasLive cleared.

func TestRestoreOrphans_EagerWhenHibernationOff(t *testing.T)
// HibernateAfter=0 → fake claude started, result.Restored counts it, Dormant == 0.

func TestUnarchiveProject_RestoresClaudeDormant(t *testing.T)
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./daemon/internal/pty/ -run 'RestoreOrphans|Unarchive' -count=1`
Expected: FAIL on the new tests.

- [ ] **Step 3: Implement.** In `restoreProjectOrphans`, for `proto.PaneKindClaude` when `m.hibernateAfter > 0`, call `registerDormant` instead of `CreatePaneWith`. `registerDormant` runs the same checks a resume would (`resolveResumeCwd`, session-already-live), creates the pane with `NewDormant`, sets its session, registers it in `byID` and `byProj`, wires the same `OnStoplightChange` and `OnExit` callbacks `CreatePaneWith` wires, and upserts the entry. Keep the existing error mapping (`ErrResumeWorktreeGone` → read-only).

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./daemon/... -count=1`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add daemon/internal/pty daemon/cmd/reck-stationd/main.go
git commit -m "feat: restore claude panes hibernated at boot"
```

---

### Task 8: Satellite shows sleep state and the keep-awake toggle

**Files:**
- Modify: `client-core/src/api/client.ts` (`setPaneKeepAwake(projectId: string, paneId: string, keepAwake: boolean)`, next to `renamePane`)
- Modify: `satellite/renderer/src/ui/pane-layout.ts` (tab element gets class `tab-hibernated` and a sleep icon when the pane's state is `"hibernated"`; `.tab-hibernated .tab-title` is drawn in the existing muted text colour so the name reads greyer than a running pane's)
- Modify: `satellite/renderer/src/ui/icons.ts` (one `sleep` icon), `satellite/renderer/src/ui/paneControls.ts` (toggle "Keep awake", Claude panes only), `satellite/renderer/src/styles.css`
- Test: the existing vitest files beside `pane-layout.ts` and `paneControls.ts`; `client-core` api test

**Interfaces:**
- Consumes: Task 1 (`PaneState` `"hibernated"`), Task 5 (`keep_awake`, `POST …/keep-awake`).

- [ ] **Step 1: Write the failing tests**

```ts
it("marks a hibernated pane's tab", …)
// render with a pane { state: "hibernated" } → tab has class "tab-hibernated"
// and contains the sleep icon; a running pane has neither.

it("keep-awake toggle posts and reflects state", …)
// pane { kind: "claude", keep_awake: false } → toggle unchecked;
// click → client.setPaneKeepAwake(projectId, paneId, true) called once.

it("hides keep-awake for shell panes", …)

it("setPaneKeepAwake posts to the keep-awake route", …)
// POST /projects/p1/panes/p_1/keep-awake with body {"keep_awake":true}
```

- [ ] **Step 2: Run to verify they fail**

Run: `cd satellite && pnpm test -- pane-layout paneControls`
Expected: FAIL

- [ ] **Step 3: Implement.** Reuse the existing pane-controls component for the toggle; do not build a second control surface.

- [ ] **Step 4: Run to verify they pass**

Run: `cd satellite && pnpm test && pnpm typecheck`
Expected: PASS, apart from the known local failures listed under Global Constraints.

- [ ] **Step 5: Commit**

```bash
git add client-core satellite/renderer
git commit -m "feat: show sleeping panes and keep-awake toggle"
```

---

### Task 9: Document and verify on the station

**Files:**
- Modify: `docs/operations.md` (the `--hibernate-after` flag, what hibernation is, how to turn it off), `docs/concepts/linux-station.md` (one paragraph on memory), `docs/troubleshooting.md` ("my pane says Sleeping")

- [ ] **Step 1: Write the three doc sections.** State the 75-minute default, the idle rules from the spec, the keep-awake toggle, and the known losses.

- [ ] **Step 2: Full check**

Run: `make test && make vet && make typecheck`
Expected: PASS, apart from the known local failures.

- [ ] **Step 3: Verify on the station after the user deploys the new daemon.** These are read-only checks over ssh:

```bash
ssh reck-station 'pgrep -xc claude; free -m | sed -n 2p'
```

Expected right after the daemon restarts: `claude` count is 0 or only panes typed into since, and used memory is several GB lower than the 6.1 GB measured on 2026-12-02. Then type into one sleeping pane from the satellite: the conversation resumes, the typed text arrives, and the count rises by one.

- [ ] **Step 4: Commit**

```bash
git add docs
git commit -m "docs: pane hibernation"
```
