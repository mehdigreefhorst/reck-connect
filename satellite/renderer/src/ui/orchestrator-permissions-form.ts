// The permissions part of the orchestrator settings pop-up: render one
// orchestrator's permissions as a form, and read the form back. Project
// names come from the daemons, so they are set as text, never as markup.

import type {
  OrchestratorActions,
  OrchestratorMachine,
  OrchestratorPermissions,
  OrchestratorProject,
} from "@proto/proto";

export interface ProjectChoice {
  id: string;
  label: string;
}

/** One machine's projects, as the pop-up lists them. */
export interface ProjectGroup {
  machine: OrchestratorMachine;
  label: string;
  projects: ProjectChoice[];
  /** Why the list is missing (that daemon is not connected). */
  error?: string;
}

const ACTIONS: { key: keyof OrchestratorActions; label: string }[] = [
  { key: "read", label: "Read chats and inboxes (list, search, read)" },
  { key: "send", label: "Send messages, change a chat's model and effort, and manage inboxes and sender keys" },
  { key: "open", label: "Open and resume chats" },
  { key: "close", label: "Close chats" },
  { key: "place", label: "Place and show chats on screen" },
];

const EFFORTS = ["", "low", "medium", "high", "xhigh", "max"];

const TEMPLATE = `
  <fieldset class="orch-dialog-group">
    <legend>Projects</legend>
    <label><input type="radio" name="projects-mode" value="all" /> All projects</label>
    <label><input type="radio" name="projects-mode" value="list" /> Only these:</label>
    <div class="orch-dialog-projects"></div>
  </fieldset>
  <fieldset class="orch-dialog-group orch-dialog-actions">
    <legend>Actions</legend>
  </fieldset>
  <fieldset class="orch-dialog-group">
    <legend>Side panel</legend>
    <label>Chats it shows <select name="panel" class="form-input">
      <option value="">default: the first every awake chat, the others their own</option>
      <option value="all">every awake chat, and its own</option>
      <option value="own">only its own: what it opened, resumed, placed, showed or sent into</option>
    </select></label>
  </fieldset>
  <fieldset class="orch-dialog-group">
    <legend>Reports</legend>
    <label><input type="checkbox" name="reports" /> Receive the reports of the chats it started</label>
    <label class="orch-dialog-reserved"><input type="checkbox" name="inbox" disabled /> Reck inbox
      <span class="orch-settings-hint">available once the Reck inbox exists</span></label>
  </fieldset>
  <fieldset class="orch-dialog-group">
    <legend>Launch</legend>
    <p class="orch-settings-hint">Applied the next time this orchestrator starts. Empty: the shared launch settings decide. Its permission bypass, tools and own token are always kept.</p>
    <label>Model <input type="text" name="model" class="form-input" maxlength="80" autocomplete="off" spellcheck="false" placeholder="shared default" /></label>
    <label>Effort <select name="effort" class="form-input"></select></label>
    <label>Remote control <select name="remote_control" class="form-input">
      <option value="inherit">as the shared settings say</option>
      <option value="on">on</option>
      <option value="off">off</option>
    </select></label>
  </fieldset>
  <fieldset class="orch-dialog-group">
    <legend>Extra instructions</legend>
    <p class="orch-settings-hint">Added to the shared orchestrator prompt for this orchestrator only, from its next start.</p>
    <textarea name="extra_instructions" class="form-input" rows="4" maxlength="4000"></textarea>
  </fieldset>
  <p class="orch-settings-hint">These rules bind the Reck tools only. The orchestrator's own shell is not sandboxed.</p>
`;

const projectKey = (p: OrchestratorProject): string => `${p.machine}:${p.project_id}`;

function checkbox(name: string, value: string, label: string, checked: boolean): HTMLLabelElement {
  const row = document.createElement("label");
  const box = document.createElement("input");
  box.type = "checkbox";
  box.name = name;
  box.value = value;
  box.checked = checked;
  row.append(box, document.createTextNode(` ${label}`));
  return row;
}

/** Each machine's projects, plus allowed ones no daemon reports now. */
function renderProjects(el: HTMLElement, p: OrchestratorPermissions, groups: ProjectGroup[]): void {
  const allowed = new Set(p.projects.list.map(projectKey));
  const shown = new Set<string>();
  // A station this app doesn't list still shows what is allowed there, so
  // saving the form never drops it.
  const listed = new Set(groups.map((g) => g.machine));
  const unlisted = [...new Set(p.projects.list.map((r) => r.machine))]
    .filter((m) => m.startsWith("station:") && !listed.has(m))
    .map((machine): ProjectGroup => ({ machine, label: `Station ${machine.slice("station:".length)}`, projects: [] }));
  for (const g of [...groups, ...unlisted]) {
    const box = document.createElement("div");
    box.className = "orch-dialog-machine";
    const title = document.createElement("div");
    title.className = "orch-dialog-machine-title";
    title.textContent = g.label;
    box.appendChild(title);
    if (g.error) {
      const note = document.createElement("p");
      note.className = "orch-settings-hint";
      note.textContent = g.error;
      box.appendChild(note);
    }
    const missing = p.projects.list.filter((r) => r.machine === g.machine && !g.projects.some((c) => c.id === r.project_id));
    const choices = [...g.projects, ...missing.map((r) => ({ id: r.project_id, label: `${r.project_id} (not found now)` }))];
    for (const c of choices) {
      const key = projectKey({ machine: g.machine, project_id: c.id });
      if (shown.has(key)) continue;
      shown.add(key);
      box.appendChild(checkbox("project", key, c.label, allowed.has(key)));
    }
    el.appendChild(box);
  }
}

/** Fill `root` with the form for `p`. */
export function renderPermissionsForm(root: HTMLElement, p: OrchestratorPermissions, groups: ProjectGroup[]): void {
  root.innerHTML = TEMPLATE;
  const input = <T extends HTMLElement>(sel: string) => root.querySelector(sel) as T;
  input<HTMLInputElement>(`input[name="projects-mode"][value="${p.projects.mode === "list" ? "list" : "all"}"]`).checked = true;
  renderProjects(input<HTMLElement>(".orch-dialog-projects"), p, groups);
  const actions = input<HTMLElement>(".orch-dialog-actions");
  for (const a of ACTIONS) actions.appendChild(checkbox(`action-${a.key}`, "on", a.label, p.actions[a.key]));
  input<HTMLInputElement>('input[name="reports"]').checked = p.reports;
  input<HTMLInputElement>('input[name="inbox"]').checked = p.inbox;
  input<HTMLInputElement>('input[name="model"]').value = p.launch.model;
  const effort = input<HTMLSelectElement>('select[name="effort"]');
  for (const e of EFFORTS) {
    const opt = document.createElement("option");
    opt.value = e;
    opt.textContent = e === "" ? "shared default" : e;
    effort.appendChild(opt);
  }
  effort.value = EFFORTS.includes(p.launch.effort) ? p.launch.effort : "";
  input<HTMLSelectElement>('select[name="remote_control"]').value = p.launch.remote_control;
  input<HTMLSelectElement>('select[name="panel"]').value = p.panel === "all" || p.panel === "own" ? p.panel : "";
  input<HTMLTextAreaElement>('textarea[name="extra_instructions"]').value = p.extra_instructions;
  const syncProjects = () => {
    const all = input<HTMLInputElement>('input[name="projects-mode"][value="all"]').checked;
    root.querySelectorAll<HTMLInputElement>('input[name="project"]').forEach((b) => (b.disabled = all));
  };
  root.querySelectorAll('input[name="projects-mode"]').forEach((r) => r.addEventListener("change", syncProjects));
  syncProjects();
}

const isMachine = (m: string): m is OrchestratorMachine =>
  m === "station" || m === "mac" || /^station:[a-z0-9][a-z0-9-]{0,31}$/.test(m);

function parseProject(key: string): OrchestratorProject | null {
  // The last colon: an extra station's name holds one, a project id never does.
  const at = key.lastIndexOf(":");
  const machine = key.slice(0, at);
  const project_id = key.slice(at + 1);
  if (at < 0 || !project_id || !isMachine(machine)) return null;
  return { machine, project_id };
}

/** The permissions the form in `root` says; `base` fills what it has no field for. */
export function readPermissionsForm(root: HTMLElement, base: OrchestratorPermissions): OrchestratorPermissions {
  const checked = (sel: string) => (root.querySelector(sel) as HTMLInputElement | null)?.checked ?? false;
  const value = (sel: string) => (root.querySelector(sel) as HTMLInputElement | null)?.value ?? "";
  const list = [...root.querySelectorAll<HTMLInputElement>('input[name="project"]:checked')]
    .map((b) => parseProject(b.value))
    .filter((p): p is OrchestratorProject => p !== null);
  const remote = value('select[name="remote_control"]');
  const panel = value('select[name="panel"]');
  return {
    projects: { mode: checked('input[name="projects-mode"][value="list"]') ? "list" : "all", list },
    actions: {
      read: checked('input[name="action-read"]'),
      send: checked('input[name="action-send"]'),
      open: checked('input[name="action-open"]'),
      close: checked('input[name="action-close"]'),
      place: checked('input[name="action-place"]'),
    },
    reports: checked('input[name="reports"]'),
    launch: {
      model: value('input[name="model"]').trim(),
      effort: value('select[name="effort"]'),
      remote_control: remote === "on" || remote === "off" ? remote : "inherit",
    },
    extra_instructions: value('textarea[name="extra_instructions"]').trim(),
    // Reserved: kept as stored until the inbox exists.
    inbox: base.inbox,
    panel: panel === "all" || panel === "own" ? panel : "",
  };
}
