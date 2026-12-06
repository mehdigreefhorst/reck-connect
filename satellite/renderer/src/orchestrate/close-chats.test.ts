import { describe, expect, it, vi } from "vitest";
import type { Chat } from "@proto/proto";
import { applyChatFates, chatsToSettle, type CloseRow } from "./close-chats";

function chat(id: string, over: Partial<Chat> = {}): Chat {
  return {
    id, machine: "station", project_id: "web", project_name: "Web Shop", name: id, kind: "claude",
    state: "running", awake: true, last_active_at: "2026-12-06T10:00:00Z", pane_id: "p_" + id, ...over,
  };
}

// #283: closing a session orchestrator asks what happens to its chats.
describe("chatsToSettle", () => {
  it("lists its placed chats that are running or asleep, on both machines", () => {
    const rows = chatsToSettle(["a", "b", "mac", "closed", "gone", "shell"], {
      station: [chat("a"), chat("b", { state: "asleep", awake: false }), chat("closed", { state: "closed", awake: false, pane_id: undefined }),
        chat("shell", { kind: "shell" }), chat("other")],
      local: [chat("mac", { machine: "local:ab" })],
    });
    expect(rows.map((r) => [r.chatId, r.host, r.sleeping])).toEqual([["a", "station", false], ["b", "station", true], ["mac", "local", false]]);
    expect(rows[0]).toMatchObject({ projectId: "web", paneId: "p_a", title: "a", projectName: "Web Shop" });
  });
  it("is empty when it placed nothing", () => {
    expect(chatsToSettle([], { station: [chat("a")], local: [] })).toEqual([]);
  });
});

describe("applyChatFates", () => {
  const rows: CloseRow[] = [
    { chatId: "a", host: "station", projectId: "web", paneId: "p_a", title: "a", projectName: "Web", sleeping: false },
    { chatId: "b", host: "local", projectId: "notes", paneId: "p_b", title: "b", projectName: "Notes", sleeping: false },
    { chatId: "c", host: "station", projectId: "web", paneId: "p_c", title: "c", projectName: "Web", sleeping: true },
    { chatId: "d", host: "station", projectId: "web", paneId: "p_d", title: "d", projectName: "Web", sleeping: false },
  ];
  it("closes, sleeps or leaves each chat on its own machine", async () => {
    const station = { deletePane: vi.fn(async () => ({})), sleepPane: vi.fn(async () => {}) };
    const local = { deletePane: vi.fn(async () => ({})), sleepPane: vi.fn(async () => {}) };
    const failed = await applyChatFates(rows, new Map([["a", "close"], ["b", "sleep"], ["c", "sleep"], ["d", "leave"]]), (h) => (h === "station" ? station : local));
    expect(failed).toEqual([]);
    expect(station.deletePane).toHaveBeenCalledWith("web", "p_a");
    expect(local.sleepPane).toHaveBeenCalledWith("notes", "p_b");
    expect(station.sleepPane).not.toHaveBeenCalled(); // c is asleep already, d is left
    expect(station.deletePane).toHaveBeenCalledTimes(1);
  });
  it("says which chats failed and goes on with the rest", async () => {
    const api = { deletePane: vi.fn(async () => ({})), sleepPane: vi.fn(async (_p: string, pane: string) => { if (pane === "p_a") throw new Error("409 working"); }) };
    const failed = await applyChatFates(rows, new Map([["a", "sleep"], ["d", "close"]]), () => api);
    expect(failed).toEqual(["a: 409 working"]);
    expect(api.deletePane).toHaveBeenCalledWith("web", "p_d");
  });
  it("a chat with no choice is left open", async () => {
    const api = { deletePane: vi.fn(), sleepPane: vi.fn() };
    await applyChatFates(rows, new Map(), () => api);
    expect(api.deletePane).not.toHaveBeenCalled();
    expect(api.sleepPane).not.toHaveBeenCalled();
  });
});
