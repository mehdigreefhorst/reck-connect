// Which Reck window shows what (#332). Main holds the only copy, so two
// windows can never both take the same project or orchestrator. Pure: no
// Electron, window ids only.

export type WindowContent =
  | { kind: "none" }
  | { kind: "project"; id: string }
  | { kind: "orchestrator"; id: string };

export type ClaimResult = { granted: true } | { granted: false; owner: string | null };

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

  /** Hand what `from` shows to `to`, leaving `from` with nothing. */
  move(from: string, to: string): void {
    const content = this.contentOf(from);
    this.windows.set(from, NOTHING);
    this.windows.set(to, content);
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

  /** What a new window opens on; null when every project is open already. */
  firstFreeProject(projectIds: readonly string[]): string | null {
    return projectIds.find((id) => this.ownerOf({ kind: "project", id }) === null) ?? null;
  }
}
