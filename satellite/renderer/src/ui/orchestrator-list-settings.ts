// The list of orchestrators, in Settings → Orchestrator: add one, rename
// it, open one that was closed, and "Change…" to open its settings pop-up
// (the same one as the orchestrator tab's "Settings…"). Deleting lives in
// that pop-up only, behind a confirm. Every orchestrator shares the
// prompt, notes, flags and limits set above it in the section; each has
// its own name, conversation, view and permissions. The first one is
// always there.

import type { OrchestratorInfo, OrchestratorList } from "@proto/proto";
import { ORCHESTRATOR_NAME_MAX_CHARS } from "../orchestrate/names";

export interface OrchestratorListApi {
  listOrchestrators(): Promise<OrchestratorList>;
  createOrchestrator(name: string): Promise<OrchestratorInfo>;
  renameOrchestrator(id: string, name: string): Promise<OrchestratorList>;
  reopenOrchestrator(id: string): Promise<OrchestratorList>;
}

export interface OrchestratorListDeps {
  api: OrchestratorListApi;
  /** Open the orchestrator's settings pop-up; resolves once it is closed. */
  openSettings: (o: { id: string; name: string; first: boolean }) => Promise<void>;
}

const TEMPLATE = `
  <h4 class="orch-list-title">Orchestrators</h4>
  <p class="orch-settings-hint">
    Each orchestrator has its own conversation, its own chats in the Orchestrate view and its own permissions (Change…), and gets the reports of the chats it started. All of them share the prompt, notes and launch settings above.
  </p>
  <ul class="orch-list"></ul>
  <div class="actions orch-settings-actions">
    <input id="s-orch-new-name" class="form-input" maxlength="${ORCHESTRATOR_NAME_MAX_CHARS}" placeholder="Name, for example Research" autocomplete="off" />
    <button id="s-orch-add" class="secondary" type="button">Add orchestrator</button>
  </div>
  <p class="orch-settings-hint orch-list-status"></p>
`;

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function button(className: string, label: string, onClick: () => void): HTMLButtonElement {
  const b = document.createElement("button");
  b.type = "button";
  b.className = `secondary ${className}`;
  b.textContent = label;
  b.addEventListener("click", onClick);
  return b;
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
    li.className = "orch-list-row" + (o.closed ? " orch-list-closed" : "");
    const name = document.createElement("input");
    name.className = "form-input orch-list-name";
    name.value = o.name;
    name.maxLength = ORCHESTRATOR_NAME_MAX_CHARS;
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
    if (o.closed) {
      const mark = document.createElement("span");
      mark.className = "orch-list-closed-mark";
      mark.textContent = "closed";
      li.appendChild(mark);
      li.appendChild(
        button("orch-list-open", "Open", () => {
          void deps.api
            .reopenOrchestrator(o.id)
            .then((l) => {
              paint(l.orchestrators);
              status.textContent = `${o.name} is open again and starts now.`;
            })
            .catch((e) => {
              status.textContent = `Not opened: ${message(e)}`;
            });
        }),
      );
    }
    li.appendChild(
      button("orch-list-change", "Change…", () => {
        void deps
          .openSettings({ id: o.id, name: o.name, first: o.first })
          .then(() => reload())
          .catch((e) => {
            status.textContent = message(e);
          });
      }),
    );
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
