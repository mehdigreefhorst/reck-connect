// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import type { OrchestratorPermissions } from "@proto/proto";
import { readPermissionsForm, renderPermissionsForm } from "./orchestrator-permissions-form";

const base: OrchestratorPermissions = {
  projects: { mode: "all", list: [] },
  actions: { read: true, send: true, open: true, close: true, place: true },
  reports: true,
  launch: { model: "", effort: "", remote_control: "inherit" },
  extra_instructions: "",
  inbox: false,
};

// #283: which chats the orchestrator's side panel shows.
describe("side panel setting", () => {
  it("shows the stored value and reads back a change", () => {
    const root = document.createElement("div");
    renderPermissionsForm(root, { ...base, panel: "own" }, []);
    const select = root.querySelector<HTMLSelectElement>('select[name="panel"]')!;
    expect(select.value).toBe("own");
    select.value = "all";
    expect(readPermissionsForm(root, base).panel).toBe("all");
  });

  it("a stored entry without the setting shows and keeps the default", () => {
    const root = document.createElement("div");
    renderPermissionsForm(root, base, []);
    expect(root.querySelector<HTMLSelectElement>('select[name="panel"]')!.value).toBe("");
    expect(readPermissionsForm(root, base).panel).toBe("");
  });
});
