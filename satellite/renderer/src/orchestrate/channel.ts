// The satellite's standing connection to the daemon the orchestrator
// runs on. The daemon pushes the Orchestrate view's state over it (what
// the orchestrator placed, what it wants shown) and asks this satellite
// to run operations against its local daemon; the satellite sends its
// local daemon's chat reports back.

import type {
  ChatReport,
  OrchBridgeRequest,
  OrchBridgeResponse,
  OrchHello,
  OrchReports,
  OrchViewMessage,
} from "@proto/proto";

const BACKOFF_START_MS = 1000;
const BACKOFF_MAX_MS = 30_000;
const OPEN = 1;

export interface OrchChannelOptions {
  url: () => string;
  /** WebSocket subprotocols carrying the bearer token. */
  protocols: () => string[];
  /** This satellite's local daemon's machine id; "" when it has none. */
  machine: () => string;
  /** `first` is true for the first view message of each connection. */
  onView: (v: OrchViewMessage, first: boolean) => void;
  onBridge: (req: OrchBridgeRequest) => Promise<OrchBridgeResponse>;
  WebSocketCtor?: typeof WebSocket;
}

export class OrchChannel {
  private ws: WebSocket | null = null;
  private running = false;
  private backoff = BACKOFF_START_MS;
  private retry: ReturnType<typeof setTimeout> | null = null;

  constructor(private readonly opts: OrchChannelOptions) {}

  start(): void {
    if (this.running) return;
    this.running = true;
    this.connect();
  }

  stop(): void {
    this.running = false;
    if (this.retry) clearTimeout(this.retry);
    this.retry = null;
    const ws = this.ws;
    this.ws = null;
    ws?.close();
  }

  isConnected(): boolean {
    return this.ws?.readyState === OPEN;
  }

  /**
   * Say hello again. The satellite may learn its local daemon's name only
   * after the channel is up (the daemon was still starting); until the
   * home daemon hears it, chats on this Mac count as not connected.
   */
  announce(): void {
    if (!this.isConnected()) return;
    const hello: OrchHello = { type: "hello", machine: this.opts.machine() };
    this.ws!.send(JSON.stringify(hello));
  }

  /** False when not connected: the caller keeps the reports for later. */
  sendReports(reports: ChatReport[]): boolean {
    if (!this.isConnected()) return false;
    if (reports.length === 0) return true;
    const msg: OrchReports = { type: "reports", reports };
    this.ws!.send(JSON.stringify(msg));
    return true;
  }

  private connect(): void {
    const Ctor = this.opts.WebSocketCtor ?? WebSocket;
    let ws: WebSocket;
    try {
      ws = new Ctor(this.opts.url(), this.opts.protocols());
    } catch (e) {
      console.warn("[orchestrate] channel could not connect", e);
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;
    let first = true;
    ws.onopen = () => {
      this.backoff = BACKOFF_START_MS;
      const hello: OrchHello = { type: "hello", machine: this.opts.machine() };
      ws.send(JSON.stringify(hello));
    };
    ws.onmessage = (e) => {
      let msg: { type?: string };
      try {
        msg = JSON.parse(String(e.data));
      } catch {
        return;
      }
      if (msg.type === "view") {
        this.opts.onView(msg as OrchViewMessage, first);
        first = false;
      } else if (msg.type === "bridge_request") {
        void this.answer(ws, msg as OrchBridgeRequest);
      }
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.scheduleReconnect();
    };
    ws.onerror = () => {
      // A close always follows; reconnecting is handled there.
    };
  }

  private async answer(ws: WebSocket, req: OrchBridgeRequest): Promise<void> {
    let res: OrchBridgeResponse;
    try {
      res = await this.opts.onBridge(req);
    } catch (e) {
      res = {
        type: "bridge_response",
        id: req.id,
        ok: false,
        error: e instanceof Error ? e.message : String(e),
      };
    }
    if (ws.readyState === OPEN) ws.send(JSON.stringify(res));
  }

  private scheduleReconnect(): void {
    if (!this.running || this.retry) return;
    const delay = this.backoff;
    this.backoff = Math.min(this.backoff * 2, BACKOFF_MAX_MS);
    this.retry = setTimeout(() => {
      this.retry = null;
      if (this.running) this.connect();
    }, delay);
  }
}
