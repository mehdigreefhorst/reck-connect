// Which Reck window shows what (#332). Main holds the only copy, so two
// windows can never both take the same project or orchestrator. Pure: no
// Electron, window ids only.

export type WindowContent =
  | { kind: "none" }
  | { kind: "project"; id: string }
  | { kind: "orchestrator"; id: string };

export type ClaimResult = { granted: true } | { granted: false; owner: string | null };

export interface FirstClaim {
  granted: WindowContent | null;
  /** The window to bring forward when nothing was free. */
  owner: string | null;
  /** The chat a marked orchestrator asked to show. */
  show: string | null;
}

export interface WindowSnapshot {
  content: WindowContent;
  lead: boolean;
  count: number;
  orchestratorsElsewhere: string[];
  marks: string[];
}

export const NOTHING: WindowContent = { kind: "none" };

const MAX_ID_LENGTH = 200;

/** Content from a renderer or the settings file; null when it is not valid. */
export function checkContent(raw: unknown): WindowContent | null {
  if (typeof raw !== "object" || raw === null) return null;
  const { kind, id } = raw as { kind?: unknown; id?: unknown };
  if (kind === "none") return NOTHING;
  if (kind !== "project" && kind !== "orchestrator") return null;
  if (typeof id !== "string" || id === "" || id.length > MAX_ID_LENGTH) return null;
  return { kind, id };
}

export function sameContent(a: WindowContent, b: WindowContent): boolean {
  if (a.kind === "none" || b.kind === "none") return a.kind === b.kind;
  return a.kind === b.kind && a.id === b.id;
}

export class WindowRegistry {
  /** Oldest window first: a Map keeps insertion order. */
  private readonly windows = new Map<string, WindowContent>();
  /** Last used at the end. */
  private used: string[] = [];
  /** Orchestrators that asked to show a chat while no window showed them. */
  private readonly marks = new Map<string, string>();

  add(id: string, content: WindowContent = NOTHING): void {
    this.windows.set(id, content);
    this.touch(id);
  }

  remove(id: string): void {
    this.windows.delete(id);
    this.used = this.used.filter((u) => u !== id);
  }

  /** Give `id` this content, unless another window shows it. */
  claim(id: string, content: WindowContent): ClaimResult {
    if (!this.windows.has(id)) return { granted: false, owner: null };
    const owner = this.ownerOf(content);
    if (owner !== null && owner !== id) return { granted: false, owner };
    this.windows.set(id, content);
    return { granted: true };
  }

  /** The window shows nothing any more: another may take what it had. */
  release(id: string): void {
    if (this.windows.has(id)) this.windows.set(id, NOTHING);
  }

  contentOf(id: string): WindowContent {
    return this.windows.get(id) ?? NOTHING;
  }

  ownerOf(content: WindowContent): string | null {
    if (content.kind === "none") return null;
    for (const [id, c] of this.windows) if (sameContent(c, content)) return id;
    return null;
  }

  ids(): string[] {
    return [...this.windows.keys()];
  }

  /** The one window that does the jobs only one may do. */
  lead(): string | null {
    return this.ids()[0] ?? null;
  }

  touch(id: string): void {
    if (!this.windows.has(id)) return;
    this.used = [...this.used.filter((u) => u !== id), id];
  }

  lastUsed(): string | null {
    return this.used.at(-1) ?? null;
  }

  /**
   * Give `id` the first free content of `wanted`. When all of it is taken
   * the window keeps what it had, and `owner` is the window to jump to.
   */
  claimFirst(id: string, wanted: readonly WindowContent[]): FirstClaim {
    for (const content of wanted) {
      if (!this.claim(id, content).granted) continue;
      return { granted: content, owner: null, show: this.takeMark(content) };
    }
    const owners = wanted.map((c) => this.ownerOf(c));
    const owner = [...this.used].reverse().find((u) => owners.includes(u)) ?? null;
    return { granted: null, owner, show: null };
  }

  /**
   * May window `id` act on an orchestrator's "show this chat"? The window
   * on that orchestrator may; so may the only window there is. With
   * several windows and none on it, the orchestrator gets a mark instead.
   */
  routeShow(id: string, orchestratorId: string, chatId: string): boolean {
    if (!this.windows.has(id)) return false;
    const owner = this.ownerOf({ kind: "orchestrator", id: orchestratorId });
    if (owner === id || (owner === null && this.windows.size === 1)) return true;
    if (owner === null) this.marks.set(orchestratorId, chatId);
    return false;
  }

  private takeMark(content: WindowContent): string | null {
    if (content.kind !== "orchestrator") return null;
    const chatId = this.marks.get(content.id) ?? null;
    this.marks.delete(content.id);
    return chatId;
  }

  /** What a window needs to know about itself and the others. */
  snapshot(id: string): WindowSnapshot {
    const others = [...this.windows].filter(([w]) => w !== id).map(([, c]) => c);
    return {
      content: this.contentOf(id),
      lead: this.lead() === id,
      count: this.windows.size,
      orchestratorsElsewhere: others.flatMap((c) => (c.kind === "orchestrator" ? [c.id] : [])),
      marks: [...this.marks.keys()],
    };
  }

  maySaveLayout(id: string, projectId: string): boolean {
    return this.windows.has(id) && this.ownerOf({ kind: "project", id: projectId }) === id;
  }
}
