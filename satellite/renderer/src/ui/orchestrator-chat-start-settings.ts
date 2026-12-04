// The "New chats" group of the Orchestrator settings section: how the
// chats an orchestrator opens start (#243). A default row and one row per
// project that overrides it; an empty field leaves it to the row above.
// Saved with the section's Save; applies to the next chat opened.

import type { ChatStart, ChatStartSettings } from "@proto/proto";

export interface ChatStartProject {
  id: string;
  name: string;
}

export interface ChatStartGroup {
  /** Show the daemon's values; hides the group when it has none (an older daemon). */
  show(values: ChatStartSettings | undefined, projects: readonly ChatStartProject[]): void;
  /** The group's values, `undefined` when hidden, or an error message. */
  read(): ChatStartSettings | undefined | string;
  /** Whether the form differs from the last values shown. */
  isDirty(): boolean;
  controls: Array<HTMLInputElement | HTMLSelectElement | HTMLButtonElement>;
}

const DEFAULT_ROW = "*";
const MODEL = /^[A-Za-z0-9][A-Za-z0-9._:[\]/-]{0,79}$/;
const EFFORTS = ["low", "medium", "high", "xhigh", "max"] as const;

function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls = "", text = ""): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text) node.textContent = text;
  return node;
}

function choice(field: string, options: readonly string[], value: string | undefined): HTMLSelectElement {
  const select = el("select", "form-input");
  select.dataset.field = field;
  for (const v of ["", ...options]) {
    const o = el("option", "", v || "—");
    o.value = v;
    select.appendChild(o);
  }
  select.value = value ?? "";
  return select;
}

/** Drops empty fields so a read compares equal to what was shown. */
function compact(s: ChatStart): ChatStart {
  return Object.fromEntries(Object.entries(s).filter(([, v]) => v)) as ChatStart;
}

/** Build the group inside `root` (initially hidden). */
export function mountChatStartGroup(root: HTMLElement): ChatStartGroup {
  const group = el("fieldset", "orch-chat-start");
  group.hidden = true;
  group.append(
    el("legend", "", "New chats"),
    el(
      "p",
      "orch-settings-hint",
      "How the chats an orchestrator opens start: model, effort and remote control. A project row overrides the default; an empty field (—) uses the row above. An orchestrator can still choose differently for one chat.",
    ),
  );
  const rows = el("div", "chat-start-rows");
  const add = el("select", "form-input chat-start-add");
  group.append(rows, add);
  root.appendChild(group);

  const api: ChatStartGroup = { show, read, isDirty, controls: [] };
  let shown = "";
  let known: readonly ChatStartProject[] = [];

  function addRow(id: string, start: ChatStart): void {
    const row = el("div", "chat-start-row");
    row.dataset.startRow = id;
    const label = id === DEFAULT_ROW ? "Every project" : (known.find((p) => p.id === id)?.name ?? id);
    const model = el("input", "form-input");
    model.dataset.field = "model";
    model.placeholder = id === DEFAULT_ROW ? "Claude Code's default" : "—";
    model.value = start.model ?? "";
    model.spellcheck = false;
    row.append(el("span", "chat-start-name", label), model, choice("effort", EFFORTS, start.effort), choice("remote_control", ["on", "off"], start.remote_control));
    if (id !== DEFAULT_ROW) {
      const remove = el("button", "secondary", "Remove");
      remove.type = "button";
      remove.addEventListener("click", () => {
        row.remove();
        refreshAdd();
      });
      row.appendChild(remove);
    }
    rows.appendChild(row);
    api.controls.push(...row.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLButtonElement>("input, select, button"));
  }

  function refreshAdd(): void {
    const used = new Set([...rows.querySelectorAll<HTMLElement>("[data-start-row]")].map((r) => r.dataset.startRow));
    const first = el("option", "", "Add a project…");
    first.value = "";
    add.replaceChildren(first);
    for (const p of known.filter((p) => !used.has(p.id))) {
      const o = el("option", "", p.name);
      o.value = p.id;
      add.appendChild(o);
    }
    add.value = "";
  }

  add.addEventListener("change", () => {
    if (!add.value) return;
    addRow(add.value, {});
    refreshAdd();
  });

  function show(values: ChatStartSettings | undefined, projects: readonly ChatStartProject[]): void {
    group.hidden = !values;
    rows.replaceChildren();
    api.controls = [add];
    known = projects;
    if (!values) {
      shown = "";
      return;
    }
    addRow(DEFAULT_ROW, values.default ?? {});
    for (const [id, start] of Object.entries(values.projects ?? {})) addRow(id, start);
    refreshAdd();
    shown = JSON.stringify(read());
  }

  function readRow(row: HTMLElement): ChatStart | string {
    const field = (name: string) => row.querySelector<HTMLInputElement | HTMLSelectElement>(`[data-field="${name}"]`)!.value.trim();
    const model = field("model");
    if (model && !MODEL.test(model)) return `New chats: "${model}" is not a model name.`;
    return compact({ model, effort: field("effort") as ChatStart["effort"], remote_control: field("remote_control") as ChatStart["remote_control"] });
  }

  function read(): ChatStartSettings | undefined | string {
    if (group.hidden) return undefined;
    const out: ChatStartSettings = { default: {}, projects: {} };
    for (const row of rows.querySelectorAll<HTMLElement>("[data-start-row]")) {
      const start = readRow(row);
      if (typeof start === "string") return start;
      if (row.dataset.startRow === DEFAULT_ROW) out.default = start;
      else out.projects[row.dataset.startRow!] = start;
    }
    return out;
  }

  function isDirty(): boolean {
    if (group.hidden) return false;
    const now = read();
    return typeof now === "string" || JSON.stringify(now) !== shown;
  }

  return api;
}
