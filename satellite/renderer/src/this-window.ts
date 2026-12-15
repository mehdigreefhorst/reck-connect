// What this Reck window knows about itself and the others (#332). Main
// decides; without its bridge (a test, a lone page) this window is the only
// one there is.

export type WindowContent =
  | { kind: "none" }
  | { kind: "project"; id: string }
  | { kind: "orchestrator"; id: string };

export interface WindowSnapshot {
  content: WindowContent;
  /** Does the jobs only one window may do. */
  lead: boolean;
  /** How many Reck windows there are. */
  count: number;
  /** Orchestrators another window shows. */
  orchestratorsElsewhere: string[];
  /** Orchestrators that asked to show a chat while no window showed them. */
  marks: string[];
}

export interface ClaimAnswer {
  granted: WindowContent | null;
  /** The chat a marked orchestrator asked to show. */
  show: string | null;
}

/** This window's own view settings, kept over a restart. */
export type WindowView = Record<string, unknown>;

/** The part of `reckAPI.windows` this uses; see preload.ts. */
export interface WindowsBridge {
  state(): WindowSnapshot & { view?: WindowView | null };
  saveView(view: WindowView): void;
  claim(wanted: WindowContent[], jump: boolean): ClaimAnswer;
  routeShow(orchestratorId: string, chatId: string): boolean;
  open(content: WindowContent): Promise<"opened" | "moved" | "elsewhere" | "refused">;
  onChanged(cb: (s: WindowSnapshot) => void): void;
}

const ALONE: WindowSnapshot = {
  content: { kind: "none" },
  lead: true,
  count: 1,
  orchestratorsElsewhere: [],
  marks: [],
};

export class ThisWindow {
  private snapshot: WindowSnapshot;
  private ownView: WindowView;
  private readonly listeners: Array<() => void> = [];

  constructor(private readonly bridge: Partial<WindowsBridge> | undefined) {
    const start = bridge?.state?.();
    this.snapshot = start ?? ALONE;
    this.ownView = start?.view ?? {};
    bridge?.onChanged?.((s) => {
      this.snapshot = s;
      for (const l of this.listeners) l();
    });
  }

  get state(): WindowSnapshot {
    return this.snapshot;
  }

  /** A view setting of this window; undefined when it never had one. */
  view(key: string): unknown {
    return this.ownView[key];
  }

  setView(key: string, value: unknown): void {
    this.ownView = { ...this.ownView, [key]: value };
    this.bridge?.saveView?.(this.ownView);
  }

  onChange(cb: () => void): void {
    this.listeners.push(cb);
  }

  private claim(wanted: WindowContent[], jump: boolean): ClaimAnswer {
    return this.bridge?.claim?.(wanted, jump) ?? { granted: wanted[0] ?? null, show: null };
  }

  /** May this window show project `id`? If not, the window that does comes forward. */
  takeProject(id: string): boolean {
    return this.claim([{ kind: "project", id }], true).granted !== null;
  }

  /** The first of these projects no window shows, now this window's. */
  takeFirstProject(ids: readonly string[]): string | null {
    return idOf(this.claim(ids.map((id) => ({ kind: "project", id })), false).granted);
  }

  takeNothing(): void {
    this.claim([{ kind: "none" }], false);
  }

  claimOrchestrator(ids: readonly string[], jump: boolean): { id: string | null; show: string | null } {
    const res = this.claim(ids.map((id) => ({ kind: "orchestrator", id })), jump);
    return { id: idOf(res.granted), show: res.show };
  }

  /** May this window act on an orchestrator's "show this chat"? */
  mayShow(orchestratorId: string, chatId: string): boolean {
    return this.bridge?.routeShow?.(orchestratorId, chatId) ?? true;
  }

  async openInNewWindow(content: WindowContent): Promise<"opened" | "moved" | "elsewhere" | "refused"> {
    return (await this.bridge?.open?.(content)) ?? "refused";
  }
}

function idOf(content: WindowContent | null): string | null {
  return content === null || content.kind === "none" ? null : content.id;
}
