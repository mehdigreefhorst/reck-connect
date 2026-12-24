import { describe, it, expect } from "vitest";
import type { Chat } from "@proto/proto";
import { applyFrozenOrder, buildOrchTabs, type OrchTab } from "./view-model";

function chat(over: Partial<Chat> & { id: string }): Chat {
  return {
    machine: "station",
    project_id: "web",
    project_name: "Web Shop",
    name: "fix escape",
    kind: "claude",
    state: "running",
    awake: true,
    last_active_at: "2026-12-02T10:00:00Z",
    pane_id: "p_" + over.id,
    ...over,
  };
}
const none = new Set<string>();
const ids = (tabs: OrchTab[]) => tabs.map((t) => t.chatId);

describe("buildOrchTabs", () => {
  it("includes awake chats from both hosts and every placed chat", () => {
    const tabs = buildOrchTabs({
      chats: {
        station: [chat({ id: "s1" }), chat({ id: "s2", state: "asleep", awake: false })],
        local: [chat({ id: "l1", machine: "local:ab" }), chat({ id: "l2", machine: "local:ab", awake: false })],
      },
      placed: ["s2"],
      hidden: none,
    });
    expect(ids(tabs).sort()).toEqual(["l1", "s1", "s2"]);
    const s2 = tabs.find((t) => t.chatId === "s2")!;
    expect(s2).toMatchObject({ sleeping: true, placed: true, host: "station", paneId: "p_s2" });
    expect(tabs.find((t) => t.chatId === "l1")).toMatchObject({ host: "local", sleeping: false, placed: false });
  });

  it("lists a chat that is awake and placed once", () => {
    const tabs = buildOrchTabs({ chats: { station: [chat({ id: "s1" })], local: [] }, placed: ["s1", "s1"], hidden: none });
    expect(ids(tabs)).toEqual(["s1"]);
    expect(tabs[0].placed).toBe(true);
  });

  it("excludes shell chats, closed chats, chats without a pane and the orchestrator's own project", () => {
    const tabs = buildOrchTabs({
      chats: {
        station: [
          chat({ id: "shell", kind: "shell" }),
          chat({ id: "closed", state: "closed", awake: false, pane_id: undefined }),
          chat({ id: "nopane", pane_id: undefined }),
          chat({ id: "orch", project_id: "__reck_orchestrator__" }),
          chat({ id: "ok" }),
        ],
        local: [],
      },
      placed: ["closed", "gone-entirely"],
      hidden: none,
    });
    expect(ids(tabs)).toEqual(["ok"]);
  });

  it("leaves out a chat the user closed here, however active it is (#343)", () => {
    const input = { chats: { station: [chat({ id: "s1", last_active_at: "2099-01-01T00:00:00Z" }), chat({ id: "s2" })], local: [] }, placed: ["s1"] };
    expect(ids(buildOrchTabs({ ...input, hidden: new Set(["s1"]) }))).toEqual(["s2"]);
  });

  // #343: a chat another orchestrator placed is that one's, not every awake chat's.
  it("leaves out an awake chat another orchestrator placed, unless placed here too", () => {
    const chats = { station: [chat({ id: "theirs" }), chat({ id: "both" }), chat({ id: "free" })], local: [] };
    const elsewhere = new Set(["theirs", "both"]);
    expect(ids(buildOrchTabs({ chats, placed: ["both"], hidden: none, placedElsewhere: elsewhere })).sort()).toEqual(["both", "free"]);
    expect(ids(buildOrchTabs({ chats, placed: ["both"], hidden: none, placedElsewhere: elsewhere, ownChatsOnly: true }))).toEqual(["both"]);
  });

  // #283: a work-session orchestrator sees only the chats it opened,
  // resumed, placed, showed or sent into.
  describe("ownChatsOnly", () => {
    const chats = {
      station: [chat({ id: "mine" }), chat({ id: "others" }), chat({ id: "mine-asleep", state: "asleep", awake: false })],
      local: [chat({ id: "mac-mine", machine: "local:ab" })],
    };
    it("leaves out awake chats it did not place, on both machines", () => {
      const tabs = buildOrchTabs({ chats, placed: ["mine", "mine-asleep", "mac-mine"], hidden: none, ownChatsOnly: true });
      expect(ids(tabs).sort()).toEqual(["mac-mine", "mine", "mine-asleep"]);
    });
    it("is empty when it placed nothing", () => {
      expect(buildOrchTabs({ chats, placed: [], hidden: none, ownChatsOnly: true })).toEqual([]);
    });
    it("still hides a chat the user closed here until it is active again", () => {
      const at = Date.parse("2026-12-02T10:00:00Z");
      const tabs = buildOrchTabs({ chats, placed: ["mine"], hidden: new Set(["mine"]), ownChatsOnly: true });
      expect(tabs).toEqual([]);
    });
    it("off (or left out) shows every awake chat as before", () => {
      const off = buildOrchTabs({ chats, placed: ["mine-asleep"], hidden: none, ownChatsOnly: false });
      const left = buildOrchTabs({ chats, placed: ["mine-asleep"], hidden: none });
      expect(ids(off).sort()).toEqual(["mac-mine", "mine", "mine-asleep", "others"]);
      expect(ids(left)).toEqual(ids(off));
    });
  });

  it("orders by last activity, newest first", () => {
    const tabs = buildOrchTabs({
      chats: {
        station: [chat({ id: "old", last_active_at: "2026-12-02T08:00:00Z" }), chat({ id: "new", last_active_at: "2026-12-02T11:00:00Z" })],
        local: [chat({ id: "mid", last_active_at: "2026-12-02T09:30:00Z" })],
      },
      placed: [],
      hidden: none,
    });
    expect(ids(tabs)).toEqual(["new", "mid", "old"]);
  });

  it("tags each tab with the project's initials, as the mini rail does", () => {
    const tabs = buildOrchTabs({
      chats: { station: [chat({ id: "a" }), chat({ id: "b", project_id: "nexa", project_name: "nexa" })], local: [] },
      placed: [],
      hidden: none,
      projectName: (_h, id) => (id === "nexa" ? "Nexa Service Desk" : undefined),
    });
    expect(tabs.find((t) => t.chatId === "a")).toMatchObject({ projectTag: "ws", projectId: "web", projectName: "Web Shop" });
    expect(tabs.find((t) => t.chatId === "b")).toMatchObject({ projectTag: "ns", projectName: "Nexa Service Desk" });
  });

  it("falls back to the kind's default title for an unnamed chat", () => {
    const tabs = buildOrchTabs({ chats: { station: [chat({ id: "a", name: "" }), chat({ id: "b", name: "", kind: "codex" })], local: [] }, placed: [], hidden: none });
    expect(tabs.map((t) => t.title).sort()).toEqual(["Claude", "Codex"]);
  });
});

describe("applyFrozenOrder", () => {
  const t = (id: string) => ({ chatId: id }) as OrchTab;
  it("not frozen: returns the new order unchanged", () => {
    const next = [t("c"), t("a"), t("b")];
    expect(applyFrozenOrder(next, ["a", "b", "c"], false)).toBe(next);
  });
  it("frozen: keeps the previous order, appends newcomers, drops leavers", () => {
    const out = applyFrozenOrder([t("new"), t("c"), t("a")], ["a", "b", "c"], true);
    expect(ids(out)).toEqual(["a", "c", "new"]);
  });
});
