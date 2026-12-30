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

describe("allowed projects on several stations", () => {
  const withList = (list: OrchestratorPermissions["projects"]["list"]): OrchestratorPermissions => ({ ...base, projects: { mode: "list", list } });
  const home = { machine: "station" as const, label: "Station", projects: [{ id: "web", label: "Web" }] };

  it("reads an extra station's project back as that station's, not the home station's", () => {
    const root = document.createElement("div");
    const p = withList([{ machine: "station:radxa", project_id: "web" }]);
    renderPermissionsForm(root, p, [home, { machine: "station:radxa", label: "radxa", projects: [{ id: "web", label: "Web" }] }]);
    expect(readPermissionsForm(root, p).projects.list).toEqual([{ machine: "station:radxa", project_id: "web" }]);
  });

  it("keeps an allowed project of a station the app does not list", () => {
    const root = document.createElement("div");
    const p = withList([{ machine: "station:radxa", project_id: "wild" }]);
    renderPermissionsForm(root, p, [home]);
    expect(root.textContent).toContain("Station radxa");
    expect(readPermissionsForm(root, p).projects.list).toEqual(p.projects.list);
  });
});
