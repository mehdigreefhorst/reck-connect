// The list of orchestrators, in Settings → Orchestrator: add one, rename
// it, remove it. Every orchestrator shares the prompt, notes, flags and
// limits set above it in the section; each has its own name, conversation
// and view. The first one is always there.

import type { OrchestratorInfo, OrchestratorList } from "@proto/proto";

export interface OrchestratorListApi {
  listOrchestrators(): Promise<OrchestratorList>;
  createOrchestrator(name: string): Promise<OrchestratorInfo>;
  renameOrchestrator(id: string, name: string): Promise<OrchestratorList>;
  removeOrchestrator(id: string): Promise<OrchestratorList>;
}

export interface OrchestratorListDeps {
  api: OrchestratorListApi;
  /** Asks before an orchestrator is removed. */
  confirm: (name: string) => Promise<boolean>;
}

/** Same limit as the daemon's. */
const MAX_NAME_CHARS = 40;

const TEMPLATE = `
  <h4 class="orch-list-title">Orchestrators</h4>
  <p class="orch-settings-hint">
    Each orchestrator has its own conversation and its own chats in the Orchestrate view, and gets the reports of the chats it started. All of them share the prompt, notes and launch settings above.
  </p>
  <ul class="orch-list"></ul>
  <div class="actions orch-settings-actions">
    <input id="s-orch-new-name" class="form-input" maxlength="${MAX_NAME_CHARS}" placeholder="Name, for example Research" autocomplete="off" />
    <button id="s-orch-add" class="secondary" type="button">Add orchestrator</button>
  </div>
  <p class="orch-settings-hint orch-list-status"></p>
`;

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/**
 * Render the list into `root` (hidden until the daemon answers; a daemon
 * without the list keeps it hidden).
 */
export function mountOrchestratorList(root: HTMLElement, deps: OrchestratorListDeps): void {
  root.hidden = true;
  root.innerHTML = TEMPLATE;
  const list = root.querySelector(".orch-list") as HTMLElement;
  const newName = root.querySelector("#s-orch-new-name") as HTMLInputElement;
  const addBtn = root.querySelector("#s-orch-add") as HTMLButtonElement;
  const status = root.querySelector(".orch-list-status") as HTMLElement;

  const row = (o: OrchestratorInfo): HTMLElement => {
    const li = document.createElement("li");
    li.className = "orch-list-row";
    const name = document.createElement("input");
    name.className = "form-input orch-list-name";
    name.value = o.name;
    name.maxLength = MAX_NAME_CHARS;
    name.setAttribute("aria-label", "Orchestrator name");
    name.addEventListener("change", () => {
      void deps.api
        .renameOrchestrator(o.id, name.value)
        .then((l) => {
          paint(l.orchestrators);
          status.textContent = "Renamed.";
        })
        .catch((e) => {
          name.value = o.name;
          status.textContent = `Not renamed: ${message(e)}`;
        });
    });
    li.appendChild(name);
    if (o.first) return li;
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "secondary orch-list-remove";
    remove.textContent = "Remove";
    remove.addEventListener("click", () => {
      void deps
        .confirm(o.name)
        .then(async (yes) => {
          if (!yes) return;
          paint((await deps.api.removeOrchestrator(o.id)).orchestrators);
          status.textContent = `Removed ${o.name}. Its conversation is kept on disk.`;
        })
        .catch((e) => {
          status.textContent = `Not removed: ${message(e)}`;
        });
    });
    li.appendChild(remove);
    return li;
  };

  const paint = (orchestrators: OrchestratorInfo[]) => {
    list.replaceChildren(...orchestrators.map(row));
  };

  const reload = () =>
    deps.api.listOrchestrators().then((l) => {
      paint(l.orchestrators);
      root.hidden = false;
    });

  addBtn.addEventListener("click", () => {
    addBtn.disabled = true;
    void deps.api
      .createOrchestrator(newName.value)
      .then(async (made) => {
        newName.value = "";
        await reload();
        status.textContent = `Added ${made.name}. It starts now and shows in the Orchestrate view.`;
      })
      .catch((e) => {
        status.textContent = `Not added: ${message(e)}`;
      })
      .finally(() => {
        addBtn.disabled = false;
      });
  });

  void reload().catch((e) => {
    // An older daemon has one orchestrator and no list.
    console.warn("[orchestrator-settings] orchestrator list unavailable", e);
  });
}
