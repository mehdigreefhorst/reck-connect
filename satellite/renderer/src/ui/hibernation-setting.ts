// Settings toggle: "Sleep idle Claude chats".
//
// Hibernation is a property of the daemon (it is that machine's memory
// being saved), so unlike the rest of the settings page this is not saved
// with the form: the box reads the daemon's current value and a change is
// applied to the daemon at once. It is off unless the user turns it on.

import type { HibernationSettings } from "@proto/proto";

export interface HibernationApi {
  getHibernationSettings(): Promise<HibernationSettings>;
  setHibernationEnabled(enabled: boolean): Promise<HibernationSettings>;
}

function minutes(seconds: number): string {
  const m = Math.round(seconds / 60);
  return m === 1 ? "1 minute" : `${m} minutes`;
}

/**
 * Render the toggle into `root`. `getApi` may throw (no daemon client yet,
 * e.g. on the first-launch settings screen); the toggle then stays disabled.
 * `hostLabel` names the machine the setting applies to.
 */
export function mountHibernationSetting(
  root: HTMLElement,
  getApi: () => HibernationApi,
  hostLabel: string,
): void {
  root.innerHTML = "";
  const label = document.createElement("label");
  label.className = "hibernation-label";
  label.style.cssText =
    "display:flex;align-items:center;gap:0.5rem;margin-top:1rem;font-family:var(--font-body);text-transform:none;letter-spacing:0;font-size:0.95rem;color:var(--app-text);font-weight:500;";
  const box = document.createElement("input");
  box.type = "checkbox";
  box.id = "s-hibernation";
  box.style.width = "auto";
  box.disabled = true;
  label.append(box, document.createTextNode("Sleep idle Claude chats to save memory"));
  const hint = document.createElement("p");
  hint.className = "hibernation-hint";
  hint.style.cssText = "margin-top:0.25rem;margin-left:1.5rem;color:var(--text-secondary);font-size:0.85rem;";
  hint.textContent = "Checking…";
  root.append(label, hint);

  const describe = (s: HibernationSettings): string =>
    `On the ${hostLabel} daemon. A Claude chat left idle for ${minutes(s.after_seconds)} stops its process and shows its conversation instead; click or type to continue it. A sleeping chat is not reachable from the Claude app until you continue it. Off keeps every chat running. Applies immediately.`;

  let api: HibernationApi;
  try {
    api = getApi();
  } catch {
    hint.textContent = `Hibernation is not available: the ${hostLabel} daemon is not connected yet.`;
    return;
  }

  let current = false;
  void api
    .getHibernationSettings()
    .then((s) => {
      current = s.enabled;
      box.checked = s.enabled;
      if (!s.available) {
        hint.textContent = `Hibernation is switched off on the ${hostLabel} daemon (started with --hibernate-after=0).`;
        return;
      }
      box.disabled = false;
      hint.textContent = describe(s);
    })
    .catch(() => {
      hint.textContent = `Hibernation is not available on the ${hostLabel} daemon (unreachable, or it needs updating).`;
    });

  box.addEventListener("change", () => {
    const want = box.checked;
    box.disabled = true;
    void api
      .setHibernationEnabled(want)
      .then((s) => {
        current = s.enabled;
        box.checked = s.enabled;
        hint.textContent = describe(s);
      })
      .catch((e) => {
        console.error("setHibernationEnabled failed", e);
        box.checked = current;
        hint.textContent = "Could not change the setting on the daemon. Try again.";
      })
      .finally(() => {
        box.disabled = false;
      });
  });
}
