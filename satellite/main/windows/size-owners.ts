// Which terminal sets a chat's size when several windows show it (#332).
// A chat has one size, so the terminal clicked last owns it and the others
// follow. Exactly one answers the program's queries, shown or not: a chat
// nobody looks at still needs an answer. Pure: ids only.

export interface GridSize {
  cols: number;
  rows: number;
}

export interface SizeRole {
  /** The other terminal whose size this one follows; null when it follows none. */
  owner: string | null;
  /** That size, once known. */
  size: GridSize | null;
  /** This terminal answers the program's queries (cursor, colours, …). */
  answers: boolean;
}

interface ChatSize {
  /** Attached terminals and whether each is on screen; first attached first. */
  terminals: Map<string, boolean>;
  /** Clicked last at the end. */
  clicked: string[];
  owner: string | null;
  size: GridSize | null;
}

const ALONE: SizeRole = { owner: null, size: null, answers: true };

export class SizeOwners {
  private readonly chats = new Map<string, ChatSize>();
  private readonly chatOfTerminal = new Map<string, string>();

  attach(terminal: string, chat: string, visible: boolean): void {
    const c = this.chats.get(chat) ?? { terminals: new Map(), clicked: [], owner: null, size: null };
    this.chats.set(chat, c);
    this.chatOfTerminal.set(terminal, chat);
    c.terminals.set(terminal, visible);
    this.settle(c);
  }

  setVisible(terminal: string, visible: boolean): void {
    const c = this.chatWith(terminal);
    if (!c) return;
    c.terminals.set(terminal, visible);
    this.settle(c);
  }

  click(terminal: string): void {
    const c = this.chatWith(terminal);
    if (!c || !c.terminals.get(terminal)) return;
    c.clicked = [...c.clicked.filter((t) => t !== terminal), terminal];
    this.give(c, terminal);
  }

  /** The owner fitted to this size; from any other terminal it means nothing. */
  report(terminal: string, size: GridSize): void {
    const c = this.chatWith(terminal);
    if (c && c.owner === terminal) c.size = size;
  }

  detach(terminal: string): void {
    const chat = this.chatOfTerminal.get(terminal);
    const c = this.chatWith(terminal);
    this.chatOfTerminal.delete(terminal);
    if (!c || chat === undefined) return;
    c.terminals.delete(terminal);
    c.clicked = c.clicked.filter((t) => t !== terminal);
    if (c.terminals.size === 0) this.chats.delete(chat);
    else this.settle(c);
  }

  /** A window closed or reloaded: every terminal whose id starts with `prefix` is gone. */
  dropWindow(prefix: string): string[] {
    const gone = [...this.chatOfTerminal].filter(([t]) => t.startsWith(prefix));
    for (const [t] of gone) this.detach(t);
    return [...new Set(gone.map(([, chat]) => chat))];
  }

  chatOf(terminal: string): string | null {
    return this.chatOfTerminal.get(terminal) ?? null;
  }

  terminalsOf(chat: string): string[] {
    return [...(this.chats.get(chat)?.terminals.keys() ?? [])];
  }

  roleOf(terminal: string): SizeRole {
    const c = this.chatWith(terminal);
    if (!c) return ALONE;
    const answerer = c.owner ?? [...c.terminals.keys()][0];
    const follows = c.owner !== null && c.owner !== terminal;
    return {
      owner: follows ? c.owner : null,
      size: follows ? c.size : null,
      answers: answerer === terminal,
    };
  }

  private chatWith(terminal: string): ChatSize | undefined {
    const chat = this.chatOfTerminal.get(terminal);
    return chat === undefined ? undefined : this.chats.get(chat);
  }

  private give(c: ChatSize, owner: string | null): void {
    if (c.owner === owner) return;
    c.owner = owner;
    // Not known until the new owner has fitted.
    c.size = null;
  }

  /** Keep the owner while it is on screen; else the one clicked last, else the first. */
  private settle(c: ChatSize): void {
    const shown = [...c.terminals].filter(([, visible]) => visible).map(([t]) => t);
    if (c.owner !== null && shown.includes(c.owner)) return;
    const last = [...c.clicked].reverse().find((t) => shown.includes(t));
    this.give(c, last ?? shown[0] ?? null);
  }
}
