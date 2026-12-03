// Settings block: "Sleep idle Claude chats", with its memory limits.
//
// Hibernation is a property of each daemon (it is that machine's memory
// being saved), so unlike the rest of the settings page this is not saved
// with the form: the controls read the daemon's current values and a
// change is applied to the daemon at once. It is off unless the user
// turns it on. There is one block per host: the station and this Mac.

import type { HibernationSettings, HibernationSettingsUpdate } from "@proto/proto";
import type { HostRef } from "../host";

export interface HibernationApi {
  getHibernationSettings(): Promise<HibernationSettings>;
  updateHibernationSettings(update: HibernationSettingsUpdate): Promise<HibernationSettings>;
}

// Accepted ranges; the daemon enforces the same ones.
const FLOOR_MIN = 10;
const FLOOR_MAX = 60;
const BUDGET_MIN_MB = 512;
const BUDGET_MAX_MB = 65536;

const RULE_TEXT =
  "Chats sleep when free memory drops below the floor or chats use more than the budget, longest idle first.";

const LABEL_CSS =
  "display:flex;align-items:center;gap:0.5rem;margin-top:1rem;font-family:var(--font-body);text-transform:none;letter-spacing:0;font-size:0.95rem;color:var(--app-text);font-weight:500;";
const HINT_CSS = "margin-top:0.25rem;margin-left:1.5rem;color:var(--text-secondary);font-size:0.85rem;";
// margin:0 overrides the settings card's label margins, which would
// otherwise open a line-high gap between the two rows.
const FIELD_LABEL_CSS =
  "margin:0;display:flex;align-items:center;gap:0.5rem;font-family:var(--font-body);text-transform:none;letter-spacing:0;font-size:0.85rem;color:var(--app-text);font-weight:400;";

/** Parse a whole number, or null for anything else. */
function wholeNumber(raw: string): number | null {
  if (!/^\s*-?\d+\s*$/.test(raw)) return null;
  return parseInt(raw, 10);
}

function validFloor(n: number | null): n is number {
  return n !== null && n >= FLOOR_MIN && n <= FLOOR_MAX;
}

function validBudget(n: number | null): n is number {
  return n !== null && (n === 0 || (n >= BUDGET_MIN_MB && n <= BUDGET_MAX_MB));
}

function numberField(id: string, cls: string, min: number, max: number): HTMLInputElement {
  const input = document.createElement("input");
  input.type = "number";
  input.id = id;
  input.className = cls;
  input.min = String(min);
  input.max = String(max);
  input.style.width = "6rem";
  input.disabled = true;
  return input;
}

/**
 * Render one host's block into `root`. `getApi` may throw (no daemon
 * client yet, e.g. on the first-launch settings screen); the controls
 * then stay disabled. `hostLabel` names the machine the setting applies to.
 */
export function mountHibernationSetting(
  root: HTMLElement,
  getApi: () => HibernationApi,
  hostLabel: string,
): void {
  root.innerHTML = "";
  const suffix = hostLabel.replace(/[^a-z0-9]+/gi, "-");
  const label = document.createElement("label");
  label.className = "hibernation-label";
  label.style.cssText = LABEL_CSS;
  const box = document.createElement("input");
  box.type = "checkbox";
  box.id = `s-hibernation-${suffix}`;
  box.style.width = "auto";
  box.disabled = true;
  label.append(box, document.createTextNode(`Sleep idle Claude chats to save memory (${hostLabel})`));
  const hint = document.createElement("p");
  hint.className = "hibernation-hint";
  hint.style.cssText = HINT_CSS;
  hint.textContent = "Checking…";

  const fields = document.createElement("div");
  fields.className = "hibernation-limits";
  fields.style.cssText = "display:flex;flex-wrap:wrap;gap:0.4rem 1rem;margin-left:1.5rem;margin-top:0.5rem;";
  const floor = numberField(`s-hibernation-floor-${suffix}`, "hibernation-floor", FLOOR_MIN, FLOOR_MAX);
  const budget = numberField(`s-hibernation-budget-${suffix}`, "hibernation-budget", 0, BUDGET_MAX_MB);
  const floorLabel = document.createElement("label");
  floorLabel.style.cssText = FIELD_LABEL_CSS;
  floorLabel.htmlFor = floor.id;
  floorLabel.append(document.createTextNode("Free-memory floor"), floor, document.createTextNode("%"));
  const budgetLabel = document.createElement("label");
  budgetLabel.style.cssText = FIELD_LABEL_CSS;
  budgetLabel.htmlFor = budget.id;
  budgetLabel.append(document.createTextNode("Chat memory budget"), budget, document.createTextNode("MB (0 = none)"));
  fields.append(floorLabel, budgetLabel);
  const fieldErr = document.createElement("p");
  fieldErr.className = "hibernation-limits-error";
  fieldErr.style.cssText = HINT_CSS + "color:var(--danger, #c0392b);";
  // The error line takes no room until there is an error.
  fieldErr.hidden = true;
  const setFieldErr = (msg: string) => {
    fieldErr.textContent = msg;
    fieldErr.hidden = msg === "";
  };
  root.append(label, hint, fields, fieldErr);

  const describe = (): string =>
    `On the ${hostLabel} daemon. ${RULE_TEXT} A sleeping chat stops its process and shows its conversation instead; click or type to continue it. It is not reachable from the Claude app until you continue it. A chat that is working, asking a question, running something or set to stay awake never sleeps. Off keeps every chat running. Applies immediately.`;

  let api: HibernationApi;
  try {
    api = getApi();
  } catch {
    hint.textContent = `Hibernation is not available: the ${hostLabel} daemon is not connected yet.`;
    return;
  }

  let current: HibernationSettings | null = null;
  // A daemon older than the memory limits answers without them; its
  // limit fields stay disabled and only the switch is offered.
  let limitsSupported = false;
  const show = (s: HibernationSettings) => {
    current = s;
    box.checked = s.enabled;
    limitsSupported = typeof s.floor_percent === "number" && typeof s.budget_mb === "number";
    floor.value = limitsSupported ? String(s.floor_percent) : "";
    budget.value = limitsSupported ? String(s.budget_mb) : "";
    if (!limitsSupported) {
      setFieldErr(`The memory limits need a newer daemon: update the daemon on this machine (${hostLabel}).`);
    }
  };
  const setDisabled = (d: boolean) => {
    box.disabled = d;
    floor.disabled = d || !limitsSupported;
    budget.disabled = d || !limitsSupported;
  };

  void api
    .getHibernationSettings()
    .then((s) => {
      show(s);
      if (!s.available) {
        hint.textContent = `The ${hostLabel} daemon cannot put chats to sleep.`;
        return;
      }
      setDisabled(false);
      hint.textContent = describe();
    })
    .catch(() => {
      hint.textContent = `Hibernation is not available on the ${hostLabel} daemon (unreachable, or it needs updating).`;
    });

  const apply = (update: HibernationSettingsUpdate, onFail: (msg: string) => void) => {
    setDisabled(true);
    void api
      .updateHibernationSettings(update)
      .then((s) => {
        setFieldErr("");
        show(s);
        hint.textContent = describe();
      })
      .catch((e) => {
        console.error("updateHibernationSettings failed", e);
        if (current) show(current);
        onFail("Could not change the setting on the daemon. Try again.");
      })
      .finally(() => {
        setDisabled(false);
      });
  };

  box.addEventListener("change", () => {
    apply({ enabled: box.checked }, (msg) => {
      hint.textContent = msg;
    });
  });

  const fieldFail = (msg: string) => {
    setFieldErr(msg);
  };
  floor.addEventListener("change", () => {
    const n = wholeNumber(floor.value);
    if (!validFloor(n)) {
      if (current) floor.value = String(current.floor_percent);
      fieldFail(`The floor must be a whole number from ${FLOOR_MIN} to ${FLOOR_MAX} percent.`);
      return;
    }
    // An older daemon reads a missing `enabled` as false: always send it.
    apply({ enabled: current?.enabled ?? box.checked, floor_percent: n }, fieldFail);
  });
  budget.addEventListener("change", () => {
    const n = wholeNumber(budget.value);
    if (!validBudget(n)) {
      if (current) budget.value = String(current.budget_mb);
      fieldFail(`The budget must be 0 (none) or ${BUDGET_MIN_MB} to ${BUDGET_MAX_MB} MB.`);
      return;
    }
    apply({ enabled: current?.enabled ?? box.checked, budget_mb: n }, fieldFail);
  });
}

/**
 * Render one block per host into `root`, each bound to its own daemon.
 */
export function mountHibernationSettings(
  root: HTMLElement,
  hosts: HostRef[],
  getApi: (host: HostRef) => HibernationApi,
): void {
  root.innerHTML = "";
  for (const host of hosts) {
    const slot = document.createElement("div");
    slot.className = "hibernation-host";
    slot.dataset.host = host;
    root.append(slot);
    mountHibernationSetting(slot, () => getApi(host), host);
  }
}
