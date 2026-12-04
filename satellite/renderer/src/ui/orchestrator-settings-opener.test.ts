// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";

// The hosts whose projects the pop-up offers come from one place, the
// enabled hosts, whichever caller opens it (tab menu or Settings).
vi.mock("../daemon/connection-for-host", () => ({ enabledHosts: () => ["station", "local"] }));
vi.mock("../api-for-host", () => ({
  apiForHost: (h: string) => ({
    listProjects: async () => ({ projects: [{ id: h === "station" ? "web" : "notes", name: h }] }),
  }),
}));

import { orchestratorSettingsOpener } from "./orchestrator-dialog";

describe("orchestratorSettingsOpener", () => {
  afterEach(() => document.querySelectorAll(".new-pane-dialog").forEach((e) => e.remove()));

  it("offers the projects of every enabled host, without the caller naming them", async () => {
    const api = {
      getOrchestratorPermissions: vi.fn(async () => ({
        projects: { mode: "all" as const, list: [] },
        actions: { read: true, send: true, open: true, close: true, place: true },
        reports: true,
        launch: { model: "", effort: "", remote_control: "inherit" as const },
        extra_instructions: "",
        inbox: false,
      })),
      setOrchestratorPermissions: vi.fn(),
      renameOrchestrator: vi.fn(),
      removeOrchestrator: vi.fn(),
    };
    void orchestratorSettingsOpener({ api: () => api })({ id: "main", name: "Orchestrator", first: true });
    await vi.waitFor(() => {
      const values = [...document.querySelectorAll<HTMLInputElement>('.orch-dialog input[name="project"]')].map((i) => i.value);
      expect(values).toEqual(["station:web", "mac:notes"]);
    });
  });
});
