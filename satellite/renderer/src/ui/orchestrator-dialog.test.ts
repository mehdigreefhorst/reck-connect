// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import type { OrchestratorPermissions } from "@proto/proto";
import { HttpError } from "@client-core/api/client";
import { openOrchestratorDialog, type OrchestratorDialogDeps } from "./orchestrator-dialog";

function defaults(): OrchestratorPermissions {
  return {
    projects: { mode: "all", list: [] },
    actions: { read: true, send: true, open: true, close: true, place: true },
    reports: true,
    launch: { model: "", effort: "", remote_control: "inherit" },
    extra_instructions: "",
    inbox: false,
  };
}

function setup(over: Partial<OrchestratorDialogDeps> = {}, first = false) {
  const api = {
    getOrchestratorPermissions: vi.fn(async () => defaults()),
    setOrchestratorPermissions: vi.fn(async (_id: string, p: OrchestratorPermissions) => p),
    renameOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
    removeOrchestrator: vi.fn(async () => ({ orchestrators: [] })),
  };
  const deps: OrchestratorDialogDeps = {
    orchestrator: { id: first ? "main" : "o-0000000b", name: first ? "Orchestrator" : "Research", first },
    api,
    projectGroups: async () => [
      { machine: "station", label: "Station", projects: [{ id: "web", label: "Website" }, { id: "api", label: "API" }] },
      { machine: "mac", label: "This Mac", projects: [{ id: "notes", label: "notes" }] },
    ],
    confirmDelete: vi.fn(async () => true),
    onChanged: vi.fn(),
    ...over,
  };
  const done = openOrchestratorDialog(deps);
  return { api, deps, done };
}

const q = <T extends HTMLElement>(sel: string) => document.querySelector<T>(`.orch-dialog ${sel}`)!;
const loaded = () => vi.waitFor(() => expect(q<HTMLButtonElement>('[data-action="save"]').disabled).toBe(false));

describe("openOrchestratorDialog", () => {
  afterEach(() => document.querySelectorAll(".new-pane-dialog").forEach((e) => e.remove()));

  it("shows the name, the permissions as loaded, both machines' projects and the reserved inbox", async () => {
    setup();
    await loaded();
    expect(q<HTMLInputElement>('input[name="name"]').value).toBe("Research");
    expect(q<HTMLInputElement>('input[name="action-send"]').checked).toBe(true);
    expect(q<HTMLInputElement>('input[name="projects-mode"][value="all"]').checked).toBe(true);
    const projects = [...document.querySelectorAll<HTMLInputElement>('.orch-dialog input[name="project"]')].map((i) => i.value);
    expect(projects).toEqual(["station:web", "station:api", "mac:notes"]);
    const inbox = q<HTMLInputElement>('input[name="inbox"]');
    expect(inbox.disabled).toBe(true);
    expect(document.querySelector(".orch-dialog")!.textContent).toContain("available once the Reck inbox exists");
    expect(document.querySelector(".orch-dialog")!.textContent).toMatch(/next time this orchestrator starts/i);
  });

  it("saves what was changed: an action off, a project list, launch, instructions", async () => {
    const { api, deps, done } = setup();
    await loaded();
    q<HTMLInputElement>('input[name="action-send"]').click();
    q<HTMLInputElement>('input[name="projects-mode"][value="list"]').click();
    q<HTMLInputElement>('input[name="project"][value="mac:notes"]').click();
    q<HTMLInputElement>('input[name="reports"]').click();
    q<HTMLInputElement>('input[name="model"]').value = "opus";
    q<HTMLSelectElement>('select[name="effort"]').value = "high";
    q<HTMLSelectElement>('select[name="remote_control"]').value = "off";
    q<HTMLTextAreaElement>('textarea[name="extra_instructions"]').value = "Notes only.";
    q<HTMLButtonElement>('[data-action="save"]').click();
    await done;
    expect(api.setOrchestratorPermissions).toHaveBeenCalledWith("o-0000000b", {
      projects: { mode: "list", list: [{ machine: "mac", project_id: "notes" }] },
      actions: { read: true, send: false, open: true, close: true, place: true },
      reports: false,
      launch: { model: "opus", effort: "high", remote_control: "off" },
      extra_instructions: "Notes only.",
      inbox: false,
      panel: "",
    });
    expect(api.renameOrchestrator).not.toHaveBeenCalled();
    expect(deps.onChanged).toHaveBeenCalled();
    expect(document.querySelector(".orch-dialog")).toBeNull();
  });

  it("renames through the Name field, and refuses an empty name", async () => {
    const { api, done } = setup();
    await loaded();
    const name = q<HTMLInputElement>('input[name="name"]');
    name.value = "   ";
    q<HTMLButtonElement>('[data-action="save"]').click();
    await Promise.resolve();
    expect(api.setOrchestratorPermissions).not.toHaveBeenCalled();
    expect(q(".orch-dialog-status").textContent).toMatch(/name/i);
    name.value = "  Ops ";
    q<HTMLButtonElement>('[data-action="save"]').click();
    await done;
    expect(api.renameOrchestrator).toHaveBeenCalledWith("o-0000000b", "Ops");
  });

  it("keeps a project list that is all unchecked as allowing none", async () => {
    const { api, done } = setup();
    await loaded();
    q<HTMLInputElement>('input[name="projects-mode"][value="list"]').click();
    q<HTMLButtonElement>('[data-action="save"]').click();
    await done;
    expect(api.setOrchestratorPermissions.mock.calls[0][1].projects).toEqual({ mode: "list", list: [] });
  });

  it("keeps a listed project the daemons no longer report", async () => {
    const stored = defaults();
    stored.projects = { mode: "list", list: [{ machine: "station", project_id: "gone" }] };
    const { api, done } = setup({
      api: {
        getOrchestratorPermissions: vi.fn(async () => stored),
        setOrchestratorPermissions: vi.fn(async (_id: string, p: OrchestratorPermissions) => p),
        renameOrchestrator: vi.fn(),
        removeOrchestrator: vi.fn(),
      } as unknown as OrchestratorDialogDeps["api"],
    });
    await loaded();
    expect(q<HTMLInputElement>('input[name="project"][value="station:gone"]').checked).toBe(true);
    q<HTMLButtonElement>('[data-action="save"]').click();
    await done;
    void api;
  });

  it("closes without saving on Escape, the × and a click outside", async () => {
    for (const how of ["escape", "x", "outside"] as const) {
      const { api, done } = setup();
      await loaded();
      if (how === "escape") window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      if (how === "x") q<HTMLButtonElement>('[data-action="close"]').click();
      if (how === "outside") document.querySelector<HTMLElement>(".new-pane-dialog")!.click();
      await done;
      expect(api.setOrchestratorPermissions).not.toHaveBeenCalled();
      expect(document.querySelector(".orch-dialog")).toBeNull();
    }
  });

  it("shows a save error and stays open", async () => {
    const { api } = setup();
    api.setOrchestratorPermissions.mockRejectedValueOnce(new Error("400 effort is wrong"));
    await loaded();
    q<HTMLButtonElement>('[data-action="save"]').click();
    await vi.waitFor(() => expect(q(".orch-dialog-status").textContent).toContain("effort is wrong"));
    expect(document.querySelector(".orch-dialog")).not.toBeNull();
  });

  it("shows the daemon's own words for a refused save, such as instructions that are too long", async () => {
    const { api } = setup();
    api.setOrchestratorPermissions.mockRejectedValueOnce(
      new HttpError(400, "Bad Request", "invalid orchestrator permissions: the extra instructions are too long: 900 bytes over\n"),
    );
    await loaded();
    q<HTMLButtonElement>('[data-action="save"]').click();
    await vi.waitFor(() =>
      expect(q(".orch-dialog-status").textContent).toBe(
        "Not saved: invalid orchestrator permissions: the extra instructions are too long: 900 bytes over",
      ),
    );
  });

  it("saves the permissions before the name, so a refused save renames nothing", async () => {
    const { api } = setup();
    api.setOrchestratorPermissions.mockRejectedValueOnce(new Error("too long"));
    await loaded();
    q<HTMLInputElement>('input[name="name"]').value = "Ops";
    q<HTMLButtonElement>('[data-action="save"]').click();
    await vi.waitFor(() => expect(q(".orch-dialog-status").textContent).toContain("too long"));
    expect(api.renameOrchestrator).not.toHaveBeenCalled();
  });

  it("says plainly when the permissions were saved but the name was not", async () => {
    const { api, deps } = setup();
    api.renameOrchestrator.mockRejectedValueOnce(new Error("name taken"));
    await loaded();
    q<HTMLInputElement>('input[name="name"]').value = "Ops";
    q<HTMLButtonElement>('[data-action="save"]').click();
    await vi.waitFor(() =>
      expect(q(".orch-dialog-status").textContent).toBe("Permissions saved; the name was not: name taken"),
    );
    expect(api.setOrchestratorPermissions).toHaveBeenCalledTimes(1);
    expect(deps.onChanged).toHaveBeenCalled();
    expect(document.querySelector(".orch-dialog")).not.toBeNull();
    // Saving again only retries the name.
    q<HTMLButtonElement>('[data-action="save"]').click();
    await vi.waitFor(() => expect(api.renameOrchestrator).toHaveBeenCalledTimes(2));
  });

  describe("Delete orchestrator", () => {
    it("is not offered on the first orchestrator", async () => {
      setup({}, true);
      await loaded();
      expect(document.querySelector('.orch-dialog [data-action="delete"]')).toBeNull();
    });

    it("asks first; cancelling leaves it intact", async () => {
      const confirmDelete = vi.fn(async () => false);
      const { api } = setup({ confirmDelete });
      await loaded();
      const del = q<HTMLButtonElement>('[data-action="delete"]');
      expect(del.classList.contains("danger")).toBe(true);
      del.click();
      await vi.waitFor(() => expect(confirmDelete).toHaveBeenCalledWith("Research"));
      expect(api.removeOrchestrator).not.toHaveBeenCalled();
      expect(document.querySelector(".orch-dialog")).not.toBeNull();
    });

    it("deletes only after the confirm, then closes", async () => {
      const { api, deps, done } = setup();
      await loaded();
      q<HTMLButtonElement>('[data-action="delete"]').click();
      await done;
      expect(deps.confirmDelete).toHaveBeenCalled();
      expect(api.removeOrchestrator).toHaveBeenCalledWith("o-0000000b");
      expect(api.setOrchestratorPermissions).not.toHaveBeenCalled();
      expect(deps.onChanged).toHaveBeenCalled();
    });
  });
});
