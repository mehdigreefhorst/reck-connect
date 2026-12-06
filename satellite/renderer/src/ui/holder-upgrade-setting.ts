// Settings block: "Move idle chats to the updated chat helper".
//
// On a Linux station every chat runs in its own small helper process (a
// pane holder), which keeps its build until the chat sleeps or closes.
// With this on, the daemon moves an idle chat to the newly installed build
// by putting it to sleep and waking it at once (phase 10 of
// docs/plans/chats-survive-daemon-restart.md). Like hibernation the
// setting lives on each daemon and applies at once; one block per host.
// The Mac's daemon has no holders and says so.

import type { HolderUpgradeSettings, HolderUpgradeSettingsUpdate } from "@proto/proto";
import type { HostRef } from "../host";
import {
  SETTING_FIELD_LABEL_CSS,
  SETTING_HINT_CSS,
  SETTING_LABEL_CSS,
  hostSuffix,
  mountPerHost,
  numberField,
  wholeNumber,
} from "./daemon-setting";

export interface HolderUpgradeApi {
  getHolderUpgradeSettings(): Promise<HolderUpgradeSettings>;
  updateHolderUpgradeSettings(update: HolderUpgradeSettingsUpdate): Promise<HolderUpgradeSettings>;
}

// Accepted ranges; the daemon enforces the same ones.
const IDLE = { min: 5, max: 1440 };
const ORCH_IDLE = { min: 30, max: 10080 }; // or 0: never
const GAP = { min: 1, max: 240 };

type Key = "idle_minutes" | "orchestrator_idle_minutes" | "gap_minutes";

interface FieldSpec {
  key: Key;
  cls: string;
  before: string;
  after: string;
  min: number;
  max: number;
  valid: (n: number) => boolean;
  rule: string;
}

const FIELDS: FieldSpec[] = [
  {
    key: "idle_minutes",
    cls: "holder-upgrade-idle",
    before: "After",
    after: "minutes idle",
    min: IDLE.min,
    max: IDLE.max,
    valid: (n) => n >= IDLE.min && n <= IDLE.max,
    rule: `Idle time must be ${IDLE.min} to ${IDLE.max} minutes.`,
  },
  {
    key: "orchestrator_idle_minutes",
    cls: "holder-upgrade-orch-idle",
    before: "Orchestrators after",
    after: "minutes idle (0 = never)",
    min: 0,
    max: ORCH_IDLE.max,
    valid: (n) => n === 0 || (n >= ORCH_IDLE.min && n <= ORCH_IDLE.max),
    rule: `Orchestrator idle time must be 0 (never) or ${ORCH_IDLE.min} to ${ORCH_IDLE.max} minutes.`,
  },
  {
    key: "gap_minutes",
    cls: "holder-upgrade-gap",
    before: "At most one chat every",
    after: "minutes",
    min: GAP.min,
    max: GAP.max,
    valid: (n) => n >= GAP.min && n <= GAP.max,
    rule: `The gap must be ${GAP.min} to ${GAP.max} minutes.`,
  },
];

/**
 * Render one host's block into `root`. `getApi` may throw (no daemon
 * client yet); the controls then stay disabled.
 */
export function mountHolderUpgradeSetting(
  root: HTMLElement,
  getApi: () => HolderUpgradeApi,
  hostLabel: string,
): void {
  root.innerHTML = "";
  const suffix = hostSuffix(hostLabel);
  const label = document.createElement("label");
  label.className = "holder-upgrade-label";
  label.style.cssText = SETTING_LABEL_CSS;
  const box = document.createElement("input");
  box.type = "checkbox";
  box.id = `s-holder-upgrade-${suffix}`;
  box.style.width = "auto";
  box.disabled = true;
  label.append(box, document.createTextNode(`Move idle chats to the updated chat helper (${hostLabel})`));
  // The one line to read before turning it on.
  const byDefault = document.createElement("p");
  byDefault.className = "holder-upgrade-default";
  byDefault.style.cssText = SETTING_HINT_CSS;
  byDefault.textContent =
    "Off by default. It only moves idle chats; if it ever misjudged a chat as idle, the commands that chat was running would end.";
  const hint = document.createElement("p");
  hint.className = "holder-upgrade-hint";
  hint.style.cssText = SETTING_HINT_CSS;
  hint.textContent = "Checking…";

  const row = document.createElement("div");
  row.className = "holder-upgrade-limits";
  row.style.cssText = "display:flex;flex-wrap:wrap;gap:0.4rem 1rem;margin-left:1.5rem;margin-top:0.5rem;";
  const inputs = new Map<Key, HTMLInputElement>();
  for (const f of FIELDS) {
    const input = numberField(`s-${f.cls}-${suffix}`, f.cls, f.min, f.max);
    const l = document.createElement("label");
    l.style.cssText = SETTING_FIELD_LABEL_CSS;
    l.htmlFor = input.id;
    l.append(document.createTextNode(f.before), input, document.createTextNode(f.after));
    row.append(l);
    inputs.set(f.key, input);
  }
  const paused = document.createElement("p");
  paused.className = "holder-upgrade-paused";
  paused.style.cssText = SETTING_HINT_CSS + "color:var(--danger, #c0392b);";
  paused.hidden = true;
  const err = document.createElement("p");
  err.className = "holder-upgrade-error";
  err.style.cssText = SETTING_HINT_CSS + "color:var(--danger, #c0392b);";
  err.hidden = true;
  const setErr = (msg: string) => {
    err.textContent = msg;
    err.hidden = msg === "";
  };
  root.append(label, byDefault, hint, paused, row, err);

  const describe = () =>
    `On the ${hostLabel} daemon. Each chat there runs in a small helper process that keeps its version until the chat sleeps or closes. With this on, when a new helper is installed, a chat that has been idle this long is briefly put to sleep and woken on the new helper; the conversation continues where it was. A chat is only moved when nothing seems to run besides Claude and its tools, no question or unsent text is open, it is not open in a window, and it scheduled nothing for later (session-only crons, /loop) and changed no mode or model this run. One chat at a time. Applies immediately.`;

  let api: HolderUpgradeApi;
  try {
    api = getApi();
  } catch {
    hint.textContent = `Not available: the ${hostLabel} daemon is not connected yet.`;
    return;
  }

  let current: HolderUpgradeSettings | null = null;
  const show = (s: HolderUpgradeSettings) => {
    current = s;
    box.checked = s.enabled;
    for (const f of FIELDS) inputs.get(f.key)!.value = String(s[f.key]);
    hint.textContent = s.available ? describe() : `Not used on the ${hostLabel} daemon: ${s.note ?? "its chats don't run in helpers"}.`;
    paused.textContent = s.paused ? `Paused: ${s.paused}.` : "";
    paused.hidden = !s.paused;
  };
  const setDisabled = (d: boolean) => {
    const off = d || !current?.available;
    box.disabled = off;
    for (const input of inputs.values()) input.disabled = off;
  };

  void api
    .getHolderUpgradeSettings()
    .then((s) => {
      show(s);
      setDisabled(false);
    })
    .catch((e) => {
      console.warn(`[settings] holder upgrade unavailable on the ${hostLabel} daemon:`, e);
      hint.textContent = `Not available on the ${hostLabel} daemon (unreachable, or it needs updating).`;
    });

  const apply = (update: HolderUpgradeSettingsUpdate) => {
    setDisabled(true);
    void api
      .updateHolderUpgradeSettings(update)
      .then((s) => {
        setErr("");
        show(s);
      })
      .catch((e) => {
        console.error("updateHolderUpgradeSettings failed", e);
        if (current) show(current);
        setErr("Could not change the setting on the daemon. Try again.");
      })
      .finally(() => setDisabled(false));
  };

  box.addEventListener("change", () => apply({ enabled: box.checked }));
  for (const f of FIELDS) {
    const input = inputs.get(f.key)!;
    input.addEventListener("change", () => {
      const n = wholeNumber(input.value);
      if (n === null || !f.valid(n)) {
        if (current) input.value = String(current[f.key]);
        setErr(f.rule);
        return;
      }
      apply({ [f.key]: n });
    });
  }
}

/** Render one block per host into `root`, each bound to its own daemon. */
export function mountHolderUpgradeSettings(
  root: HTMLElement,
  hosts: readonly HostRef[],
  getApi: (host: HostRef) => HolderUpgradeApi,
): void {
  mountPerHost(root, hosts, "holder-upgrade-host", (slot, host) =>
    mountHolderUpgradeSetting(slot, () => getApi(host), host),
  );
}
