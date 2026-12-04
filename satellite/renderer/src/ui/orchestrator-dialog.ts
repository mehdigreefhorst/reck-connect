// "Settings…" of one orchestrator: its name and its permissions, in a
// modal pop-up. The one component for this, opened from the orchestrator
// tab's right-click menu and from Settings → Orchestrator (see
// reuse-shared-components). Esc, × and a click outside close it without
// saving; Save stores the name (if changed) and the permissions on the
// daemon the orchestrator runs on. Deleting is only here, behind a
// confirm, and never for the first orchestrator.

import type { OrchestratorList, OrchestratorPermissions } from "@proto/proto";
import { HttpError } from "@client-core/api/client";
import { cleanOrchestratorName, ORCHESTRATOR_NAME_MAX_CHARS } from "../orchestrate/names";
import { loadProjectGroups, type ProjectLister } from "../orchestrate/project-groups";
import type { HostRef } from "../host";
import { enabledHosts } from "../daemon/connection-for-host";
import { apiForHost } from "../api-for-host";
import { confirmDeleteOrchestrator } from "./orchestrator-delete-confirm";
import { readPermissionsForm, renderPermissionsForm, type ProjectGroup } from "./orchestrator-permissions-form";

export interface OrchestratorDialogApi {
  getOrchestratorPermissions(id: string): Promise<OrchestratorPermissions>;
  setOrchestratorPermissions(id: string, p: OrchestratorPermissions): Promise<OrchestratorPermissions>;
  renameOrchestrator(id: string, name: string): Promise<OrchestratorList>;
  removeOrchestrator(id: string): Promise<OrchestratorList>;
}

export interface OrchestratorDialogDeps {
  orchestrator: { id: string; name: string; first: boolean };
  /** The daemon the orchestrator runs on. */
  api: OrchestratorDialogApi;
  /** Both machines' projects, for the allow-list. */
  projectGroups: () => Promise<ProjectGroup[]>;
  /** The "are you sure" before deleting; true deletes. */
  confirmDelete: (name: string) => Promise<boolean>;
  /** After a save or a delete. */
  onChanged: () => void;
}

export interface OrchestratorSettingsOpenerOpts {
  /** The daemon the orchestrators run on. */
  api: () => OrchestratorDialogApi;
  /** The daemons whose projects can be allowed; the enabled hosts unless a test says otherwise. */
  hosts?: () => HostRef[];
  apiFor?: (h: HostRef) => ProjectLister;
  onChanged?: () => void;
}

/**
 * How every caller opens an orchestrator's settings pop-up: the tab menu
 * and Settings → Orchestrator alike, so there is one pop-up, wired once.
 */
export function orchestratorSettingsOpener(
  opts: OrchestratorSettingsOpenerOpts,
): (o: { id: string; name: string; first: boolean }) => Promise<void> {
  return (o) =>
    openOrchestratorDialog({
      orchestrator: o,
      api: opts.api(),
      projectGroups: () => loadProjectGroups((opts.hosts ?? enabledHosts)(), opts.apiFor ?? apiForHost),
      confirmDelete: confirmDeleteOrchestrator,
      onChanged: opts.onChanged ?? (() => {}),
    });
}

/** An error as the user reads it: a daemon refusal in the daemon's own words. */
function message(e: unknown): string {
  if (e instanceof HttpError && e.body.trim()) return e.body.trim();
  return e instanceof Error ? e.message : String(e);
}

function skeleton(): HTMLElement {
  const overlay = document.createElement("div");
  overlay.className = "new-pane-dialog";
  overlay.innerHTML = `
    <div class="options orch-dialog" role="dialog" aria-modal="true" aria-label="Orchestrator settings">
      <div class="orch-dialog-head">
        <div class="dialog-title"></div>
        <button type="button" class="orch-dialog-x" data-action="close" aria-label="Close">×</button>
      </div>
      <div class="dialog-body orch-dialog-body">
        <label class="orch-dialog-name">Name
          <input type="text" name="name" class="form-input" maxlength="${ORCHESTRATOR_NAME_MAX_CHARS}" autocomplete="off" />
        </label>
        <div class="orch-dialog-form"><p class="orch-settings-hint">Loading…</p></div>
      </div>
      <p class="orch-settings-hint orch-dialog-status" role="status"></p>
      <div class="dialog-buttons orch-dialog-buttons">
        <button type="button" data-action="cancel">Cancel</button>
        <button type="button" class="primary" data-action="save" disabled>Save</button>
      </div>
    </div>
  `;
  return overlay;
}

/** Open the pop-up; resolves once it is closed. */
export function openOrchestratorDialog(deps: OrchestratorDialogDeps): Promise<void> {
  return new Promise((resolve) => {
    const o = deps.orchestrator;
    const overlay = skeleton();
    const q = <T extends HTMLElement>(sel: string) => overlay.querySelector(sel) as T;
    q<HTMLElement>(".dialog-title").textContent = `${o.name}: settings`;
    const nameInput = q<HTMLInputElement>('input[name="name"]');
    nameInput.value = o.name;
    const form = q<HTMLElement>(".orch-dialog-form");
    const status = q<HTMLElement>(".orch-dialog-status");
    const save = q<HTMLButtonElement>('[data-action="save"]');
    if (!o.first) {
      const del = document.createElement("button");
      del.type = "button";
      del.className = "danger orch-dialog-delete";
      del.dataset.action = "delete";
      del.textContent = "Delete orchestrator";
      q<HTMLElement>(".orch-dialog-buttons").prepend(del);
      del.addEventListener("click", () => void remove(del));
    }
    document.body.appendChild(overlay);

    let base: OrchestratorPermissions | null = null;
    let busy = false;
    // What the daemon holds now, so a second Save sends only what is left.
    let savedName = o.name;
    let savedPerms: string | null = null;
    const finish = (): void => {
      overlay.remove();
      window.removeEventListener("keydown", onKey, true);
      resolve();
    };
    // Only the top dialog answers Escape: the delete confirm sits above.
    const onTop = (): boolean => {
      const all = document.querySelectorAll(".new-pane-dialog, .confirm-overlay");
      return all[all.length - 1] === overlay;
    };
    const onKey = (e: KeyboardEvent): void => {
      if (e.key !== "Escape" || !onTop()) return;
      e.preventDefault();
      e.stopPropagation();
      finish();
    };

    const submit = async (): Promise<void> => {
      if (!base || busy) return;
      const name = cleanOrchestratorName(nameInput.value);
      if (name === null) {
        status.textContent = `Give it a name of 1 to ${ORCHESTRATOR_NAME_MAX_CHARS} characters.`;
        nameInput.focus();
        return;
      }
      busy = true;
      save.disabled = true;
      status.textContent = "Saving…";
      try {
        await saveAll(name, readPermissionsForm(form, base));
      } finally {
        busy = false;
        save.disabled = false;
      }
    };

    // The permissions first: a refused save (too long, invalid) then
    // renames nothing. A name refused after them is said as it is.
    const saveAll = async (name: string, perms: OrchestratorPermissions): Promise<void> => {
      const key = JSON.stringify(perms);
      let permsChanged = false;
      if (key !== savedPerms) {
        try {
          await deps.api.setOrchestratorPermissions(o.id, perms);
        } catch (e) {
          status.textContent = `Not saved: ${message(e)}`;
          return;
        }
        savedPerms = key;
        permsChanged = true;
      }
      if (name !== savedName) {
        try {
          await deps.api.renameOrchestrator(o.id, name);
        } catch (e) {
          if (permsChanged) deps.onChanged();
          status.textContent = `Permissions saved; the name was not: ${message(e)}`;
          return;
        }
        savedName = name;
      }
      deps.onChanged();
      finish();
    };

    const remove = async (btn: HTMLButtonElement): Promise<void> => {
      if (busy) return;
      busy = true;
      btn.disabled = true;
      try {
        if (!(await deps.confirmDelete(o.name))) return;
        await deps.api.removeOrchestrator(o.id);
        deps.onChanged();
        finish();
      } catch (e) {
        status.textContent = `Not deleted: ${message(e)}`;
      } finally {
        busy = false;
        btn.disabled = false;
      }
    };

    window.addEventListener("keydown", onKey, true);
    overlay.addEventListener("click", (e) => {
      if (e.target === overlay) finish();
    });
    q<HTMLButtonElement>('[data-action="close"]').addEventListener("click", finish);
    q<HTMLButtonElement>('[data-action="cancel"]').addEventListener("click", finish);
    save.addEventListener("click", () => void submit());

    void Promise.all([deps.api.getOrchestratorPermissions(o.id), deps.projectGroups()])
      .then(([perms, groups]) => {
        base = perms;
        renderPermissionsForm(form, perms, groups);
        save.disabled = false;
      })
      .catch((e) => {
        form.textContent = "";
        status.textContent = `Could not load its settings: ${message(e)}`;
      });
    nameInput.focus();
  });
}
