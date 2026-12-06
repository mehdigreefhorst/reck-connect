// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import type { ContextMenuAction, ContextMenuItem } from "../ui/context-menu";
import { OrchTabActions, type OrchTabActionsDeps } from "./tab-actions";
import { ORCH_TAB_ID, orchestratorTabId } from "./tree";
import type { ChatFate, CloseRow } from "./close-chats";

const OB = "o-0000000b";

function setup(over: Partial<OrchTabActionsDeps> = {}) {
  const api = {
    createOrchestrator: vi.fn(async (name: string, _notes?: string) => ({ id: "o-0000000c", name, first: false, stoplight: "gray" as const })),
    renameOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
    closeOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
    reopenOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
    hideOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
    showOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
  };
  const entries = {
    main: { id: "main", name: "Orchestrator", first: true },
    [OB]: { id: OB, name: "Research", first: false },
  } as Record<string, { id: string; name: string; first: boolean }>;
  const view = {
    entry: vi.fn((id: string) => (entries[id] ? { ...entries[id], closed: false, hidden: false, paneId: "p", stoplight: "gray" as const, placed: [], ownChatsOnly: false } : null)),
    closedOrchestrators: vi.fn(() => [{ id: "o-0000000d", name: "Old" }]),
    hiddenOrchestrators: vi.fn(() => [{ id: "main", name: "Orchestrator" }]),
    refreshList: vi.fn(async () => {}),
    chatsToSettle: vi.fn((): CloseRow[] => []),
    applyChatFates: vi.fn(async (): Promise<string[]> => []),
  };
  let shown: ContextMenuItem[] = [];
  const deps: OrchTabActionsDeps = {
    api: () => api,
    view,
    promptNew: vi.fn(async () => ({ name: "Ops", notes: "" })),
    now: () => new Date(2026, 11, 6, 16, 0),
    openSettings: vi.fn(async () => {}),
    showMenu: vi.fn((_x: number, _y: number, items: ContextMenuItem[]) => { shown = items; }),
    report: vi.fn(),
    askChatFates: vi.fn(async () => new Map<string, ChatFate>([["a", "close"]])),
    ...over,
  };
  const a = new OrchTabActions(deps);
  const pick = async (label: string) => {
    const item = shown.find((i): i is ContextMenuAction => "label" in i && i.label === label);
    if (!item) throw new Error(`no item ${label}: ${JSON.stringify(shown)}`);
    item.onSelect();
    await vi.waitFor(() => {});
    await new Promise((r) => setTimeout(r, 0));
  };
  return { a, api, view, deps, pick, shown: () => shown };
}

describe("OrchTabActions", () => {
  it("a tab's menu opens that orchestrator's settings", async () => {
    const s = setup();
    s.a.onContextMenu(orchestratorTabId(OB), 5, 6);
    expect(s.deps.showMenu).toHaveBeenCalledWith(5, 6, expect.any(Array));
    await s.pick("Settings…");
    expect(s.deps.openSettings).toHaveBeenCalledWith({ id: OB, name: "Research", first: false });
    expect(s.view.refreshList).toHaveBeenCalled();
  });

  it("New orchestrator… asks for a name, creates it and takes it in", async () => {
    const s = setup();
    s.a.onContextMenu(null, 0, 0);
    await s.pick("New orchestrator…");
    expect(s.deps.promptNew).toHaveBeenCalled();
    expect(s.api.createOrchestrator).toHaveBeenCalledWith("Ops", "");
    expect(s.view.refreshList).toHaveBeenCalled();
  });

  // #283: a work session is named after its day, and can bring notes.
  it("New orchestrator… offers today's session name and passes the notes", async () => {
    const s = setup({ promptNew: vi.fn(async () => ({ name: "Session 6 Dec", notes: "Today: #283" })) });
    s.a.onContextMenu(null, 0, 0);
    await s.pick("New orchestrator…");
    expect(s.deps.promptNew).toHaveBeenCalledWith(expect.objectContaining({ initial: "Session 6 Dec" }));
    expect(s.api.createOrchestrator).toHaveBeenCalledWith("Session 6 Dec", "Today: #283");
  });

  it("a cancelled name creates nothing", async () => {
    const s = setup({ promptNew: vi.fn(async () => null) });
    s.a.onContextMenu(ORCH_TAB_ID, 0, 0);
    await s.pick("New orchestrator…");
    expect(s.api.createOrchestrator).not.toHaveBeenCalled();
  });

  it("Close orchestrator closes (never deletes) and is off for the first", async () => {
    const s = setup();
    s.a.onContextMenu(ORCH_TAB_ID, 0, 0);
    const close = s.shown().find((i) => "label" in i && i.label === "Close orchestrator") as ContextMenuAction;
    expect(close.disabled).toBe(true);
    s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
    await s.pick("Close orchestrator");
    expect(s.api.closeOrchestrator).toHaveBeenCalledWith(OB);
    expect(s.view.refreshList).toHaveBeenCalled();
  });

  // #283: closing an orchestrator with chats asks what happens to them.
  describe("closing an orchestrator that has chats", () => {
    const row: CloseRow = { chatId: "a", host: "station", projectId: "web", projectName: "Web", paneId: "p_a", title: "a", sleeping: false };

    it("asks per chat, applies the choices, then closes it", async () => {
      const s = setup();
      s.view.chatsToSettle.mockReturnValue([row]);
      s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
      await s.pick("Close orchestrator");
      expect(s.deps.askChatFates).toHaveBeenCalledWith("Research", [row]);
      expect(s.view.applyChatFates).toHaveBeenCalledWith([row], new Map([["a", "close"]]));
      expect(s.api.closeOrchestrator).toHaveBeenCalledWith(OB);
    });

    it("cancelling closes nothing and touches no chat", async () => {
      const s = setup({ askChatFates: vi.fn(async () => null) });
      s.view.chatsToSettle.mockReturnValue([row]);
      s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
      await s.pick("Close orchestrator");
      expect(s.view.applyChatFates).not.toHaveBeenCalled();
      expect(s.api.closeOrchestrator).not.toHaveBeenCalled();
    });

    it("a chat that could not be changed is reported, and the orchestrator still closes", async () => {
      const s = setup();
      s.view.chatsToSettle.mockReturnValue([row]);
      s.view.applyChatFates.mockResolvedValue(["a: 409 working"]);
      s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
      await s.pick("Close orchestrator");
      expect(s.deps.report).toHaveBeenCalledWith(expect.stringContaining("a: 409 working"));
      expect(s.api.closeOrchestrator).toHaveBeenCalledWith(OB);
    });

    it("with no chats it closes at once, without asking", async () => {
      const s = setup();
      s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
      await s.pick("Close orchestrator");
      expect(s.deps.askChatFates).not.toHaveBeenCalled();
      expect(s.api.closeOrchestrator).toHaveBeenCalledWith(OB);
    });
  });

  // #283 round 2: hiding asks about its chats too, then hides it.
  describe("hiding an orchestrator", () => {
    const row: CloseRow = { chatId: "a", host: "station", projectId: "web", projectName: "Web", paneId: "p_a", title: "a", sleeping: false };

    it("asks per chat, applies the choices, then hides it (main too)", async () => {
      const s = setup();
      s.view.chatsToSettle.mockReturnValue([row]);
      s.a.onContextMenu(ORCH_TAB_ID, 0, 0);
      await s.pick("Hide orchestrator");
      expect(s.deps.askChatFates).toHaveBeenCalledWith("Orchestrator", [row]);
      expect(s.view.applyChatFates).toHaveBeenCalledWith([row], new Map([["a", "close"]]));
      expect(s.api.hideOrchestrator).toHaveBeenCalledWith("main");
    });

    it("cancelling hides nothing", async () => {
      const s = setup({ askChatFates: vi.fn(async () => null) });
      s.view.chatsToSettle.mockReturnValue([row]);
      s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
      await s.pick("Hide orchestrator");
      expect(s.api.hideOrchestrator).not.toHaveBeenCalled();
    });

    it("the daemon refusing the last visible one is reported", async () => {
      const s = setup();
      s.api.hideOrchestrator.mockRejectedValueOnce(new Error("400 at least one open orchestrator stays visible"));
      s.a.onContextMenu(orchestratorTabId(OB), 0, 0);
      await s.pick("Hide orchestrator");
      expect(s.deps.report).toHaveBeenCalledWith(expect.stringContaining("stays visible"));
    });

    it("the empty bar offers Show for a hidden one", async () => {
      const s = setup();
      s.a.onContextMenu(null, 0, 0);
      await s.pick("Show Orchestrator");
      expect(s.api.showOrchestrator).toHaveBeenCalledWith("main");
    });
  });

  it("the empty bar offers Open for each closed orchestrator, which reopens and starts it", async () => {
    const s = setup();
    s.a.onContextMenu(null, 0, 0);
    await s.pick("Open Old");
    expect(s.api.reopenOrchestrator).toHaveBeenCalledWith("o-0000000d");
    expect(s.view.refreshList).toHaveBeenCalled();
  });

  it("renames in place through the daemon, and reports a failure", async () => {
    const s = setup();
    await s.a.rename(orchestratorTabId(OB), "Ops");
    expect(s.api.renameOrchestrator).toHaveBeenCalledWith(OB, "Ops");
    expect(s.view.refreshList).toHaveBeenCalled();
    s.api.renameOrchestrator.mockRejectedValueOnce(new Error("400 bad name"));
    await s.a.rename(ORCH_TAB_ID, "Home");
    expect(s.deps.report).toHaveBeenCalledWith(expect.stringContaining("bad name"));
    expect(s.view.refreshList).toHaveBeenCalledTimes(2);
  });

  it("ignores a right-click or rename on a tab that is not an orchestrator's", async () => {
    const s = setup();
    s.a.onContextMenu("o_station|web|s:a", 0, 0);
    expect(s.deps.showMenu).not.toHaveBeenCalled();
    await s.a.rename("o_station|web|s:a", "x");
    expect(s.api.renameOrchestrator).not.toHaveBeenCalled();
  });
});
