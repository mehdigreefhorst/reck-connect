import type {
  HealthResponse,
  ProjectsListResponse,
  ProjectDetail,
  CreatePaneRequest,
  CreatePaneResponse,
  DeletePaneResponse,
  PaneKind,
  AddProjectRequest,
  AddProjectResponse,
  PutProjectsEntry,
  PutProjectsRequest,
  PutProjectsResponse,
  SessionsListResponse,
  RestoreCandidatesResponse,
  DismissSessionsRequest,
  DismissSessionsResponse,
  ArchiveProjectResponse,
  PaneUploadResponse,
  RenameRequest,
  KeepAwakeRequest,
  ContinueResponse,
  ArtifactRef,
  ArtifactSettings,
  ArtifactSettingsUpdate,
  ArtifactsResponse,
  HibernationSettings,
  HibernationSettingsUpdate,
  HolderUpgradeSettings,
  HolderUpgradeSettingsUpdate,
  DictationProvidersResponse,
  ChatState,
  ChatsListResponse,
  ChatSearchResponse,
  ChatReadResponse,
  ChatReportsResponse,
  ChatSendRequest,
  ChatSendResponse,
  ChatAnswerRequest,
  ChatAnswerResponse,
  ChatModelRequest,
  ChatModelResponse,
  ChatOpenRequest,
  ChatStart,
  ChatResumeRequest,
  ChatSummariesResponse,
  ChatWindowResponse,
  ChatSummarizeNowRequest,
  ChatSummarizeNowResponse,
  OrchestratorOpenRequest,
  OrchestratorSettings,
  OrchestratorSettingsUpdate,
  OrchestratorOpenResponse,
  OrchestratorTarget,
  OrchestratorInfo,
  OrchestratorList,
  OrchestratorCreateRequest,
  OrchestratorNameRequest,
  OrchestratorPermissions,
  OrchViewRemoveRequest,
  OrchArtifactsResponse,
  OrchPanelRequest,
  InboxesResponse,
  InboxMessagesResponse,
  InboxPermission,
  InboxPermissionRequest,
  InboxSubscribeRequest,
  InboxWaitRequest,
} from "@proto/proto";

export interface ClientConfig {
  baseUrl: string; // e.g. http://127.0.0.1:7315 (local) or http://100.x.y.z:7315 (Tailscale CGNAT)
  token?: string;
  /**
   * Per-request timeout in ms. Without this, the OS TCP-connect timeout
   * (~75 s on macOS) strands the poll loop when the station is
   * unreachable — the CONN dot stays green for over a minute while the
   * fetch hangs. Defaults to 5000 ms; override via init.signal to bypass.
   */
  timeoutMs?: number;
}

/** Per-call overrides. `timeoutMs` replaces the client's default timeout. */
export interface CallOptions {
  timeoutMs?: number;
}

export class HttpError extends Error {
  constructor(public status: number, public statusText: string, public body: string) {
    super(`${status} ${statusText}: ${body}`);
    this.name = "HttpError";
  }
}

/**
 * One offset-addressed slice of a Claude session's JSONL transcript
 * (`GET /projects/:id/sessions/:sid/transcript`). Offsets are byte
 * positions in the file on the daemon side — resume from `nextOffset`,
 * and keep fetching immediately while `hasMore` (the daemon caps each
 * response so a multi-MB catch-up is paged).
 */
export interface TranscriptChunk {
  chunk: string;
  nextOffset: number;
  hasMore: boolean;
}

/** A slice of a transcript read backwards from its end (or from `before`),
 *  cut at line boundaries. `start` is where the slice begins; 0 means it
 *  reaches the top of the conversation. `nextOffset` is where it ends. */
export interface TranscriptWindow extends TranscriptChunk {
  start: number;
}

/** Bin width for `GET /usage/histogram`. Grammar: fixed widths
 * `"<N>m" | "<N>h" | "<N>d"` (e.g. "1m", "30m", "4h", "1d"), calendar
 * `"month"`, plus legacy aliases `"hour"`/`"day"`. The daemon rejects
 * anything else (and any range that would exceed its bin cap). */
export type UsageHistogramBucket = string;

/**
 * One dense bin of `GET /usage/histogram`. Token sums come from the
 * daemon's authoritative per-turn counts; the quota peaks are the MAX
 * 5h/7d used-% sampled inside the bin (absent when no quota sample
 * landed there — quota is account-level and ignores the project
 * filter). `t` is the bin start in unix seconds.
 */
export interface UsageHistogramBin {
  t: number;
  input: number;
  output: number;
  cache_creation: number;
  cache_read: number;
  total: number;
  turns: number;
  five_hour_peak?: number;
  seven_day_peak?: number;
}

/** The account's subscription tier in force at the end of one local day.
 * `subscription` is `"pro" | "max" | "team" | "enterprise" | "none"`, or
 * `"unknown"` for days before the daemon first observed a plan. `day` is
 * the local-midnight bin start in unix seconds. */
export interface UsagePlanDay {
  day: number;
  subscription: string;
  /** The entitlement string, e.g. `"default_claude_max_5x"`; `""` when the
   * daemon's credential blob didn't report one.
   *
   * PREFER THIS over `subscription` for display. The two disagree:
   * `subscription` comes from `subscriptionType`, which goes stale after an
   * upgrade (it reads `"pro"` on an account that has been Max 5x for
   * months), while this tracks the actual entitlement — and it is the only
   * field that distinguishes Max 5x from Max 20x at all. Fall back to
   * `subscription` when it is empty. */
  rate_limit_tier?: string;
}

/** Envelope for `GET /usage/histogram`. `enabled: false` means the
 * daemon runs without a usage store (bins/bucket absent).
 *
 * `plan_days` / `plan_summary` are ALWAYS day-granular regardless of
 * `bucket`: zooming narrows the range but never subdivides the plan.
 * `plan_summary` counts days per tier (e.g. `{max: 40, pro: 5}`). Both
 * are absent when the plan lookup failed. */
/** One rate-limit window's live state plus the burn rates projected from
 * it, in percentage points per hour.
 *
 * `used_percentage` at `ts` is the latest ACTUAL reading — project from
 * this, not from the plotted series, whose last value is a per-bin `MAX()`
 * that has then been forward-filled.
 *
 * `resets_at` is Anthropic-reported and exact; `window_start` is it minus
 * the window width. Neither is inferred from the series dropping to zero,
 * because bin `MAX()` hides a reset whenever one bin straddles it.
 *
 * `rate_low` / `rate_high` are the 10th and 90th percentile of the burn
 * rates this account has actually sustained — "if you keep working at your
 * slowest / fastest observed pace". They are NOT a confidence interval and
 * must not be labelled as one. `rate_centre` is the median of the same
 * sample. All three come from raw rows on the daemon, so their quality does
 * not vary with the requested `bucket`. */
export interface UsageQuotaForecast {
  ts: number;
  used_percentage: number;
  resets_at: number;
  window_start: number;
  rate_centre: number;
  rate_low: number;
  rate_high: number;
}

/** Live windows, keyed by bucket. A bucket is absent when the daemon has
 * nothing trustworthy to say: no reading carried an expiry, the newest
 * window has already reset, or too few active intervals survived to fit. */
export interface UsageQuotaForecasts {
  five_hour?: UsageQuotaForecast;
  seven_day?: UsageQuotaForecast;
}

export interface UsageHistogramResponse {
  enabled: boolean;
  bucket?: UsageHistogramBucket;
  since?: number;
  until?: number;
  bins?: UsageHistogramBin[];
  plan_days?: UsagePlanDay[];
  plan_summary?: Record<string, number>;
  /** Describes the LIVE windows, so it is unrelated to `since`/`until`.
   * Callers must check the plotted range contains now before drawing it. */
  quota_forecast?: UsageQuotaForecasts;
}


/** Which table a CSV export draws from. `binned` is the plotted series
 * (one row per bin); `turns` and `quota` are raw, unbinned rows. */
export type UsageExportDataset = "binned" | "turns" | "quota";

/** Caller-side params for `getUsageExportCsv`. `bucket` is required for
 * `binned` and ignored otherwise; `projectId` applies to `binned` and
 * `turns` (quota is account-level and ignores it). */
export interface UsageExportParams {
  dataset: UsageExportDataset;
  since: number; // unix seconds, inclusive
  until: number; // unix seconds, exclusive
  bucket?: UsageHistogramBucket;
  projectId?: string;
  tzOffsetMin?: number;
}

/** A completed export: the CSV body and the daemon's suggested filename. */
export interface UsageExportResult {
  csv: string;
  filename: string;
}

/** Exports can span a year of raw rows, so they get a longer ceiling
 * than the small JSON reads the rest of this client makes. */
const USAGE_EXPORT_TIMEOUT_MS = 120_000;
// Answering a Continue waits for a resumed (or sleeping) chat's agent to come
// up before typing, up to about 12 s on the daemon.
const CONTINUE_TIMEOUT_MS = 20_000;

/** Caller-side params for `getUsageHistogram`. `tzOffsetMin` is minutes
 * east of UTC (i.e. `-new Date().getTimezoneOffset()`), so day/month
 * bins align to the caller's local midnight rather than the station's. */
export interface UsageHistogramParams {
  bucket: UsageHistogramBucket;
  since: number; // unix seconds, inclusive
  until: number; // unix seconds, exclusive
  projectId?: string;
  tzOffsetMin?: number;
}

/** How often the station polls account quota. `intervalSec` is kept even
 * while `enabled` is false, so switching polling off and back on restores
 * the period the user chose rather than resetting it to a default. */
export interface UsagePollSettings {
  enabled: boolean;
  intervalSec: number;
}

/** `GET`/`PUT /usage/poll-settings`. The daemon reports the bounds it
 * enforces alongside the value, so callers can validate against the real
 * clamp rather than keeping their own copy of the numbers in sync. */
export interface UsagePollSettingsResponse extends UsagePollSettings {
  minIntervalSec: number;
  maxIntervalSec: number;
}

/** Wire shape of the above, snake_case as the daemon sends it. */
interface UsagePollSettingsWire {
  enabled: boolean;
  interval_sec: number;
  min_interval_sec: number;
  max_interval_sec: number;
}

function pollSettingsFromWire(w: UsagePollSettingsWire): UsagePollSettingsResponse {
  return {
    enabled: w.enabled,
    intervalSec: w.interval_sec,
    minIntervalSec: w.min_interval_sec,
    maxIntervalSec: w.max_interval_sec,
  };
}

/**
 * Raised when the daemon returns a 2xx response but the body doesn't
 * look like JSON — typically a proxy/CDN intercepting the request
 * and returning HTML, or an endpoint that legitimately responded with
 * 204 No Content (which res.json() would reject as a SyntaxError
 * from outside the typed error surface).
 *
 * Callers can distinguish this from HttpError (non-2xx) and handle
 * it without a generic try/catch. The status and content-type are
 * attached for diagnostics.
 */
export class HttpContentTypeError extends Error {
  constructor(public status: number, public contentType: string | null, public bodyPreview: string) {
    super(
      `unexpected content-type ${contentType ?? "(missing)"} on ${status}: ${bodyPreview.slice(0, 120)}`,
    );
    this.name = "HttpContentTypeError";
  }
}

export class ApiClient {
  constructor(public config: ClientConfig) {}

  /**
   * Replace the bearer token used for HTTP + WS auth. Used by the
   * 1008-close → token-rotate path in the Satellite renderer (and by
   * the per-host registry that owns these instances under hybrid mode,
   * an earlier release Phase 3): the daemon rejected the current token on the
   * WS upgrade, the user pasted a fresh one, and every subsequent
   * `fetch()` / `wsSubprotocols()` call needs to pick it up without
   * re-creating the client.
   *
   * Pass `undefined` to clear the token (e.g. local-loopback daemon
   * running with an empty `DAEMON_TOKEN`). The HTTP path then drops
   * the `Authorization` header; `wsSubprotocols()` returns `[]`.
   */
  setToken(token: string | undefined): void {
    this.config.token = token;
  }

  private async fetch<T>(path: string, init?: RequestInit): Promise<T> {
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
      ...((init?.headers as Record<string, string>) ?? {}),
    };
    if (this.config.token) {
      headers["Authorization"] = "Bearer " + this.config.token;
    }
    const signal = init?.signal ?? AbortSignal.timeout(this.config.timeoutMs ?? 5000);
    const res = await fetch(this.config.baseUrl + path, {
      ...init,
      headers,
      signal,
    });
    if (!res.ok) {
      throw new HttpError(res.status, res.statusText, await res.text());
    }
    // Content-type guard: a 2xx from a proxy/CDN intercepting the
    // request can legitimately return HTML ("portal page") or an empty
    // 204. Both would crash res.json() with an unhandled SyntaxError
    // outside the typed error path. Check the content-type header
    // explicitly before parsing, and surface a typed error otherwise.
    if (res.status === 204) {
      // No Content: some endpoints return this legitimately. Treat as
      // an empty response; callers that expect a typed body will blow
      // up at the `as T` cast on field access, which is the same
      // behaviour as before — just without the mystery SyntaxError.
      return null as unknown as T;
    }
    const ct = res.headers.get("content-type");
    if (!ct || !ct.toLowerCase().includes("application/json")) {
      const body = await res.text();
      throw new HttpContentTypeError(res.status, ct, body);
    }
    return (await res.json()) as T;
  }

  /**
   * Like `fetch<T>` but for endpoints that legitimately return something
   * other than JSON. Shares the base URL, bearer token, and error
   * handling; skips the content-type guard, since the whole point is a
   * non-JSON body. Returns the raw text plus the response headers so the
   * caller can read things like a server-suggested filename.
   */
  private async fetchText(
    path: string,
    init?: RequestInit,
  ): Promise<{ text: string; headers: Headers }> {
    const headers: Record<string, string> = {
      ...((init?.headers as Record<string, string>) ?? {}),
    };
    if (this.config.token) {
      headers["Authorization"] = "Bearer " + this.config.token;
    }
    const signal = init?.signal ?? AbortSignal.timeout(this.config.timeoutMs ?? 5000);
    const res = await fetch(this.config.baseUrl + path, { ...init, headers, signal });
    if (!res.ok) {
      throw new HttpError(res.status, res.statusText, await res.text());
    }
    return { text: await res.text(), headers: res.headers };
  }

  /**
   * Export usage data as CSV (issue #95). Returns the file body and the
   * filename the daemon suggests, which encodes the dataset and range so
   * a saved file is self-describing.
   *
   * Uses a longer timeout than the default: an export can cover a year
   * of raw rows, which is a different shape of request from the small
   * JSON reads the rest of this client makes.
   */
  async getUsageExportCsv(
    params: UsageExportParams,
    init?: RequestInit,
  ): Promise<UsageExportResult> {
    const q = new URLSearchParams({
      dataset: params.dataset,
      since: String(params.since),
      until: String(params.until),
    });
    if (params.bucket) q.set("bucket", params.bucket);
    if (params.projectId) q.set("project_id", params.projectId);
    if (params.tzOffsetMin !== undefined) {
      q.set("tz_offset_min", String(params.tzOffsetMin));
    }
    const signal = init?.signal ?? AbortSignal.timeout(USAGE_EXPORT_TIMEOUT_MS);
    const { text, headers } = await this.fetchText(`/usage/export.csv?${q}`, {
      ...init,
      signal,
    });
    return {
      csv: text,
      filename: headers.get("X-Reck-Export-Filename") || "reck-usage.csv",
    };
  }

  health(init?: RequestInit) {
    return this.fetch<HealthResponse>("/health", init);
  }

  listProjects() {
    return this.fetch<ProjectsListResponse>("/projects");
  }

  /**
   * Fetch a project's pane list. Daemon-side `GET /projects/:id` has a
   * legacy "auto-spawn a default pane when the project is empty"
   * side-effect — useful as new-project UX on the primary host, but
   * actively wrong for secondary-host fetches in hybrid mode (issue
   * An earlier release: the bare GET on a station-resident project's local row spawns
   * a phantom Claude pane on every secondary-host roundtrip). Pass
   * `autoSpawn: false` for read-only secondary fetches; the default
   * (omitted, server-side `true`) preserves the starter-pane UX.
   *
   * Wire contract: the query string is added only when the caller
   * explicitly opts out (`autoSpawn: false`). Both omitted and
   * `autoSpawn: true` send the bare URL and rely on the daemon's default
   * `true` — that keeps the daemon's request log uncluttered for the
   * common path and avoids the daemon's strict 400-on-malformed-value
   * surface for callers that don't care.
   */
  getProject(
    id: string,
    init?: RequestInit & { autoSpawn?: boolean },
  ) {
    let path = `/projects/${encodeURIComponent(id)}`;
    let fetchInit: RequestInit | undefined = init;
    if (init && "autoSpawn" in init) {
      if (init.autoSpawn === false) path += "?autospawn=false";
      // Strip our extra option before handing init off to fetch — DOM
      // RequestInit rejects unknown keys silently, but typed callers
      // shouldn't see the leak either. Strip on every value (true,
      // false, undefined-via-explicit-key) so `init.autoSpawn` is never
      // visible to fetch regardless of caller pattern.
      const { autoSpawn: _drop, ...rest } = init;
      void _drop;
      fetchInit = rest;
    }
    return this.fetch<ProjectDetail>(path, fetchInit);
  }

  /**
   * Server-binned usage histogram for the usage view (issue #88). The
   * daemon does the aggregation, so the response is always a small,
   * dense series (≤1000 bins) regardless of range length.
   */
  getUsageHistogram(params: UsageHistogramParams, init?: RequestInit) {
    const q = new URLSearchParams({
      bucket: params.bucket,
      since: String(params.since),
      until: String(params.until),
    });
    if (params.projectId) q.set("project_id", params.projectId);
    if (params.tzOffsetMin !== undefined) {
      q.set("tz_offset_min", String(params.tzOffsetMin));
    }
    return this.fetch<UsageHistogramResponse>(`/usage/histogram?${q}`, init);
  }

  /**
   * How often the station polls account quota (issue #98). Throws
   * `HttpError` with status 404 when telemetry is disabled on the station
   * — this route deliberately 404s rather than returning the
   * `{enabled: false}` body the other usage reads use, because `enabled`
   * here means "polling is on" and the two would be indistinguishable.
   */
  async getUsagePollSettings(init?: RequestInit): Promise<UsagePollSettingsResponse> {
    return pollSettingsFromWire(
      await this.fetch<UsagePollSettingsWire>("/usage/poll-settings", init),
    );
  }

  /**
   * Saves the poll settings and applies them to the running poller — no
   * daemon restart. An interval outside the station's bounds is clamped
   * rather than refused, so the returned value is the one that actually
   * took effect and is what callers should render.
   */
  async putUsagePollSettings(settings: UsagePollSettings): Promise<UsagePollSettingsResponse> {
    const body = { enabled: settings.enabled, interval_sec: settings.intervalSec };
    return pollSettingsFromWire(
      await this.fetch<UsagePollSettingsWire>("/usage/poll-settings", {
        method: "PUT",
        body: JSON.stringify(body),
      }),
    );
  }

  createPane(
    projectId: string,
    kind: PaneKind,
    opts?: {
      resumeSessionId?: string;
      restoreSlotId?: string;
      extraArgs?: string[];
      /**
       * Satellite-stored "Reck Connect prompt" — app-wide system-prompt
       * text the user configures in Settings. Forwarded verbatim as
       * `global_preamble` and dropped when empty, so the daemon composes
       * only baseline + project preamble in that case. Subject to the same
       * 16 KiB combined cap the daemon enforces across all preamble layers.
       */
      globalPreamble?: string;
    },
  ) {
    const body: CreatePaneRequest = { kind };
    if (opts?.resumeSessionId) body.resume_session_id = opts.resumeSessionId;
    if (opts?.restoreSlotId) body.restore_slot_id = opts.restoreSlotId;
    if (opts?.extraArgs && opts.extraArgs.length > 0) body.extra_args = opts.extraArgs;
    if (opts?.globalPreamble) body.global_preamble = opts.globalPreamble;
    return this.fetch<CreatePaneResponse>(
      `/projects/${encodeURIComponent(projectId)}/panes`,
      { method: "POST", body: JSON.stringify(body) },
    );
  }

  listSessions(projectId: string) {
    return this.fetch<SessionsListResponse>(
      `/projects/${encodeURIComponent(projectId)}/sessions`,
    );
  }

  /**
   * Fetch a slice of a Claude session's JSONL transcript starting at
   * `offset` BYTES. The daemon streams raw JSONL (application/x-ndjson),
   * so this bypasses the JSON-typed `fetch<T>` and reads the tailing
   * metadata from response headers: X-Reck-Transcript-Offset is the
   * next byte offset to poll and X-Reck-Transcript-More flags a capped
   * chunk (keep fetching without a poll delay).
   *
   * Callers MUST advance using `nextOffset`, never `chunk.length` —
   * JS string length counts UTF-16 code units, not bytes.
   *
   * `timeoutMs` defaults to 60s, NOT the client's 5s JSON default: a
   * multi-MB transcript chunk over a station/Tailscale link routinely
   * needs more than 5s, and a too-tight budget aborts mid-download with
   * 'TimeoutError: signal timed out', stalling the tail on large chats.
   */
  async getTranscript(
    projectId: string,
    sessionId: string,
    offset = 0,
    timeoutMs = 60000,
  ): Promise<TranscriptChunk> {
    const headers: Record<string, string> = {};
    if (this.config.token) {
      headers["Authorization"] = "Bearer " + this.config.token;
    }
    const path =
      `/projects/${encodeURIComponent(projectId)}` +
      `/sessions/${encodeURIComponent(sessionId)}/transcript?offset=${offset}`;
    const res = await fetch(this.config.baseUrl + path, {
      headers,
      signal: AbortSignal.timeout(timeoutMs),
    });
    if (!res.ok) {
      throw new HttpError(res.status, res.statusText, await res.text());
    }
    const rawOffset = res.headers.get("X-Reck-Transcript-Offset");
    const nextOffset = rawOffset === null ? NaN : Number(rawOffset);
    if (!Number.isFinite(nextOffset)) {
      // A 2xx without the offset header is not our daemon talking —
      // same intercepted-response class the JSON path guards against.
      throw new HttpContentTypeError(
        res.status,
        res.headers.get("content-type"),
        await res.text(),
      );
    }
    return {
      chunk: await res.text(),
      nextOffset,
      hasMore: res.headers.get("X-Reck-Transcript-More") === "1",
    };
  }

  /**
   * The last window of a transcript, or (with `before`) the window that
   * ends at that byte offset. Lets a long conversation be shown from its
   * newest message without downloading everything above it first. A daemon
   * that predates backward reads answers with the top of the file and no
   * start header; that is reported as `start: 0`, so the caller simply
   * carries on forwards from `nextOffset`.
   */
  async getTranscriptWindow(
    projectId: string,
    sessionId: string,
    before?: number,
    timeoutMs = 60000,
  ): Promise<TranscriptWindow> {
    const headers: Record<string, string> = {};
    if (this.config.token) {
      headers["Authorization"] = "Bearer " + this.config.token;
    }
    const path =
      `/projects/${encodeURIComponent(projectId)}` +
      `/sessions/${encodeURIComponent(sessionId)}/transcript?` +
      (before === undefined ? "tail=1" : `before=${before}`);
    const res = await fetch(this.config.baseUrl + path, {
      headers,
      signal: AbortSignal.timeout(timeoutMs),
    });
    if (!res.ok) {
      throw new HttpError(res.status, res.statusText, await res.text());
    }
    const rawOffset = res.headers.get("X-Reck-Transcript-Offset");
    const nextOffset = rawOffset === null ? NaN : Number(rawOffset);
    if (!Number.isFinite(nextOffset)) {
      throw new HttpContentTypeError(
        res.status,
        res.headers.get("content-type"),
        await res.text(),
      );
    }
    const rawStart = res.headers.get("X-Reck-Transcript-Start");
    const start = rawStart === null ? 0 : Number(rawStart);
    return {
      chunk: await res.text(),
      start: Number.isFinite(start) && start > 0 ? start : 0,
      nextOffset,
      hasMore: res.headers.get("X-Reck-Transcript-More") === "1",
    };
  }

  /**
   * Fetch the daemon-computed list of panes to offer for restore.
   *
   * `kinds`, when provided, negotiates which pane kinds the client
   * handles. Omit for the legacy Claude-only shape (old daemons +
   * old renderers both agree on that). Scope-B renderers pass
   * `["claude", "shell"]` to opt into shell restore; unknown kinds
   * sent to an older daemon are silently ignored server-side.
   * (Scope B)
   */
  restoreCandidates(kinds?: PaneKind[]) {
    const qs =
      kinds && kinds.length > 0
        ? `?kinds=${encodeURIComponent(kinds.join(","))}`
        : "";
    return this.fetch<RestoreCandidatesResponse>(`/restore-candidates${qs}`);
  }

  dismissSessions(projectId: string, sessionIds: string[]) {
    const body: DismissSessionsRequest = { session_ids: sessionIds };
    return this.fetch<DismissSessionsResponse>(
      `/projects/${encodeURIComponent(projectId)}/sessions/dismiss`,
      { method: "POST", body: JSON.stringify(body) },
    );
  }

  deletePane(projectId: string, paneId: string) {
    return this.fetch<DeletePaneResponse>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}`,
      { method: "DELETE" },
    );
  }

  createProject(req: AddProjectRequest) {
    return this.fetch<AddProjectResponse>("/projects", {
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  /**
   * Wholesale replace the local-mode daemon's in-memory project map.
   * Hybrid mode rev 3.1, phase 8 + 9: the Satellite owns the station's
   * project catalog and pushes a per-pane local-cwd map down so the
   * local daemon can resolve project IDs to their sshfs-mounted folders
   * when spawning a Claude pane.
   *
   * Only valid against a `--mode=local` daemon — station returns 409.
   * Daemon enforces absolute path + permitted-prefix + no-traversal
   * + no-escaping-symlink cwd validation at receive time; caller should
   * expect `HttpError` with status 400 on malformed payloads and 401
   * when the per-spawn bearer has rotated (fetch a fresh token via the
   * local-token IPC and retry).
   */
  putProjects(entries: PutProjectsEntry[]) {
    const body: PutProjectsRequest = { projects: entries };
    return this.fetch<PutProjectsResponse>("/projects", {
      method: "PUT",
      body: JSON.stringify(body),
    });
  }

  deleteProject(projectId: string) {
    return this.fetch<DeletePaneResponse>(
      `/projects/${encodeURIComponent(projectId)}`,
      { method: "DELETE" },
    );
  }

  /**
   * URL for the pane WebSocket. The token is NEVER appended to the URL —
   * browsers leak query-string secrets through logs, devtools, referrers,
   * and crash reports. Call `wsSubprotocols(...)` to get the subprotocol
   * list to pass as the second arg of `new WebSocket(url, protocols)`.
   */
  wsUrl(projectId: string, paneId: string): string {
    const base = this.config.baseUrl.replace(/^http/, "ws");
    return `${base}/ws/${encodeURIComponent(projectId)}/${encodeURIComponent(paneId)}`;
  }

  /**
   * Which daemon-side speech providers have usable credentials right now.
   * Availability only — the daemon never returns a token.
   */
  dictationProviders() {
    return this.fetch<DictationProvidersResponse>("/dictation/providers");
  }

  /**
   * URL for the daemon dictation stream WebSocket. Like wsUrl, the token is
   * NEVER in the query string — pass `wsSubprotocols()` as the second arg of
   * `new WebSocket(url, protocols)` instead.
   */
  dictationStreamUrl(
    provider: string,
    sampleRate: number,
    language: string,
    endpointing?: { mode: "auto" | "manual"; silenceMs: number },
  ): string {
    const base = this.config.baseUrl.replace(/^http/, "ws");
    const q = new URLSearchParams({
      provider,
      sample_rate: String(Math.round(sampleRate)),
      language,
    });
    // Optional: omitted means "the daemon's provider defaults", which is what
    // an older satellite (or a caller that doesn't care) gets.
    if (endpointing) {
      q.set("endpoint_mode", endpointing.mode);
      q.set("silence_ms", String(Math.round(endpointing.silenceMs)));
    }
    return `${base}/dictation/stream?${q.toString()}`;
  }

  renameProject(projectId: string, displayName: string) {
    const body: RenameRequest = { display_name: displayName };
    return this.fetch<RenameRequest>(
      `/projects/${encodeURIComponent(projectId)}/rename`,
      { method: "POST", body: JSON.stringify(body) },
    );
  }

  renamePane(projectId: string, paneId: string, displayName: string) {
    const body: RenameRequest = { display_name: displayName };
    return this.fetch<RenameRequest>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/rename`,
      { method: "POST", body: JSON.stringify(body) },
    );
  }

  /** Opt a Claude pane in or out of idle hibernation. */
  setPaneKeepAwake(projectId: string, paneId: string, keepAwake: boolean) {
    const body: KeepAwakeRequest = { keep_awake: keepAwake };
    return this.fetch<KeepAwakeRequest>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/keep-awake`,
      { method: "POST", body: JSON.stringify(body) },
    );
  }

  /**
   * Take one artifact off a Claude pane's strip. `artifact` is its URL,
   * its slug, or the id at the end of its URL. The artifact itself stays.
   */
  removePaneArtifact(projectId: string, paneId: string, artifact: string) {
    const body: ArtifactRef = { artifact };
    return this.fetch<ArtifactsResponse>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/artifacts/remove`,
      { method: "POST", body: JSON.stringify(body) },
    );
  }

  /** How many artifacts a chat keeps on its strip, on this daemon. */
  getArtifactSettings(init?: RequestInit) {
    return this.fetch<ArtifactSettings>("/settings/artifacts", init);
  }

  /** Change the strip limits; a field left out keeps its value. Applies without a restart. */
  updateArtifactSettings(settings: ArtifactSettingsUpdate) {
    return this.fetch<ArtifactSettings>("/settings/artifacts", {
      method: "PUT",
      body: JSON.stringify(settings),
    });
  }

  /**
   * Answer a resumed chat's Continue offer (`Pane.continue_offered`): the
   * daemon types the continue prompt into the chat, waking it and waiting
   * for its agent first, so this can take several seconds. 409 when the
   * offer is gone (answered, or the user typed).
   */
  continuePane(projectId: string, paneId: string) {
    return this.fetch<ContinueResponse>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/continue`,
      { method: "POST", signal: AbortSignal.timeout(CONTINUE_TIMEOUT_MS) },
    );
  }

  /** Drop a resumed chat's Continue offer without sending anything. */
  dismissContinue(projectId: string, paneId: string) {
    return this.fetch<void>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/continue`,
      { method: "DELETE" },
    );
  }

  /** Start a sleeping Claude pane's process without sending it input. */
  wakePane(projectId: string, paneId: string) {
    return this.fetch<void>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/wake`,
      { method: "POST" },
    );
  }

  /** Put a Claude pane to sleep now; 409 when it is working or waiting on a prompt. */
  sleepPane(projectId: string, paneId: string) {
    return this.fetch<void>(
      `/projects/${encodeURIComponent(projectId)}/panes/${encodeURIComponent(paneId)}/sleep`,
      { method: "POST" },
    );
  }

  /** Whether this daemon hibernates idle Claude panes. */
  getHibernationSettings(init?: RequestInit) {
    return this.fetch<HibernationSettings>("/settings/hibernation", init);
  }

  /** Switch idle-pane hibernation on or off; applies without a restart. */
  setHibernationEnabled(enabled: boolean) {
    return this.updateHibernationSettings({ enabled });
  }

  /**
   * Change any of: on/off, the free-memory floor, the chat memory budget.
   * Absent fields keep their value; applies without a restart.
   */
  updateHibernationSettings(update: HibernationSettingsUpdate) {
    return this.fetch<HibernationSettings>("/settings/hibernation", {
      method: "PUT",
      body: JSON.stringify(update),
    });
  }

  /** Whether this daemon moves idle chats to the current pane-holder build. */
  getHolderUpgradeSettings(init?: RequestInit) {
    return this.fetch<HolderUpgradeSettings>("/settings/holder-upgrade", init);
  }

  /** Change the holder-upgrade switch or limits; absent fields keep their value. */
  updateHolderUpgradeSettings(update: HolderUpgradeSettingsUpdate) {
    return this.fetch<HolderUpgradeSettings>("/settings/holder-upgrade", {
      method: "PUT",
      body: JSON.stringify(update),
    });
  }

  archiveProject(projectId: string) {
    return this.fetch<ArchiveProjectResponse>(
      `/projects/${encodeURIComponent(projectId)}/archive`,
      { method: "POST" },
    );
  }

  unarchiveProject(projectId: string) {
    return this.fetch<ArchiveProjectResponse>(
      `/projects/${encodeURIComponent(projectId)}/unarchive`,
      { method: "POST" },
    );
  }

  /**
   * Upload a pasted image blob to a live pane's per-pane tmpdir
   * (phase 1). The daemon writes the bytes, generates a
   * server-side filename, and returns the absolute path on the station
   * host. The caller (paste handler in TerminalPane) types that path
   * into the PTY so the model can Read() it.
   *
   * Uses native fetch directly rather than the shared `fetch<T>`
   * wrapper for three reasons:
   *   1. Multipart bodies — fetch sets the Content-Type header (with
   *      the right boundary) automatically when body is FormData; the
   *      wrapper's hard-coded `application/json` would break that.
   *   2. Per-call timeout — images can be large on slow links; the
   *      5 s default is too tight. Callers can still pass their own
   *      AbortSignal via init.signal to tighten it.
   *   3. No content-type assertion — the handler returns JSON, but
   *      bailing out to the wrapper for this one small call adds
   *      surface without meaningful payoff.
   *
   * Throws HttpError on non-2xx so call sites can distinguish 404
   * (pane gone), 413 (too big), 415 (unsupported MIME) and show the
   * right toast.
   */
  async uploadFile(
    paneId: string,
    blob: Blob,
    mime: string,
    filename?: string,
    init?: RequestInit,
  ): Promise<PaneUploadResponse> {
    const form = new FormData();
    // Pass the original filename when we have one (drag-drop) so the
    // daemon can preserve the real extension for arbitrary file types.
    // The daemon never trusts the *name* (it generates a random basename)
    // — only the extension — so a hostile filename is harmless. Fall back
    // to a MIME-derived placeholder for image paste (no filename).
    const ext = mime.split("/")[1] ?? "bin";
    const file = new File([blob], filename ?? `paste.${ext}`, { type: mime });
    form.append("file", file);
    const headers: Record<string, string> = {
      ...((init?.headers as Record<string, string>) ?? {}),
    };
    if (this.config.token) {
      headers["Authorization"] = "Bearer " + this.config.token;
    }
    // Explicitly DO NOT set Content-Type — FormData requires the
    // runtime to compute the multipart boundary. Setting it ourselves
    // would produce a malformed header and the daemon's parser would
    // reject the request.
    const res = await fetch(
      this.config.baseUrl + `/panes/${encodeURIComponent(paneId)}/uploads`,
      {
        method: "POST",
        body: form,
        headers,
        signal: init?.signal,
      },
    );
    if (!res.ok) {
      throw new HttpError(res.status, res.statusText, await res.text());
    }
    return (await res.json()) as PaneUploadResponse;
  }

  /**
   * Image-paste path (phase 2 → phase 2). Sends
   * raw image bytes to `POST /panes/:id/clipboard-image`. The daemon
   * writes them to NSPasteboard.general directly (cgo + AppKit, see
   * `internal/macclipboard`) and then writes 0x16 (Ctrl+V) into the
   * pane PTY so Claude Code creates an [Image #N] chip.
   *
   * Returns `true` on success. On a 5xx response — daemon couldn't
   * reach the pasteboard, or the OS-level write failed — returns
   * `false` so the caller can fall back to `uploadFile`. Other non-2xx
   * responses (4xx for bad MIME / pane gone / oversize) throw
   * `HttpError` — they signal caller bugs that shouldn't be silently
   * degraded.
   *
   * Wire change from phase 2: the sidecar-era contract
   * returned 503 with `{"ok":false,"reason":"..."}`. The new in-daemon
   * NSPasteboard path returns plain 500 with a text body. Both are
   * treated as "fall back to /uploads" for back-compat with daemons
   * mid-migration, but only 500 is the live shape.
   *
   * Like `uploadFile` this uses native fetch directly: a raw image body
   * with a single Content-Type header doesn't fit the JSON wrapper.
   */
  async pasteImage(
    paneId: string,
    blob: Blob,
    mime: string,
    init?: RequestInit,
  ): Promise<boolean> {
    const headers: Record<string, string> = {
      "Content-Type": mime,
      ...((init?.headers as Record<string, string>) ?? {}),
    };
    if (this.config.token) {
      headers["Authorization"] = "Bearer " + this.config.token;
    }
    const res = await fetch(
      this.config.baseUrl + `/panes/${encodeURIComponent(paneId)}/clipboard-image`,
      {
        method: "POST",
        body: blob,
        headers,
        signal: init?.signal,
      },
    );
    if (res.status >= 500 && res.status < 600) {
      // Daemon-side pasteboard write failed (or, on a daemon mid-
      // migration, the legacy sidecar returned 503). Either way, the
      // caller's fallback path runs.
      try {
        const txt = await res.text();
        // eslint-disable-next-line no-console
        console.info("[paste-clipboard] daemon write failed — falling back to /uploads", {
          paneId,
          status: res.status,
          body: txt,
        });
      } catch {
        /* body read errors aren't actionable here */
      }
      return false;
    }
    if (!res.ok) {
      throw new HttpError(res.status, res.statusText, await res.text());
    }
    return true;
  }

  // --- Chats: every Claude and Codex conversation on this daemon. ---

  listChats(filter: { projectId?: string; states?: ChatState[]; awake?: boolean } = {}) {
    const q = new URLSearchParams();
    if (filter.projectId) q.set("project_id", filter.projectId);
    if (filter.states?.length) q.set("state", filter.states.join(","));
    if (filter.awake) q.set("awake", "1");
    const qs = q.toString();
    return this.fetch<ChatsListResponse>(qs ? `/chats?${qs}` : "/chats");
  }

  /** Searches chats; `projects` narrows it to those projects. */
  searchChats(query: string, opts: { limit?: number; projects?: string[]; timeoutMs?: number } = {}) {
    const q = new URLSearchParams({ q: query });
    if (opts.limit) q.set("limit", String(opts.limit));
    for (const p of opts.projects ?? []) q.append("project", p);
    return this.fetch<ChatSearchResponse>(`/chats/search?${q}`, this.within(opts));
  }

  readChat(chatId: string, messages?: number, opts: CallOptions = {}) {
    const q = new URLSearchParams({ chat: chatId });
    if (messages) q.set("messages", String(messages));
    return this.fetch<ChatReadResponse>(`/chats/read?${q}`, this.within(opts));
  }

  /** Request init carrying a per-call timeout, when one is asked for. */
  private within(opts: CallOptions): RequestInit {
    return opts.timeoutMs ? { signal: AbortSignal.timeout(opts.timeoutMs) } : {};
  }

  /** Reports with a sequence number above `after`. */
  chatReports(after: number) {
    return this.fetch<ChatReportsResponse>(`/chats/reports?after=${after}`);
  }

  /** A chat's stored summaries, newest first; `before` pages back. */
  getChatSummaries(chat: ChatRef, opts: { before?: string; limit?: number } = {}) {
    const q = new URLSearchParams(chatRefQuery(chat));
    if (opts.before) q.set("before", opts.before);
    if (opts.limit) q.set("limit", String(opts.limit));
    return this.fetch<ChatSummariesResponse>(`/chats/summaries?${q}`);
  }

  /** A chat's text messages and send_message calls between two RFC3339
   *  times (either may be left out), oldest first. */
  chatWindow(chat: ChatRef, range: { since?: string; until?: string } = {}) {
    const q = new URLSearchParams(chatRefQuery(chat));
    if (range.since) q.set("since", range.since);
    if (range.until) q.set("until", range.until);
    return this.fetch<ChatWindowResponse>(`/chats/window?${q}`);
  }

  /** Have a Claude chat write a summary now (409 while one is being written). */
  summarizeNow(chat: ChatRef) {
    const body: ChatSummarizeNowRequest =
      typeof chat === "string"
        ? { chat_id: chat }
        : chat.session
          ? { session_id: chat.session }
          : { pane_id: chat.pane ?? "" };
    return this.fetch<ChatSummarizeNowResponse>("/chats/summaries/now", {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  /** Type a message into a chat and submit it. */
  sendChat(chatId: string, text: string, opts: CallOptions & { orchestrator?: string; orchestratorMachine?: string } = {}) {
    const body: ChatSendRequest = { chat_id: chatId, text };
    if (opts.orchestrator) body.orchestrator = opts.orchestrator;
    if (opts.orchestratorMachine) body.orchestrator_machine = opts.orchestratorMachine;
    return this.fetch<ChatSendResponse>("/chats/send", {
      ...this.within(opts),
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  /** Answer a chat's open AskUserQuestion (never a permission prompt; the daemon refuses those). */
  answerQuestion(req: ChatAnswerRequest, opts: CallOptions = {}) {
    return this.fetch<ChatAnswerResponse>("/chats/question/answer", {
      ...this.within(opts),
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  /** Change an existing Claude chat's model and/or effort; an idle chat restarts in place. */
  setChatModel(req: ChatModelRequest, opts: CallOptions = {}) {
    return this.fetch<ChatModelResponse>("/chats/model", {
      ...this.within(opts),
      method: "POST",
      body: JSON.stringify(req),
    });
  }

  /** Start a new Claude chat in a project, optionally under a name (its title). */
  openChat(projectId: string, opts: CallOptions & { name?: string; start?: ChatStart } = {}) {
    const body: ChatOpenRequest = { project_id: projectId };
    if (opts.name) body.name = opts.name;
    if (opts.start) body.start = opts.start;
    return this.fetch<CreatePaneResponse>("/chats/open", {
      ...this.within(opts),
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  /** Bring a closed chat back as a pane. */
  resumeChat(chatId: string, opts: CallOptions = {}) {
    const body: ChatResumeRequest = { chat_id: chatId };
    return this.fetch<CreatePaneResponse>("/chats/resume", {
      ...this.within(opts),
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  // --- Orchestrator ---

  /** Start the orchestrator pane, or return the one already running. */
  openOrchestrator(body: OrchestratorOpenRequest = {}) {
    return this.fetch<OrchestratorOpenResponse>("/orchestrator/open", {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  /**
   * Close an orchestrator (every one when `id` is absent) and keep its
   * conversation; the next start resumes it.
   */
  restartOrchestrator(id?: string) {
    const body: OrchestratorTarget = id ? { orchestrator: id } : {};
    return this.fetch<unknown>("/orchestrator/restart", { method: "POST", body: JSON.stringify(body) });
  }

  /** Every orchestrator, the first one first. */
  listOrchestrators() {
    return this.fetch<OrchestratorList>("/orchestrator/list");
  }

  /** Add an orchestrator, with optional notes of its own; the daemon starts it. */
  createOrchestrator(name: string, notes?: string) {
    const body: OrchestratorCreateRequest = notes?.trim() ? { name, notes } : { name };
    return this.fetch<OrchestratorInfo>("/orchestrator/create", { method: "POST", body: JSON.stringify(body) });
  }

  renameOrchestrator(id: string, name: string) {
    const body: OrchestratorNameRequest = { name };
    return this.fetch<OrchestratorList>(`/orchestrator/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    });
  }

  /** Remove an orchestrator: its pane closes, its conversation stays on disk. */
  removeOrchestrator(id: string) {
    return this.fetch<OrchestratorList>(`/orchestrator/${encodeURIComponent(id)}`, { method: "DELETE" });
  }

  /** Stop an orchestrator and keep it, closed, until it is reopened. */
  closeOrchestrator(id: string) {
    return this.fetch<OrchestratorList>(`/orchestrator/${encodeURIComponent(id)}/close`, { method: "POST" });
  }

  /** Let a closed orchestrator start again; openOrchestrator starts it. */
  reopenOrchestrator(id: string) {
    return this.fetch<OrchestratorList>(`/orchestrator/${encodeURIComponent(id)}/reopen`, { method: "POST" });
  }

  /** Hide an orchestrator's tab; it keeps running (#283). */
  hideOrchestrator(id: string) {
    return this.fetch<OrchestratorList>(`/orchestrator/${encodeURIComponent(id)}/hide`, { method: "POST" });
  }

  /** Tell the daemon the user switched to orchestrator `id`'s tab. */
  setFrontOrchestrator(id: string) {
    return this.fetch<void>(`/orchestrator/${encodeURIComponent(id)}/front`, { method: "POST" });
  }

  showOrchestrator(id: string) {
    return this.fetch<OrchestratorList>(`/orchestrator/${encodeURIComponent(id)}/show`, { method: "POST" });
  }

  // --- Inboxes: the Inbox view (docs/concepts/inbox.md). ---

  listInboxes() {
    return this.fetch<InboxesResponse>("/inboxes");
  }

  /** An inbox's messages, newest first, with who has read each. */
  inboxMessages(inbox: string, limit = 50) {
    const q = new URLSearchParams({ inbox, limit: String(limit) });
    return this.fetch<InboxMessagesResponse>(`/inboxes/messages?${q}`);
  }

  async setInboxSubscription(inbox: string, chatId: string, subscribed: boolean): Promise<void> {
    const body: InboxSubscribeRequest = { inbox, chat_id: chatId };
    await this.fetchText(subscribed ? "/inboxes/subscribe" : "/inboxes/unsubscribe", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
  }

  async setInboxPermission(chatId: string, mode: InboxPermission): Promise<void> {
    const body: InboxPermissionRequest = { chat_id: chatId, mode };
    await this.fetchText("/inboxes/permission", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
  }

  /** How long a chat waits after a message before it is told: for one named inbox or one sender key. 0 is the default. */
  async setInboxWait(target: { inbox: string } | { sender: string }, seconds: number): Promise<void> {
    const body: InboxWaitRequest = { ...target, seconds };
    await this.fetchText("/inboxes/wait", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
  }

  /** What one orchestrator may do with the Reck tools. */
  getOrchestratorPermissions(id: string) {
    return this.fetch<OrchestratorPermissions>(`/orchestrator/${encodeURIComponent(id)}/permissions`);
  }

  /** Store one orchestrator's permissions; answers what was stored. */
  setOrchestratorPermissions(id: string, body: OrchestratorPermissions) {
    return this.fetch<OrchestratorPermissions>(`/orchestrator/${encodeURIComponent(id)}/permissions`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
  }

  getOrchestratorSettings() {
    return this.fetch<OrchestratorSettings>("/orchestrator/settings");
  }

  /** Store the orchestrator's launch settings; they apply at its next start. */
  setOrchestratorSettings(body: OrchestratorSettingsUpdate) {
    return this.fetch<OrchestratorSettings>("/orchestrator/settings", {
      method: "PUT",
      body: JSON.stringify(body),
    });
  }

  /** Close an orchestrator (the first when `id` is absent) and forget its conversation. */
  resetOrchestrator(id?: string) {
    const body: OrchestratorTarget = id ? { orchestrator: id } : {};
    return this.fetch<unknown>("/orchestrator/reset", { method: "POST", body: JSON.stringify(body) });
  }

  removeFromOrchestrateView(chatId: string, orchestrator?: string) {
    const body: OrchViewRemoveRequest = { chat_id: chatId };
    if (orchestrator) body.orchestrator = orchestrator;
    return this.fetch<unknown>("/orchestrator/view/remove", {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  /**
   * Tell the daemon which chats this app's side panel shows for an
   * orchestrator (the first when `orchestrator` is absent). 503 on a
   * daemon without reck.db.
   */
  putOrchestratorPanel(chatIds: string[], orchestrator?: string) {
    const body: OrchPanelRequest = { chat_ids: chatIds };
    if (orchestrator) body.orchestrator = orchestrator;
    return this.fetch<unknown>("/orchestrator/panel", { method: "PUT", body: JSON.stringify(body) });
  }

  /** An orchestrator's artifact strip, one query on the daemon's reck.db. */
  orchestratorArtifacts(orchestrator?: string) {
    const q = orchestrator ? `?orchestrator=${encodeURIComponent(orchestrator)}` : "";
    return this.fetch<OrchArtifactsResponse>(`/orchestrator/artifacts${q}`);
  }

  /** URL of the orchestrator channel. The token goes via `wsSubprotocols()`. */
  orchestratorWsUrl(): string {
    return `${this.config.baseUrl.replace(/^http/, "ws")}/ws/orchestrator`;
  }

  /**
   * Subprotocol list for authenticating WebSocket upgrades. Browsers
   * can't set Authorization headers on `new WebSocket(...)`, but they
   * can negotiate a subprotocol — so we ferry the bearer through
   * `Sec-WebSocket-Protocol` as `reck-bearer.<token>`. The daemon
   * validates the token and echoes the same subprotocol back in the 101
   * response, which `WebSocket.protocol` then reflects.
   *
   * Returns `[]` when no token is configured (the daemon may be running
   * in unauthenticated mode — e.g. local loopback with an empty
   * DAEMON_TOKEN). Passing `[]` as the second arg to `new WebSocket` is
   * equivalent to omitting it.
   */
  wsSubprotocols(): string[] {
    if (!this.config.token) return [];
    return [`${WS_BEARER_SUBPROTOCOL_PREFIX}${this.config.token}`];
  }
}

/**
 * Subprotocol prefix used for bearer-token WebSocket auth. The daemon's
 * `internal/http.WSBearerSubprotocol` constant must match. The '.' is
 * the delimiter; the bearer string follows verbatim.
 */
export const WS_BEARER_SUBPROTOCOL_PREFIX = "reck-bearer.";

/**
 * Names a chat for the summaries routes: its chat id, or (cheaper for the
 * app, which knows them) its session or pane id.
 */
export type ChatRef = string | { session?: string; pane?: string };

function chatRefQuery(chat: ChatRef): Record<string, string> {
  if (typeof chat === "string") return { chat };
  if (chat.session) return { session: chat.session };
  return { pane: chat.pane ?? "" };
}
