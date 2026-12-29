// Stand-in daemons for browser e2e. Each one answers the HTTP routes the
// satellite calls at boot and in the Orchestrate view, records every
// request, and serves two websockets: a pane socket that says hello and
// idles, and the orchestrator channel, on which a test can push a view.

import http from "node:http";
import type { AddressInfo } from "node:net";
import { WebSocketServer, type WebSocket } from "ws";
import type { Page } from "@playwright/test";
import type {
  Chat,
  ChatSummary,
  ChatWindowResponse,
  InboxInfo,
  InboxLogEntry,
  OrchestratorPermissions,
  OrchViewEntry,
  OrchViewMessage,
  OrchArtifact,
  Pane,
  PaneArtifact,
  Project,
} from "../../proto/proto";

export interface Recorded {
  method: string;
  path: string;
  body: unknown;
}

export interface MockDaemonOptions {
  machine: string;
  projects: Project[];
  chats: Chat[];
  /** Hold the answer to POST /orchestrator/open this long (a cold start). */
  openDelayMs?: number;
  /** Stored summaries by chat id, newest first. */
  summaries?: Record<string, ChatSummary[]>;
  /** Published artifacts by pane id, newest first (the pane's chip strip). */
  artifacts?: Record<string, PaneArtifact[]>;
  /**
   * Panes whose chat was resumed cut off mid-turn (`continue_offered`).
   * POST …/continue answers 200 and DELETE 204 while offered, 409 after;
   * typing into the pane drops the offer, as the daemon does.
   */
  continueOffered?: string[];
  /**
   * Orchestrators after the first, which every daemon has. Each one's pane
   * is `p_orch_<id>`; set, the view message lists them all.
   */
  extraOrchestrators?: { id: string; name: string; placed?: string[] }[];
  /** Raw bytes every pane is replayed on attach (scrollback, mode switches). */
  paneReplay?: string;
  /** What /health says the daemon's age is; default an hour. */
  uptimeSec?: number;
  /** JSONL transcripts by session id; the transcript route pages them as the daemon does. */
  transcripts?: Record<string, string>;
  /** What GET /inboxes lists; subscribe, unsubscribe and permission change it. */
  inboxes?: InboxInfo[];
  /** GET /inboxes/messages entries by inbox name, newest first. */
  inboxMessages?: Record<string, InboxLogEntry[]>;
  /** GET /chats/window: each chat's messages and sends, by chat id, oldest first. */
  windows?: Record<string, ChatWindowResponse>;
  /** Projects list each Claude pane's session_id, as the daemon does. */
  paneSessions?: boolean;
  /**
   * Set: the daemon keeps reck.db. GET /orchestrator/artifacts answers this
   * strip and PUT /orchestrator/panel is accepted. Unset: both answer 503,
   * as a daemon without reck.db does.
   */
  orchestratorStrip?: OrchArtifact[];
}

export interface MockDaemon {
  url: string;
  port: number;
  requests: Recorded[];
  /** Requests the mock had no answer for (answered 404). */
  unhandled: Recorded[];
  /** Messages the satellite sent on the orchestrator channel. */
  channelMessages: unknown[];
  /** Input the satellite wrote into a pane's PTY, decoded. */
  paneInputs: string[];
  /** Panes the satellite opened a socket to, in order. */
  paneSockets: string[];
  /** Sizes the satellite gave a pane, as "pane colsxrows", in order. */
  paneResizes: string[];
  pushView(v: Partial<OrchViewMessage>): void;
  setChats(chats: Chat[]): void;
  /** Replace a pane's artifacts, as a publish in its chat would. */
  setArtifacts(paneId: string, artifacts: PaneArtifact[]): void;
  /** Open or drop a pane's Continue offer. */
  setContinueOffered(paneId: string, offered: boolean): void;
  close(): Promise<void>;
}

/** A plain-text answer with its own status, for routes that are not 200 JSON. */
class Reply {
  constructor(
    readonly status: number,
    readonly text: string,
  ) {}
}

/** The daemon's transcriptMaxChunk. */
const TRANSCRIPT_WINDOW = 1 << 20;

export const ORCH_PROJECT = "__reck_orchestrator__";

/** What a daemon answers for an orchestrator whose permissions were never set. */
export function defaultPermissions(): OrchestratorPermissions {
  return {
    projects: { mode: "all", list: [] },
    actions: { read: true, send: true, open: true, close: true, place: true },
    reports: true,
    launch: { model: "", effort: "", remote_control: "inherit" },
    extra_instructions: "",
    inbox: false,
  };
}
export const ORCH_PANE = "p_orch";

function panesOf(
  chats: Chat[],
  projectId: string,
  artifacts: Record<string, PaneArtifact[]>,
  continueOffered: ReadonlySet<string> = new Set(),
  sessions = false,
): Pane[] {
  return chats
    .filter((c) => c.project_id === projectId && c.pane_id)
    .map((c) => ({
      id: c.pane_id!,
      kind: c.kind,
      state: c.state === "asleep" ? "hibernated" : "running",
      stoplight: "gray",
      display_name: c.name,
      claude_session_id: c.session_id,
      ...(artifacts[c.pane_id!]?.length ? { artifacts: artifacts[c.pane_id!] } : {}),
      ...(continueOffered.has(c.pane_id!) ? { continue_offered: true } : {}),
      ...(sessions ? { session_id: c.session_id } : {}),
      ...(c.last_sleep ? { last_sleep: c.last_sleep } : {}),
    })) as Pane[];
}

export async function startMockDaemon(opts: MockDaemonOptions): Promise<MockDaemon> {
  let chats = opts.chats;
  const summaries: Record<string, ChatSummary[]> = { ...(opts.summaries ?? {}) };
  let artifacts: Record<string, PaneArtifact[]> = { ...(opts.artifacts ?? {}) };
  const continueOffered = new Set(opts.continueOffered ?? []);
  let artifactSettings = { max_per_chat: 20, max_per_orchestrator: 50 };
  // Only the station's daemon runs its chats in pane holders.
  const holders = opts.machine === "station";
  let holderUpgrade = {
    available: holders,
    note: holders ? undefined : "chats on this machine don't run in pane holders",
    enabled: false,
    idle_minutes: 30,
    orchestrator_idle_minutes: 120,
    gap_minutes: 5,
  };
  // Chats asked to summarise now: the next read finishes the summary.
  const writing = new Set<string>();
  const requests: Recorded[] = [];
  const unhandled: Recorded[] = [];
  const channelMessages: unknown[] = [];
  const channels = new Set<WebSocket>();
  const paneInputs: string[] = [];
  const paneResizes: string[] = [];
  const paneSockets: string[] = [];
  let view: OrchViewMessage = {
    type: "view",
    machine: opts.machine,
    stoplight: "gray",
    placed: [],
  };
  const extras = opts.extraOrchestrators ?? [];
  const paneOf = (id: string) => (id === "main" ? ORCH_PANE : `${ORCH_PANE}_${id}`);
  const started = new Set<string>();
  const closed = new Set<string>();
  const permissions = new Map<string, OrchestratorPermissions>();
  /** The view as sent: every orchestrator listed when there is more than one. */
  const withOrchestrators = (v: OrchViewMessage): OrchViewMessage => {
    if (extras.length === 0) return v;
    const entry = (id: string, name: string, first: boolean, placed: string[]): OrchViewEntry => ({
      id, name, first, stoplight: "gray", placed, ...(started.has(id) ? { pane_id: paneOf(id) } : {}),
      ...(closed.has(id) ? { closed: true } : {}),
    });
    return {
      ...v,
      orchestrators: v.orchestrators ?? [
        entry("main", "Orchestrator", true, v.placed),
        ...extras.map((o) => entry(o.id, o.name, false, o.placed ?? [])),
      ],
    };
  };

  // Inboxes: a copy, so a test's fixture is not changed under it.
  let inboxes: InboxInfo[] = structuredClone(opts.inboxes ?? []);
  const inboxMessages = opts.inboxMessages ?? {};
  const chatName = (id: string) => {
    const c = chats.find((x) => x.id === id);
    return c ? `${c.project_name} / ${c.name}` : "";
  };
  const inboxRoute = (method: string, p: string, q: URLSearchParams, body: unknown): unknown | undefined => {
    if (method === "GET" && p === "/inboxes") return { inboxes };
    if (method === "GET" && p === "/inboxes/messages") return { entries: inboxMessages[q.get("inbox") ?? ""] ?? [] };
    const b = (body ?? {}) as { inbox?: string; chat_id?: string; mode?: "ask" | "act" };
    if (method === "POST" && (p === "/inboxes/subscribe" || p === "/inboxes/unsubscribe")) {
      inboxes = inboxes.map((i) => {
        if (i.name !== b.inbox) return i;
        const rest = i.subscribers.filter((s) => s.chat_id !== b.chat_id);
        if (p === "/inboxes/unsubscribe") return { ...i, subscribers: rest };
        const added = { chat_id: b.chat_id ?? "", name: chatName(b.chat_id ?? ""), read_up_to: "", unread: 0, permission: "ask" as const };
        return { ...i, subscribers: [...rest, added] };
      });
      return {};
    }
    if (method === "POST" && p === "/inboxes/permission") {
      inboxes = inboxes.map((i) => ({
        ...i,
        subscribers: i.subscribers.map((s) => (s.chat_id === b.chat_id ? { ...s, permission: b.mode ?? s.permission } : s)),
      }));
      return {};
    }
    return undefined;
  };

  const route = (method: string, path: string, body: unknown): unknown | undefined => {
    const url = new URL(path, "http://x");
    const p = url.pathname;
    if (method === "GET" && p === "/health") {
      return { status: "ok", version: "e2e", uptime_sec: opts.uptimeSec ?? 3600, machine: opts.machine };
    }
    if (method === "GET" && p === "/projects") return { projects: opts.projects };
    // The satellite pushes its saved local project list; the mock keeps its own.
    if (method === "PUT" && p === "/projects") return { projects: opts.projects };
    if (method === "GET" && p === "/chats/reports") return { epoch: "e2e", reports: [] };
    const inbox = inboxRoute(method, p, url.searchParams, body);
    if (inbox !== undefined) return inbox;
    // The app names the chat by chat id, session or pane.
    const summaryChat = (chat?: string | null, session?: string | null, pane?: string | null): string =>
      chat ||
      chats.find((c) => (session && c.session_id === session) || (!session && pane && c.pane_id === pane))?.id ||
      "";
    if (method === "GET" && p === "/chats/summaries") {
      const q = url.searchParams;
      const id = summaryChat(q.get("chat"), q.get("session"), q.get("pane"));
      const before = url.searchParams.get("before");
      const limit = Number(url.searchParams.get("limit") ?? 20);
      const wasWriting = writing.delete(id);
      if (wasWriting) {
        const at = new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
        summaries[id] = [{ at, trigger: "now", kind: "summary", text: "Fresh summary." }, ...(summaries[id] ?? [])];
      }
      const all = summaries[id] ?? [];
      const page = (before ? all.filter((s) => s.at < before) : all).slice(0, limit);
      return { summaries: page, writing: false };
    }
    if (method === "GET" && p === "/chats/window") {
      const q = url.searchParams;
      const id = summaryChat(q.get("chat"), q.get("session"), q.get("pane"));
      const win = opts.windows?.[id];
      if (!win) return undefined;
      const since = q.get("since") ?? "";
      const until = q.get("until") ?? "";
      const inside = (at: string) => (!since || at >= since) && (!until || at <= until);
      return {
        messages: win.messages.filter((m) => inside(m.at ?? "")),
        sends: win.sends.filter((m) => inside(m.at)),
      };
    }
    if (method === "POST" && p === "/chats/summaries/now") {
      const b = (body ?? {}) as { chat_id?: string; session_id?: string; pane_id?: string };
      writing.add(summaryChat(b.chat_id, b.session_id, b.pane_id));
      return { started: true };
    }
    if (method === "GET" && p === "/chats") {
      const states = url.searchParams.get("state")?.split(",") ?? url.searchParams.getAll("states");
      const wanted = states.flatMap((s) => s.split(",")).filter(Boolean);
      const listed = wanted.length ? chats.filter((c) => wanted.includes(c.state)) : chats;
      // Like the daemon: each chat carries its pane's artifacts.
      return {
        chats: listed.map((c) => (c.pane_id && artifacts[c.pane_id]?.length ? { ...c, artifacts: artifacts[c.pane_id] } : c)),
      };
    }
    if (p === "/settings/holder-upgrade" && method === "GET") return holderUpgrade;
    if (p === "/settings/holder-upgrade" && method === "PUT") {
      holderUpgrade = { ...holderUpgrade, ...(body as object) };
      return holderUpgrade;
    }
    if (p === "/settings/artifacts" && method === "GET") return artifactSettings;
    if (p === "/settings/artifacts" && method === "PUT") {
      const b = (body ?? {}) as { max_per_chat?: number; max_per_orchestrator?: number };
      const n = b.max_per_chat;
      if (typeof n === "number" && n >= 1 && n <= 100) artifactSettings = { ...artifactSettings, max_per_chat: n };
      const o = b.max_per_orchestrator;
      if (typeof o === "number" && o >= 1 && o <= 200) artifactSettings = { ...artifactSettings, max_per_orchestrator: o };
      return artifactSettings;
    }
    const list = () => ({
      orchestrators: [
        { id: "main", name: "Orchestrator", first: true, stoplight: "gray" },
        ...extras.map((o) => ({ id: o.id, name: o.name, first: false, stoplight: "gray", closed: closed.has(o.id) })),
      ],
    });
    if (method === "GET" && p === "/orchestrator/list") return list();
    const om = /^\/orchestrator\/([^/]+)\/(permissions|close|reopen)$/.exec(p);
    if (om) {
      const id = decodeURIComponent(om[1]);
      if (id !== "main" && !extras.some((o) => o.id === id)) return undefined;
      if (om[2] === "permissions" && method === "GET") return permissions.get(id) ?? defaultPermissions();
      if (om[2] === "permissions" && method === "PUT") {
        permissions.set(id, body as OrchestratorPermissions);
        return body;
      }
      if (om[2] === "close" && method === "POST" && id !== "main") {
        closed.add(id);
        started.delete(id);
        return list();
      }
      if (om[2] === "reopen" && method === "POST") {
        closed.delete(id);
        return list();
      }
    }
    if (method === "POST" && p === "/orchestrator/open") {
      const id = (body as { orchestrator?: string } | null)?.orchestrator || "main";
      started.add(id);
      if (id === "main") view = { ...view, pane_id: ORCH_PANE };
      return { project_id: ORCH_PROJECT, pane_id: paneOf(id), orchestrator: id };
    }
    if (p === "/orchestrator/panel" && method === "PUT") {
      if (!opts.orchestratorStrip) return new Reply(503, "no reck.db\n");
      return {};
    }
    if (p === "/orchestrator/artifacts" && method === "GET") {
      if (!opts.orchestratorStrip) return new Reply(503, "no reck.db\n");
      return { artifacts: opts.orchestratorStrip };
    }
    if (method === "POST" && p === "/orchestrator/view/remove") {
      const id = (body as { chat_id?: string } | null)?.chat_id;
      view = { ...view, placed: view.placed.filter((c) => c !== id) };
      return {};
    }
    const m = /^\/projects\/([^/]+)(\/.*)?$/.exec(p);
    if (m) {
      const id = decodeURIComponent(m[1]);
      const rest = m[2] ?? "";
      if (method === "GET" && rest === "") {
        if (id === ORCH_PROJECT) {
          return {
            id, name: "Orchestrator", cwd: "/orch",
            panes: ["main", ...extras.map((o) => o.id)].map((o) => ({
              id: paneOf(o), kind: "claude", state: "running", stoplight: "gray",
              ...(artifacts[paneOf(o)]?.length ? { artifacts: artifacts[paneOf(o)] } : {}),
            })),
          };
        }
        const proj = opts.projects.find((x) => x.id === id);
        if (!proj) return undefined;
        return { id, name: proj.name, cwd: proj.cwd, panes: panesOf(chats, id, artifacts, continueOffered, opts.paneSessions) };
      }
      const removal = /^\/panes\/([^/]+)\/artifacts\/remove$/.exec(rest);
      if (method === "POST" && removal) {
        const paneId = decodeURIComponent(removal[1]);
        const ref = (body as { artifact?: string } | null)?.artifact;
        const before = artifacts[paneId] ?? [];
        const after = before.filter((a) => a.url !== ref);
        artifacts = { ...artifacts, [paneId]: after };
        return { artifacts: after, removed: after.length !== before.length };
      }
      const cont = /^\/panes\/([^/]+)\/continue$/.exec(rest);
      if (cont && (method === "POST" || method === "DELETE")) {
        const paneId = decodeURIComponent(cont[1]);
        if (!continueOffered.delete(paneId)) {
          return new Reply(409, "this chat has no Continue to answer\n");
        }
        return method === "POST" ? { queued: false } : new Reply(204, "");
      }
      if (method === "POST" && rest === "/panes") return { pane_id: "p_new" };
      if (method === "GET" && rest === "/layout") return { layout: null };
      if (method === "PUT" && rest === "/layout") return {};
      if (method === "GET" && rest === "/sessions") return { sessions: [] };
      if (method === "POST" && /\/seen$/.test(rest)) return {};
    }
    return undefined;
  };

  /** GET /projects/:id/sessions/:sid/transcript, for a session a test gave one. */
  const serveTranscript = (rec: Recorded, res: http.ServerResponse): boolean => {
    const url = new URL(rec.path, "http://x");
    const sid = /^\/projects\/[^/]+\/sessions\/([^/]+)\/transcript$/.exec(url.pathname)?.[1];
    const whole = sid === undefined ? undefined : opts.transcripts?.[decodeURIComponent(sid)];
    if (whole === undefined) return false;
    const q = url.searchParams;
    const file = Buffer.from(whole);
    const backward = q.has("tail") || q.has("before");
    const end = q.has("before") ? Number(q.get("before")) : file.length;
    let start = backward ? Math.max(0, end - TRANSCRIPT_WINDOW) : Math.min(Number(q.get("offset") ?? 0), file.length);
    if (backward && start > 0) start = file.indexOf("\n", start) + 1;
    res.setHeader("Access-Control-Expose-Headers", "*");
    res.setHeader("X-Reck-Transcript-Offset", String(end));
    if (backward) res.setHeader("X-Reck-Transcript-Start", String(start));
    res.writeHead(200, { "Content-Type": "application/x-ndjson" }).end(file.subarray(start, end));
    return true;
  };

  const server = http.createServer((req, res) => {
    res.setHeader("Access-Control-Allow-Origin", "*");
    res.setHeader("Access-Control-Allow-Headers", "*");
    res.setHeader("Access-Control-Allow-Methods", "*");
    if (req.method === "OPTIONS") {
      res.writeHead(204).end();
      return;
    }
    let raw = "";
    req.on("data", (d) => (raw += d));
    req.on("end", () => {
      let body: unknown = null;
      try {
        body = raw ? JSON.parse(raw) : null;
      } catch {
        body = raw;
      }
      const rec = { method: req.method ?? "", path: req.url ?? "", body };
      requests.push(rec);
      if (serveTranscript(rec, res)) return;
      const out = route(rec.method, rec.path, body);
      if (out === undefined) {
        unhandled.push(rec);
        res.writeHead(404, { "Content-Type": "text/plain" }).end("not found");
        return;
      }
      const send = () =>
        out instanceof Reply
          ? res.writeHead(out.status, { "Content-Type": "text/plain" }).end(out.text)
          : res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(out));
      if (rec.path === "/orchestrator/open" && opts.openDelayMs) setTimeout(send, opts.openDelayMs);
      else send();
    });
  });

  const wss = new WebSocketServer({
    server,
    // Echo the first offered subprotocol, as the daemon does for the bearer.
    handleProtocols: (protocols) => [...protocols][0] ?? false,
  });
  wss.on("connection", (ws, req) => {
    if (req.url === "/ws/orchestrator") {
      channels.add(ws);
      ws.on("close", () => channels.delete(ws));
      ws.on("message", (d) => {
        try {
          channelMessages.push(JSON.parse(String(d)));
        } catch {
          channelMessages.push(String(d));
        }
      });
      ws.send(JSON.stringify(withOrchestrators(view)));
      return;
    }
    paneSockets.push(decodeURIComponent(/^\/ws\/[^/]+\/([^/?]+)/.exec(req.url ?? "")?.[1] ?? ""));
    ws.on("message", (d) => {
      try {
        const m = JSON.parse(String(d)) as { type?: string; data?: string; cols?: number; rows?: number };
        if (m.type === "resize") {
          const id = decodeURIComponent(/^\/ws\/[^/]+\/([^/?]+)/.exec(req.url ?? "")?.[1] ?? "");
          paneResizes.push(`${id} ${m.cols}x${m.rows}`);
        }
        if (m.type === "input" && typeof m.data === "string") {
          const text = Buffer.from(m.data, "base64").toString("latin1");
          paneInputs.push(text);
          // Typing drops a Continue offer. Roughly the daemon's IsUserInput:
          // the client's Ctrl+L redraw nudge after attach and terminal
          // chatter (focus reports, query replies) are not typing.
          const pane = /^\/ws\/[^/]+\/([^/?]+)/.exec(req.url ?? "")?.[1];
          const chatter = text === "\x0c" || text.startsWith("\x1b[") || text.startsWith("\x1b]");
          if (pane && !chatter) continueOffered.delete(decodeURIComponent(pane));
        }
      } catch {
        // not a pane message
      }
    });
    const replay = opts.paneReplay ? Buffer.from(opts.paneReplay, "latin1").toString("base64") : "";
    ws.send(JSON.stringify({ type: "hello", replay, cols: 80, rows: 24, stoplight: "gray" }));
  });

  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const port = (server.address() as AddressInfo).port;

  return {
    url: `http://127.0.0.1:${port}`,
    port,
    requests,
    unhandled,
    channelMessages,
    paneInputs,
    paneResizes,
    paneSockets,
    pushView(v) {
      view = { ...view, ...v };
      for (const ws of channels) ws.send(JSON.stringify(withOrchestrators(view)));
    },
    setChats(next) {
      chats = next;
    },
    setArtifacts(paneId, next) {
      artifacts = { ...artifacts, [paneId]: next };
    },
    setContinueOffered(paneId, offered) {
      if (offered) continueOffered.add(paneId);
      else continueOffered.delete(paneId);
    },
    async close() {
      for (const ws of wss.clients) ws.terminate();
      await new Promise<void>((r) => wss.close(() => r()));
      await new Promise<void>((r) => server.close(() => r()));
    },
  };
}

/**
 * Give the page the app API the Electron preload would, with both hosts
 * configured against the two mocks. `raised` collects window:raise calls.
 */
export async function installApp(
  page: Page,
  d: { station: MockDaemon; local: MockDaemon; config?: Record<string, unknown> },
): Promise<void> {
  await page.addInitScript(
    ({ stationUrl, localPort, extra }) => {
      const store = new Map<string, unknown>(Object.entries({
        settings: {
          station: { enabled: true, url: stationUrl },
          local: { enabled: true, port: localPort, autoStart: true },
        },
        "station.token": "e2e-station",
        ...extra,
      }));
      const w = window as unknown as Record<string, unknown>;
      w.__raised = [];
      w.__configSets = [];
      const noop = () => () => {};
      const leaf = (name: string) => {
        if (name.startsWith("on")) return noop;
        return async () => null;
      };
      const group = (over: Record<string, unknown>) =>
        new Proxy(over, { get: (t, k: string) => (k in t ? t[k] : leaf(k)) });
      w.reckAPI = new Proxy(
        {
          config: group({
            get: async (k: string) => (store.has(k) ? store.get(k) : null),
            set: async (k: string, v: unknown) => {
              store.set(k, v);
              (w.__configSets as unknown[]).push([k, v]);
              return true;
            },
          }),
          daemon: group({
            status: async () => ({ running: true, binary: "mock" }),
            start: async () => ({ ok: true }),
            stop: async () => ({ ok: true }),
            localToken: async () => "e2e-local",
          }),
          layout: group({
            save: async (projectId: string, tree: unknown) => {
              const all = (store.get("layouts_v2") ?? {}) as Record<string, unknown>;
              store.set("layouts_v2", { ...all, [projectId]: tree });
              (w.__configSets as unknown[]).push(["layouts_v2", store.get("layouts_v2")]);
              return true;
            },
          }),
          windows: group({
            // One Reck window: no bridge to others (this-window.ts).
            term: undefined,
            state: undefined,
            saveView: undefined,
            claim: undefined,
            routeShow: undefined,
            open: undefined,
            onChanged: undefined,
            raise: async (paneId?: string) => {
              (w.__raised as unknown[]).push(paneId ?? null);
              return { ok: true };
            },
            getDetachedPaneInfo: () => null,
            onPopoutClosed: noop,
          }),
          mount: group({ status: async () => ({ state: "unmounted" }), onStatus: noop }),
          tailscale: group({ status: async () => ({ state: "unknown" }) }),
          paths: group({ localMountPoint: async () => "/tmp/reck" }),
          // Tests open Preferences by calling window.__openPreferences().
          onMenuPreferences: (cb: () => void) => {
            w.__openPreferences = cb;
            return () => {};
          },
        } as Record<string, unknown>,
        { get: (t, k: string) => (k in t ? t[k] : k.startsWith("on") ? noop : group({})) },
      );
    },
    { stationUrl: d.station.url, localPort: d.local.port, extra: d.config ?? {} },
  );
}

export const mockProject = (id: string, name: string): Project =>
  ({ id, name, cwd: "/w/" + id, stoplight: "gray", pane_count: 1 }) as Project;

export const mockChat = (machine: string, projectId: string, n: string, over: Partial<Chat> = {}): Chat => ({
  id: `${machine}|${projectId}|s:${n}`,
  machine,
  project_id: projectId,
  project_name: projectId,
  name: n,
  kind: "claude",
  state: "running",
  last_active_at: new Date().toISOString(),
  pane_id: "p_" + n,
  session_id: n,
  awake: true,
  ...over,
});
