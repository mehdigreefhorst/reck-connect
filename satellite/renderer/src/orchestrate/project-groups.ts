// The projects an orchestrator may be limited to: each daemon this app
// talks to, named the way permissions name machines ("station", or "mac"
// for this computer's own daemon).

import type { OrchestratorMachine, ProjectsListResponse } from "@proto/proto";
import type { HostRef } from "../host";
import type { ProjectGroup } from "../ui/orchestrator-permissions-form";

const MACHINE: Record<HostRef, { machine: OrchestratorMachine; label: string }> = {
  station: { machine: "station", label: "Station" },
  local: { machine: "mac", label: "This Mac" },
};

export interface ProjectLister {
  listProjects(): Promise<ProjectsListResponse>;
}

/** Every given host's projects, hidden ones left out; a host that fails says so. */
export async function loadProjectGroups(hosts: HostRef[], api: (h: HostRef) => ProjectLister): Promise<ProjectGroup[]> {
  return Promise.all(
    hosts.map(async (h): Promise<ProjectGroup> => {
      const { machine, label } = MACHINE[h];
      try {
        const { projects } = await api(h).listProjects();
        return {
          machine,
          label,
          projects: projects
            .filter((p) => !p.id.startsWith("__"))
            .map((p) => ({ id: p.id, label: (p.display_name || p.name) + (p.archived ? " (archived)" : "") })),
        };
      } catch {
        return { machine, label, projects: [], error: "Not connected: its projects cannot be listed right now." };
      }
    }),
  );
}
