// Settings block: how many artifacts one chat keeps on its strip.
//
// The limit lives on each daemon (it is the daemon that keeps the lists),
// so like hibernation it is not saved with the form: the field reads the
// daemon's value and a change is applied to the daemon at once. One block
// per host: the station and this Mac.

import type { ArtifactSettings } from "@proto/proto";
import type { HostRef } from "../host";
import {
  SETTING_HINT_CSS,
  SETTING_LABEL_CSS,
  hostSuffix,
  mountPerHost,
  numberField,
} from "./daemon-setting";

export interface ArtifactSettingsApi {
  getArtifactSettings(): Promise<ArtifactSettings>;
  updateArtifactSettings(settings: ArtifactSettings): Promise<ArtifactSettings>;
}

// Accepted range; the daemon enforces the same one.
export const ARTIFACT_MAX_MIN = 1;
export const ARTIFACT_MAX_MAX = 100;

/** Parse a whole number in the accepted range, or null. */
export function parseArtifactMax(raw: string): number | null {
  if (!/^\s*\d+\s*$/.test(raw)) return null;
  const n = parseInt(raw, 10);
  return n >= ARTIFACT_MAX_MIN && n <= ARTIFACT_MAX_MAX ? n : null;
}

interface Block {
  input: HTMLInputElement;
  hint: HTMLElement;
  /** The text under the field once the daemon's value is shown. */
  describe(): string;
}

function buildBlock(root: HTMLElement, hostLabel: string): Block {
  root.innerHTML = "";
  const input = numberField(
    `s-artifact-max-${hostSuffix(hostLabel)}`,
    "artifact-max",
    ARTIFACT_MAX_MIN,
    ARTIFACT_MAX_MAX,
  );
  const label = document.createElement("label");
  label.className = "artifact-max-label";
  label.style.cssText = SETTING_LABEL_CSS;
  label.htmlFor = input.id;
  label.append(document.createTextNode(`Artifacts kept on a chat's strip (${hostLabel})`), input);
  const hint = document.createElement("p");
  hint.className = "artifact-max-hint";
  hint.style.cssText = SETTING_HINT_CSS;
  hint.textContent = "Checking…";
  root.append(label, hint);
  const describe = () =>
    `Each Claude chat pins the artifacts it publishes as chips at the bottom of its pane. When a chat has more than this, the oldest drops off. On the ${hostLabel} daemon; applies immediately.`;
  return { input, hint, describe };
}

/** Bind the field to the daemon: show its value, apply changes at once. */
function bindBlock(block: Block, api: ArtifactSettingsApi, hostLabel: string): void {
  const { input, hint, describe } = block;
  let current: number | null = null;
  const show = (s: ArtifactSettings) => {
    current = s.max_per_chat;
    input.value = String(s.max_per_chat);
    hint.textContent = describe();
  };
  const revert = (message: string) => {
    if (current !== null) input.value = String(current);
    hint.textContent = message;
  };

  void api
    .getArtifactSettings()
    .then((s) => {
      show(s);
      input.disabled = false;
    })
    .catch((e) => {
      console.warn(`[settings] artifact limit unavailable on the ${hostLabel} daemon:`, e);
      hint.textContent = `Not available on the ${hostLabel} daemon (unreachable, or it needs updating).`;
    });

  input.addEventListener("change", () => {
    const n = parseArtifactMax(input.value);
    if (n === null) {
      revert(`The limit must be a whole number from ${ARTIFACT_MAX_MIN} to ${ARTIFACT_MAX_MAX}.`);
      return;
    }
    input.disabled = true;
    void api
      .updateArtifactSettings({ max_per_chat: n })
      .then(show)
      .catch((e) => {
        console.error("updateArtifactSettings failed", e);
        revert("Could not change the setting on the daemon. Try again.");
      })
      .finally(() => {
        input.disabled = false;
      });
  });
}

/**
 * Render one host's block into `root`. `getApi` may throw (no daemon
 * client yet); the field then stays disabled.
 */
export function mountArtifactSetting(
  root: HTMLElement,
  getApi: () => ArtifactSettingsApi,
  hostLabel: string,
): void {
  const block = buildBlock(root, hostLabel);
  let api: ArtifactSettingsApi;
  try {
    api = getApi();
  } catch (e) {
    console.warn(`[settings] no client for the ${hostLabel} daemon yet:`, e);
    block.hint.textContent = `Not available: the ${hostLabel} daemon is not connected yet.`;
    return;
  }
  bindBlock(block, api, hostLabel);
}

/** Render one block per host into `root`, each bound to its own daemon. */
export function mountArtifactSettings(
  root: HTMLElement,
  hosts: readonly HostRef[],
  getApi: (host: HostRef) => ArtifactSettingsApi,
): void {
  mountPerHost(root, hosts, "artifact-setting-host", (slot, host) =>
    mountArtifactSetting(slot, () => getApi(host), host),
  );
}
