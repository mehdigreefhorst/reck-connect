// The pop-up that closing an orchestrator opens when it has chats (#283):
// each of its chats with a three-way toggle (close, sleep, leave open),
// "all" buttons for the three, and Close orchestrator. Resolves each
// chat's choice, or null when cancelled. Enter does nothing, so a close
// is always a deliberate click.

import type { ChatFate, CloseRow } from "../orchestrate/close-chats";

const FATES: { fate: ChatFate; label: string }[] = [
  { fate: "close", label: "Close" },
  { fate: "sleep", label: "Sleep" },
  { fate: "leave", label: "Leave open" },
];

function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls = "", text = ""): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text) e.textContent = text;
  return e;
}

function button(label: string, action: string, cls = ""): HTMLButtonElement {
  const b = el("button", cls, label);
  b.type = "button";
  b.dataset.action = action;
  return b;
}

/** One chat's row: its name and project, then the toggle. */
function chatRow(r: CloseRow, fates: Map<string, ChatFate>, paint: () => void): HTMLElement {
  const row = el("div", "close-orch-row");
  row.dataset.chat = r.chatId;
  const name = el("div", "close-orch-name", r.title);
  name.appendChild(el("span", "close-orch-project", ` · ${r.projectName}${r.sleeping ? " · asleep" : ""}`));
  const toggle = el("div", "dialog-host-row close-orch-toggle");
  toggle.setAttribute("role", "group");
  toggle.setAttribute("aria-label", `What happens to ${r.title}`);
  for (const f of FATES) {
    const chip = el("button", "host-chip", f.label);
    chip.type = "button";
    chip.dataset.fate = f.fate;
    chip.disabled = f.fate === "sleep" && r.sleeping;
    chip.addEventListener("click", () => {
      fates.set(r.chatId, f.fate);
      paint();
    });
    toggle.appendChild(chip);
  }
  row.append(name, toggle);
  return row;
}

export function askChatFates(orchestratorName: string, rows: CloseRow[]): Promise<Map<string, ChatFate> | null> {
  return new Promise((resolve) => {
    const fates = new Map<string, ChatFate>(rows.map((r) => [r.chatId, "leave"]));
    const overlay = el("div", "new-pane-dialog");
    const card = el("div", "options close-orch");
    card.setAttribute("role", "dialog");
    card.setAttribute("aria-label", `Close ${orchestratorName}`);
    card.style.maxWidth = "560px";
    const body = el("div", "dialog-body");
    body.appendChild(el("p", "name-prompt-hint", `${orchestratorName} has these chats open or asleep. What should happen to each? Closing or sleeping a chat does so for every orchestrator that lists it.`));

    const paint = (): void => {
      card.querySelectorAll<HTMLButtonElement>("button[data-fate]").forEach((b) => {
        const on = fates.get(b.closest<HTMLElement>("[data-chat]")!.dataset.chat!) === b.dataset.fate;
        b.classList.toggle("selected", on);
        b.setAttribute("aria-pressed", String(on));
      });
    };
    const list = el("div", "close-orch-list");
    for (const r of rows) list.appendChild(chatRow(r, fates, paint));

    const all = el("div", "dialog-host-row close-orch-all");
    for (const f of FATES) {
      const b = button(f.fate === "leave" ? "Leave all open" : `${f.label} all`, `all-${f.fate}`);
      b.addEventListener("click", () => {
        for (const r of rows) fates.set(r.chatId, f.fate === "sleep" && r.sleeping ? "leave" : f.fate);
        paint();
      });
      all.appendChild(b);
    }
    body.append(list, all);

    const buttons = el("div", "dialog-buttons");
    const cancel = button("Cancel", "cancel");
    const confirm = button("Close orchestrator", "confirm", "primary");
    buttons.append(cancel, confirm);
    card.append(el("div", "dialog-title", `Close ${orchestratorName}`), body, buttons);
    overlay.appendChild(card);
    document.body.appendChild(overlay);
    paint();

    const finish = (value: Map<string, ChatFate> | null): void => {
      overlay.remove();
      window.removeEventListener("keydown", onKey, true);
      resolve(value);
    };
    const onKey = (e: KeyboardEvent): void => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        finish(null);
      } else if (e.key === "Enter" && !(e.target instanceof HTMLButtonElement)) {
        e.preventDefault(); // never confirms: closing is a click
      }
    };
    window.addEventListener("keydown", onKey, true);
    overlay.addEventListener("click", (e) => {
      if (e.target === overlay) finish(null);
    });
    cancel.addEventListener("click", () => finish(null));
    confirm.addEventListener("click", () => finish(new Map(fates)));
    confirm.focus();
  });
}
