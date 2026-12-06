// Pieces shared by the settings blocks that live on a daemon rather than
// in the form (hibernation, the artifact strip): they read the daemon's
// value, apply a change at once, and come once per host.

import type { HostRef } from "../host";

export const SETTING_LABEL_CSS =
  "display:flex;align-items:center;gap:0.5rem;margin-top:1rem;font-family:var(--font-body);text-transform:none;letter-spacing:0;font-size:0.95rem;color:var(--app-text);font-weight:500;";
/** A label around a number field, on one line, under a setting. */
export const SETTING_FIELD_LABEL_CSS =
  "margin:0;display:flex;align-items:center;gap:0.5rem;font-family:var(--font-body);text-transform:none;letter-spacing:0;font-size:0.85rem;color:var(--app-text);font-weight:400;";
export const SETTING_HINT_CSS =
  "margin-top:0.25rem;margin-left:1.5rem;color:var(--text-secondary);font-size:0.85rem;";

/** A host label as it can appear in an element id. */
export function hostSuffix(hostLabel: string): string {
  return hostLabel.replace(/[^a-z0-9]+/gi, "-");
}

/** A number input, disabled until the daemon's value is known. */
export function numberField(id: string, cls: string, min: number, max: number): HTMLInputElement {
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

/** Render one block per host into `root`, each in its own slot. */
export function mountPerHost(
  root: HTMLElement,
  hosts: readonly HostRef[],
  slotClass: string,
  mountOne: (slot: HTMLElement, host: HostRef) => void,
): void {
  root.innerHTML = "";
  for (const host of hosts) {
    const slot = document.createElement("div");
    slot.className = slotClass;
    slot.dataset.host = host;
    root.append(slot);
    mountOne(slot, host);
  }
}

/** The whole number typed into a field, or null. */
export function wholeNumber(raw: string): number | null {
  if (!/^\s*-?\d+\s*$/.test(raw)) return null;
  return parseInt(raw, 10);
}
