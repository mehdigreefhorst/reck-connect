import { describe, expect, it } from "vitest";
import type { Project } from "@proto/proto";
import { loadProjectGroups } from "./project-groups";

const project = (id: string, over: Partial<Project> = {}): Project =>
  ({ id, name: id, cwd: "/", stoplight: "gray", pane_count: 0, ...over }) as Project;

describe("loadProjectGroups", () => {
  it("names the station and this Mac, hides internal projects and marks archived ones", async () => {
    const groups = await loadProjectGroups(["station", "local"], (h) => ({
      listProjects: async () => ({
        projects: h === "station"
          ? [project("web", { display_name: "Website" }), project("__reck_orchestrator__"), project("attic", { archived: true })]
          : [project("notes")],
      }),
    }));
    expect(groups).toEqual([
      { machine: "station", label: "Station", projects: [{ id: "web", label: "Website" }, { id: "attic", label: "attic (archived)" }] },
      { machine: "mac", label: "This Mac", projects: [{ id: "notes", label: "notes" }] },
    ]);
  });

  it("says when a daemon cannot be reached", async () => {
    const [g] = await loadProjectGroups(["local"], () => ({ listProjects: async () => { throw new Error("down"); } }));
    expect(g.machine).toBe("mac");
    expect(g.projects).toEqual([]);
    expect(g.error).toMatch(/not connected/i);
  });
});
