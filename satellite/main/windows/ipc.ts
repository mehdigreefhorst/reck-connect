// IPC for several Reck windows (#332). The calls that decide something are
// synchronous: a window knows at once whether it may show a project, so a
// newer click can never be overtaken by the answer to an older one.

import { ipcMain, type WebContents } from "electron";
import { checkView, type WindowView } from "./window-state";
import { checkContent, type WindowContent, type WindowRegistry } from "./registry";

export interface WindowIpcDeps {
  registry: WindowRegistry;
  /** The Reck window behind a sender; null for popouts and file viewers. */
  idOf: (sender: WebContents) => string | null;
  focus: (id: string) => void;
  /** Open a window on `content`, or with no content on its own choice. */
  open: (content?: WindowContent) => string;
  /** Something about the windows changed: tell them all. */
  changed: () => void;
  viewOf: (id: string) => WindowView;
  setView: (id: string, view: WindowView) => void;
  readLayouts: () => unknown;
  writeLayouts: (layouts: Record<string, unknown>) => void;
}

export type OpenResult = "opened" | "moved" | "elsewhere" | "refused";

const MAX_CLAIMS = 500;

function checkContents(raw: unknown): WindowContent[] {
  if (!Array.isArray(raw)) return [];
  return raw.slice(0, MAX_CLAIMS).flatMap((c) => checkContent(c) ?? []);
}

export function registerWindowIpc(d: WindowIpcDeps): void {
  ipcMain.on("windows:state", (e) => {
    const id = d.idOf(e.sender) ?? "";
    e.returnValue = { ...d.registry.snapshot(id), view: d.viewOf(id) };
  });

  ipcMain.on("windows:view", (e, raw: unknown) => {
    const id = d.idOf(e.sender);
    const view = checkView(raw);
    if (id !== null && view !== null) d.setView(id, view);
  });

  ipcMain.on("windows:claim", (e, wanted: unknown, jump: unknown) => {
    const id = d.idOf(e.sender);
    if (id === null) {
      e.returnValue = { granted: null, show: null };
      return;
    }
    const res = d.registry.claimFirst(id, checkContents(wanted));
    e.returnValue = { granted: res.granted, show: res.show };
    if (res.granted) d.changed();
    else if (jump === true && res.owner) d.focus(res.owner);
  });

  ipcMain.on("windows:route-show", (e, orchestratorId: unknown, chatId: unknown) => {
    const id = d.idOf(e.sender);
    const ok = id !== null && typeof orchestratorId === "string" && typeof chatId === "string";
    e.returnValue = ok ? d.registry.routeShow(id, orchestratorId, chatId) : false;
    if (ok) d.changed();
  });

  ipcMain.handle("windows:open", (e, raw: unknown): OpenResult => {
    const id = d.idOf(e.sender);
    const content = checkContent(raw);
    if (id === null || content === null) return "refused";
    const owner = d.registry.ownerOf(content);
    if (owner !== null && owner !== id) {
      d.focus(owner);
      return "elsewhere";
    }
    if (owner === id) d.registry.release(id);
    d.open(content);
    return owner === id ? "moved" : "opened";
  });

  ipcMain.handle("layout:save", (e, projectId: unknown, tree: unknown): boolean => {
    const id = d.idOf(e.sender);
    if (id === null || typeof projectId !== "string" || typeof tree !== "object") return false;
    if (!d.registry.maySaveLayout(id, projectId)) {
      console.warn(`[windows] refused a layout from a window that does not show ${JSON.stringify(projectId)}`);
      return false;
    }
    const all = d.readLayouts();
    const layouts = typeof all === "object" && all !== null ? (all as Record<string, unknown>) : {};
    d.writeLayouts({ ...layouts, [projectId]: tree });
    return true;
  });
}
