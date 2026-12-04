// `TranscriptController` — owns the full History-overlay lifecycle for
// every pane in a window: open → resolve session → tail → render →
// close. Extracted from boot.ts so the whole flow (including every
// failure path) is integration-testable with injected deps.
//
// Design rule learned the hard way: the overlay must NEVER silently do
// nothing. Session resolution failures, fetch errors, and empty
// transcripts all render a visible status banner, and every decision
// is logged with a `[transcript]` prefix (DevTools-filterable). Set
// `localStorage["reck-transcript-debug"] = "1"` for verbose per-poll
// and per-render logging.

import { HttpError, type TranscriptChunk, type TranscriptWindow } from "@client-core/api/client";
import type { TranscriptTurn } from "./parseTranscript";
import type { SessionsListResponse } from "@proto/proto";
import type { HostRef } from "../host";
import { setHistoryButtonActive } from "../ui/paneControls";
import { createTranscriptView, type TranscriptViewHandle } from "./TranscriptView";
import { createTranscriptTail, type TranscriptTail } from "./TranscriptTail";
import { TranscriptParser } from "./parseTranscript";
import { resolveTranscriptSession } from "./resolveSession";

export interface TranscriptPaneRef {
  /** Positioned pane wrapper the overlay covers. */
  wrapper: HTMLElement;
  /** Pane kind — only "claude" panes have a transcript. */
  kind: string;
  host: HostRef;
  title: string;
  /** The layout Tab's sessionId, when the poll has filled it in. */
  sessionId?: string;
}

export interface TranscriptApi {
  listSessions(projectId: string): Promise<SessionsListResponse>;
  getTranscript(projectId: string, sessionId: string, offset: number): Promise<TranscriptChunk>;
  /**
   * The last window of the transcript, or the one ending at `before`.
   * When present the overlay loads bottom-first: newest messages at once,
   * older ones filled in above. Absent, it loads from the top as before.
   */
  getTranscriptWindow?(projectId: string, sessionId: string, before?: number): Promise<TranscriptWindow>;
}

/** ⌘+click handlers for path links inside a transcript, built per host by the
 *  owner (boot/popout) so this controller stays free of reckAPI + cwd knowledge. */
export interface TranscriptLinkHandlers {
  onLinkActivate?(href: string, ev: MouseEvent): void;
  onExternalActivate?(href: string, ev: MouseEvent): void;
}

export interface TranscriptControllerDeps {
  /** Resolve a pane's wrapper/kind/host/session by pane id, or null. */
  resolvePane(paneId: string): TranscriptPaneRef | null;
  /** The project `paneId` belongs to (null when it cannot be resolved). */
  projectId(paneId: string): string | null;
  api(host: HostRef): TranscriptApi;
  /** ⌘+click path-link handlers for a pane's host (optional). */
  linkHandlers?(host: HostRef): TranscriptLinkHandlers;
  /**
   * Directory that relative image paths in this host's transcripts resolve
   * against (the active project's cwd). Same ownership split as
   * `linkHandlers`: the controller stays free of project/cwd knowledge.
   *
   * Called at every enhancement pass rather than once per overlay, so an
   * anchor that lands after the overlay opened still applies — and so it
   * cannot drift from the anchor `linkHandlers` resolves at click time.
   */
  imageBaseDir?(host: HostRef): string | null;
  /**
   * Whether an overlay may go on building its older history right now.
   * The owner returns false for an overlay that is not on screen, so a
   * project full of sleeping chats does not pull every transcript in full.
   * Checked before each older window; default always true.
   */
  canBackfill?(root: HTMLElement): boolean;
  /** Tail poll interval; default 1500ms. */
  intervalMs?: number;
  /** Log sink; defaults to console.info with a `[transcript]` prefix. */
  log?(msg: string, data?: unknown): void;
}

export interface TranscriptController {
  /** Open the overlay for a pane, or close it if already open. Does
   *  nothing while the pane's overlay is its sleeping view. */
  toggle(paneId: string): Promise<void>;
  /**
   * Show a sleeping pane's conversation in place of its (dead) terminal.
   * `onWake` fires when the user clicks the transcript or types into the
   * pane. Idempotent; replaces a History overlay the user had open.
   */
  openSleeping(paneId: string, onWake: () => void): Promise<void>;
  /** Remove a pane's sleeping view (the pane woke up or went away). A
   *  History overlay the user opened is left alone. */
  closeSleeping(paneId: string): void;
  isSleeping(paneId: string): boolean;
  /** Show on a sleeping view that the wake has started. */
  markWaking(paneId: string): void;
  /** Show on a sleeping view why the chat is asleep (null hides it). */
  setSleepReason(paneId: string, text: string | null): void;
  isOpen(paneId: string): boolean;
  /** The open overlay's view (search subsystem wiring), or null. */
  get(paneId: string): { view: TranscriptViewHandle } | null;
  /** Close every open overlay (window teardown). */
  closeAll(): void;
}

interface OpenEntry {
  view: TranscriptViewHandle;
  tail: TranscriptTail | null;
  /** Pane wrapper hosting the clock button — its lit state mirrors ours. */
  wrapper: HTMLElement;
  /** True when this is a sleeping pane's stand-in, not user-opened History. */
  sleeping: boolean;
  /** Turns loaded backwards, oldest first; shown above the tailed ones. */
  older: TranscriptTurn[];
}

/** Pause between checks while an overlay is not allowed to backfill. */
const BACKFILL_WAIT_MS = 1000;
/** Give up on older history after this many failed fetches in a row. */
const BACKFILL_MAX_ERRORS = 3;
const sleep = (ms: number): Promise<void> => new Promise((r) => setTimeout(r, ms));

export function createTranscriptController(
  deps: TranscriptControllerDeps,
): TranscriptController {
  const open = new Map<string, OpenEntry>();
  const log =
    deps.log ??
    ((msg: string, data?: unknown) =>
      data === undefined ? console.info("[transcript]", msg) : console.info("[transcript]", msg, data));

  function debug(): boolean {
    try {
      return globalThis.localStorage?.getItem("reck-transcript-debug") === "1";
    } catch {
      return false;
    }
  }

  function close(paneId: string, reason: string): void {
    const entry = open.get(paneId);
    if (!entry) return;
    open.delete(paneId);
    entry.tail?.stop();
    entry.view.dispose();
    if (!entry.sleeping) setHistoryButtonActive(entry.wrapper, false);
    log(`closed pane=${paneId} reason=${reason}`);
  }

  async function toggle(paneId: string): Promise<void> {
    const current = open.get(paneId);
    if (current?.sleeping) return;
    if (current) {
      close(paneId, "toggle");
      return;
    }
    await openOverlay(paneId, null);
  }

  async function openSleeping(paneId: string, onWake: () => void): Promise<void> {
    const current = open.get(paneId);
    if (current?.sleeping) return;
    if (current) close(paneId, "pane went to sleep");
    await openOverlay(paneId, onWake);
  }

  async function openOverlay(paneId: string, onWake: (() => void) | null): Promise<void> {
    const pane = deps.resolvePane(paneId);
    if (!pane) {
      log(`open aborted pane=${paneId}: pane not found in layout`);
      return;
    }
    if (pane.kind !== "claude") {
      log(`open aborted pane=${paneId}: kind=${pane.kind} has no transcript`);
      return;
    }
    const projectId = deps.projectId(paneId);
    if (!projectId) {
      log(`open aborted pane=${paneId}: no active project`);
      return;
    }
    log(
      `open pane=${paneId} project=${projectId} host=${pane.host} tabSession=${
        pane.sessionId ? pane.sessionId.slice(0, 8) : "none"
      }`,
    );
    const api = deps.api(pane.host);

    // Mount immediately with a loading banner — the click must produce
    // visible feedback even when resolution needs a round-trip or fails.
    const view = createTranscriptView({
      host: pane.wrapper,
      sessionId: pane.sessionId,
      onClose: () => close(paneId, "user"),
      ...(onWake ? { sleeping: { onWake } } : {}),
      imageBaseDir: () => (deps.imageBaseDir ? deps.imageBaseDir(pane.host) : null),
      imagesUnsupportedHost: pane.host === "station",
      ...(deps.linkHandlers ? deps.linkHandlers(pane.host) : {}),
    });
    view.setStatus({ kind: "loading", message: "Loading transcript…" });
    const entry: OpenEntry = {
      view,
      tail: null,
      wrapper: pane.wrapper,
      sleeping: onWake !== null,
      older: [],
    };
    open.set(paneId, entry);
    if (!entry.sleeping) setHistoryButtonActive(pane.wrapper, true);

    const via = pane.sessionId ? "tab" : "list";
    const sessionId = await resolveTranscriptSession({
      tabSessionId: pane.sessionId,
      paneId,
      listSessions: () => api.listSessions(projectId),
    });
    if (open.get(paneId) !== entry) return; // closed while resolving
    if (!sessionId) {
      log(`no session found pane=${paneId} (tab had none, list had no match)`);
      view.setStatus({
        kind: "empty",
        message:
          entry.sleeping
            ? "This chat has no saved messages yet."
            : "No transcript session found for this pane yet — send a message in the chat first, then reopen History.",
      });
      return;
    }
    log(`session resolved pane=${paneId} via=${via} session=${sessionId.slice(0, 8)}`);
    startTail(paneId, entry, api, projectId, sessionId, via === "tab");
  }

  /**
   * Start (or restart, after a stale-session 404) the tail for an open
   * entry. `canFallback` is true only for a tab-provided session id —
   * one 404 there means the pane respawned since the tab was stamped,
   * so we re-resolve once from the session list.
   */
  function startTail(
    paneId: string,
    entry: OpenEntry,
    api: TranscriptApi,
    projectId: string,
    sessionId: string,
    canFallback: boolean,
  ): void {
    const parser = new TranscriptParser();
    let firstChunk = true;
    let sawTurns = false;
    let showedError = false;

    // Bottom-first: the tail's very first fetch is the END of the
    // transcript; from there it follows new lines as usual, while the
    // older windows are filled in above by backfill().
    let needWindow = typeof api.getTranscriptWindow === "function";

    const tail = createTranscriptTail({
      intervalMs: deps.intervalMs,
      fetchChunk: async (offset) => {
        // Layout rebuilds (project switch, pane close) replace the
        // wrapper; a disconnected root means the overlay is a ghost.
        if (!entry.view.root.isConnected) {
          close(paneId, "wrapper left the DOM");
          return Promise.resolve({ chunk: "", nextOffset: offset, hasMore: false });
        }
        if (debug()) log(`poll pane=${paneId} offset=${offset}`);
        if (needWindow && api.getTranscriptWindow) {
          const win = await api.getTranscriptWindow(projectId, sessionId);
          needWindow = false;
          if (win.start > 0) {
            entry.view.setHasEarlier(true);
            void backfill(paneId, entry, api, projectId, sessionId, win.start);
          }
          return win;
        }
        return api.getTranscript(projectId, sessionId, offset);
      },
      onChunk: (chunk) => {
        const update = parser.push(chunk);
        if (firstChunk) {
          firstChunk = false;
          log(
            `first chunk pane=${paneId} bytes=${chunk.length} turns=${parser.turns.length}`,
          );
        }
        if (showedError) {
          showedError = false;
          entry.view.setStatus(sawTurns ? { kind: "live" } : { kind: "loading", message: "Loading transcript…" });
        }
        if (update) {
          if (!sawTurns) {
            sawTurns = true;
            entry.view.setStatus({ kind: "live" });
          }
          entry.view.render(
            entry.older.length === 0 ? parser.turns : entry.older.concat(parser.turns),
            entry.older.length + update.firstChanged,
          );
          if (debug()) {
            const b = entry.view.body;
            log(
              `render pane=${paneId} turns=${parser.turns.length} firstChanged=${update.firstChanged} scrollHeight=${b.scrollHeight} clientHeight=${b.clientHeight} scrollTop=${b.scrollTop}`,
            );
          }
        } else if (!sawTurns) {
          entry.view.setStatus({
            kind: "empty",
            message: "Transcript has no chat turns yet.",
          });
        }
      },
      onError: (err) => {
        const status = err instanceof HttpError ? err.status : undefined;
        log(`tail error pane=${paneId} status=${status ?? "?"}: ${String(err)}`);
        if (status === 404 && canFallback && firstChunk) {
          // Stale tab session id (pane respawned) — re-resolve once.
          log(`stale tab session pane=${paneId} — re-resolving via session list`);
          entry.tail?.stop();
          void (async () => {
            const fresh = await resolveTranscriptSession({
              paneId,
              listSessions: () => api.listSessions(projectId),
            });
            if (open.get(paneId) !== entry) return;
            if (!fresh || fresh === sessionId) {
              log(`re-resolve failed pane=${paneId} fresh=${fresh ?? "none"}`);
              entry.view.setStatus({
                kind: "error",
                message: "Transcript not found on the station (404).",
              });
              return;
            }
            log(`re-resolved pane=${paneId} session=${fresh.slice(0, 8)}`);
            startTail(paneId, entry, api, projectId, fresh, false);
          })();
          return;
        }
        showedError = true;
        entry.view.setStatus({
          kind: "error",
          message: `Transcript fetch failed${status ? ` (${status})` : ""} — retrying…`,
        });
      },
    });
    entry.tail = tail;
    tail.start();
  }

  /**
   * Fill in the conversation above what is shown, newest window first,
   * until the top is reached. Stops when the overlay closes; waits while
   * the owner says the overlay is not on screen.
   */
  async function backfill(
    paneId: string,
    entry: OpenEntry,
    api: TranscriptApi,
    projectId: string,
    sessionId: string,
    from: number,
  ): Promise<void> {
    let start = from;
    let errors = 0;
    const alive = (): boolean => open.get(paneId) === entry && entry.view.root.isConnected;
    while (start > 0 && alive() && api.getTranscriptWindow) {
      if (deps.canBackfill && !deps.canBackfill(entry.view.root)) {
        await sleep(BACKFILL_WAIT_MS);
        continue;
      }
      let win: TranscriptWindow;
      try {
        win = await api.getTranscriptWindow(projectId, sessionId, start);
        errors = 0;
      } catch (err) {
        errors += 1;
        log(`backfill error pane=${paneId} before=${start} (${errors}/${BACKFILL_MAX_ERRORS}): ${String(err)}`);
        if (errors >= BACKFILL_MAX_ERRORS) break;
        await sleep(BACKFILL_WAIT_MS);
        continue;
      }
      if (!alive()) return;
      if (win.start >= start) {
        log(`backfill made no progress pane=${paneId} before=${start} start=${win.start}`);
        break;
      }
      const parser = new TranscriptParser();
      parser.push(win.chunk.endsWith("\n") ? win.chunk : win.chunk + "\n");
      if (parser.turns.length > 0) {
        entry.older = parser.turns.concat(entry.older);
        entry.view.prepend(parser.turns);
      }
      start = win.start;
      // Yield so a long history never blocks input or painting.
      await sleep(0);
    }
    if (alive() && start === 0) entry.view.setHasEarlier(false);
    if (start === 0) log(`backfill complete pane=${paneId} olderTurns=${entry.older.length}`);
  }

  return {
    toggle,
    openSleeping,
    closeSleeping: (paneId) => {
      if (open.get(paneId)?.sleeping) close(paneId, "pane woke");
    },
    isSleeping: (paneId) => open.get(paneId)?.sleeping === true,
    markWaking: (paneId) => {
      const entry = open.get(paneId);
      if (entry?.sleeping) entry.view.setWaking();
    },
    setSleepReason: (paneId, text) => {
      const entry = open.get(paneId);
      if (entry?.sleeping) entry.view.setSleepReason(text);
    },
    isOpen: (paneId) => open.has(paneId),
    get: (paneId) => {
      const entry = open.get(paneId);
      return entry ? { view: entry.view } : null;
    },
    closeAll: () => {
      for (const paneId of [...open.keys()]) close(paneId, "close-all");
    },
  };
}
