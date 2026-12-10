// IPC for a chat live in several windows (#332): terminals attach, say what
// they do, and hear whose size to follow. Popouts take part too.

import { BrowserWindow, ipcMain, webContents, type WebContents } from "electron";
import { SizeOwners, type GridSize } from "./size-owners";

const MAX_CHAT_KEY = 400;
const MAX_GRID = 2000;

export interface RoleMessage {
  follows: string | null;
  size: GridSize | null;
  answers: boolean;
}

function isGridNumber(n: unknown): n is number {
  return typeof n === "number" && Number.isInteger(n) && n > 0 && n <= MAX_GRID;
}

export function registerSizeIpc(): void {
  const owners = new SizeOwners();
  const watched = new Set<number>();
  /** What each terminal was told last, so a repaint tells nobody anything. */
  const told = new Map<string, string>();

  const prefixOf = (wc: WebContents): string => `${wc.id}:`;
  const keyOf = (wc: WebContents, id: unknown): string | null =>
    typeof id === "number" && Number.isInteger(id) ? `${prefixOf(wc)}${id}` : null;
  const wcOf = (terminal: string): WebContents | undefined => webContents.fromId(Number(terminal.split(":")[0]));

  function messageFor(terminal: string): RoleMessage {
    const role = owners.roleOf(terminal);
    const wc = role.owner === null ? undefined : wcOf(role.owner);
    const name = wc ? BrowserWindow.fromWebContents(wc)?.getTitle() : undefined;
    return { follows: role.owner === null ? null : name || "another window", size: role.size, answers: role.answers };
  }

  function tell(chat: string): void {
    for (const terminal of owners.terminalsOf(chat)) {
      const msg = messageFor(terminal);
      const text = JSON.stringify(msg);
      if (told.get(terminal) === text) continue;
      told.set(terminal, text);
      const wc = wcOf(terminal);
      if (wc && !wc.isDestroyed()) wc.send("term:role", Number(terminal.split(":")[1]), msg);
    }
  }

  function dropAll(prefix: string): void {
    for (const t of told.keys()) if (t.startsWith(prefix)) told.delete(t);
    for (const chat of owners.dropWindow(prefix)) tell(chat);
  }

  /** A window that closes or loads again has none of its terminals any more. */
  function watch(wc: WebContents): void {
    if (watched.has(wc.id)) return;
    const { id } = wc;
    const prefix = prefixOf(wc);
    watched.add(id);
    wc.once("destroyed", () => {
      watched.delete(id);
      dropAll(prefix);
    });
    wc.on("did-start-navigation", (d) => {
      if (d.isMainFrame && !d.isSameDocument) dropAll(prefix);
    });
    wc.on("render-process-gone", () => dropAll(prefix));
  }

  ipcMain.on("term:attach", (e, id: unknown, chat: unknown, visible: unknown) => {
    const terminal = keyOf(e.sender, id);
    if (terminal === null || typeof chat !== "string" || chat === "" || chat.length > MAX_CHAT_KEY) {
      e.returnValue = { follows: null, size: null, answers: true } satisfies RoleMessage;
      return;
    }
    watch(e.sender);
    owners.attach(terminal, chat, visible === true);
    const msg = messageFor(terminal);
    told.set(terminal, JSON.stringify(msg));
    e.returnValue = msg;
    tell(chat);
  });

  const on = (channel: string, act: (terminal: string, args: unknown[]) => void): void => {
    ipcMain.on(channel, (e, id: unknown, ...args: unknown[]) => {
      const terminal = keyOf(e.sender, id);
      const chat = terminal === null ? null : owners.chatOf(terminal);
      if (terminal === null || chat === null) return;
      act(terminal, args);
      tell(chat);
    });
  };
  on("term:detach", (t) => {
    owners.detach(t);
    told.delete(t);
  });
  on("term:visible", (t, [visible]) => owners.setVisible(t, visible === true));
  on("term:click", (t) => owners.click(t));
  on("term:report", (t, [cols, rows]) => {
    if (isGridNumber(cols) && isGridNumber(rows)) owners.report(t, { cols, rows });
  });
}
