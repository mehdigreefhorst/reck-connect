import { describe, it, expect } from "vitest";
import type { Chat, Pane } from "@proto/proto";
import { PaneSleepStore } from "../layout/pane-sleep";
import { chatsToPanes } from "./pane-sleep-feed";

const chat = (over: Partial<Chat>): Chat => ({
  id: "c", machine: "station", project_id: "p", project_name: "P", name: "n", kind: "claude",
  state: "running", last_active_at: "", ...over,
});

describe("chatsToPanes", () => {
  it("turns each chat that has a pane into what the sleep store reads", () => {
    const panes = chatsToPanes([
      chat({ pane_id: "a", state: "asleep" }),
      chat({ pane_id: "b", keep_awake: true, report_back: true }),
      chat({ state: "closed" }),
    ]);
    const store = new PaneSleepStore();
    store.update("station", panes);
    expect(store.get("a")).toEqual({ hibernated: true, keepAwake: false, reportBack: false });
    expect(store.get("b")).toEqual({ hibernated: false, keepAwake: true, reportBack: true });
    expect(panes).toHaveLength(2);
  });

  it("appends extra panes, such as the orchestrator's own", () => {
    const orch = { id: "o", kind: "claude", state: "hibernated", stoplight: "gray" } as Pane;
    const store = new PaneSleepStore();
    store.update("station", chatsToPanes([chat({ pane_id: "a" })], [orch]));
    expect(store.get("o")?.hibernated).toBe(true);
    expect(store.get("a")?.hibernated).toBe(false);
  });

  it("counts the orchestrator's pane once when its chat is also listed", () => {
    const orch = { id: "o", kind: "claude", state: "running", stoplight: "gray" } as Pane;
    const panes = chatsToPanes(
      [chat({ pane_id: "a" }), chat({ pane_id: "o", project_id: "__reck_orchestrator__" })],
      [orch],
    );
    expect(panes.map((p) => p.id)).toEqual(["a", "o"]);
  });
});
