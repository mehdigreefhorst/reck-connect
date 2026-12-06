// Settings field: an artifact strip limit. Two use it: how many
// artifacts one chat keeps (per daemon, under Behavior), and how many the
// orchestrator's strip shows (the home daemon, under Orchestrator).
//
// The limit lives on each daemon (it is the daemon that keeps the lists),
// so like hibernation it is not saved with the form: the field reads the
// daemon's value and a change is applied to the daemon at once. One block
// per host: the station and this Mac.

import type { ArtifactSettings, ArtifactSettingsUpdate } from "@proto/proto";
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
  updateArtifactSettings(settings: ArtifactSettingsUpdate): Promise<ArtifactSettings>;
}

/** Which limit a field edits. The daemon enforces the same ranges. */
export interface ArtifactLimit {
  key: keyof ArtifactSettings;
  min: number;
  max: number;
  /** Class of the input; ids are derived from it. */
  className: string;
  label(hostLabel: string): string;
  describe(hostLabel: string): string;
}

export const CHAT_ARTIFACT_LIMIT: ArtifactLimit = {
  key: "max_per_chat",
  min: 1,
  max: 100,
  className: "artifact-max",
  label: (host) => `Artifacts kept on a chat's strip (${host})`,
  describe: (host) =>
    `Each Claude chat pins the artifacts it publishes as chips at the bottom of its pane. When a chat has more than this, the oldest drops off. On the ${host} daemon; applies immediately.`,
};

export const ORCHESTRATOR_ARTIFACT_LIMIT: ArtifactLimit = {
  key: "max_per_orchestrator",
  min: 1,
  max: 200,
  className: "artifact-orch-max",
  label: () => "Artifacts shown on an orchestrator's strip",
  describe: (host) =>
    `An orchestrator's strip gathers the artifacts of every chat in its view, newest first, and shows at most this many. Kept on the ${host} daemon; applies immediately.`,
};

/** Fired on window with the new orchestrator limit (a number) when it is saved. */
export const ORCH_ARTIFACT_LIMIT_EVENT = "reck:orch-artifact-limit";

// The chat limit's range, kept for callers that name it.
export const ARTIFACT_MAX_MIN = CHAT_ARTIFACT_LIMIT.min;
export const ARTIFACT_MAX_MAX = CHAT_ARTIFACT_LIMIT.max;

/** Parse a whole number in the limit's range (the chat limit by default), or null. */
export function parseArtifactMax(raw: string, limit: ArtifactLimit = CHAT_ARTIFACT_LIMIT): number | null {
  if (!/^\s*\d+\s*$/.test(raw)) return null;
  const n = parseInt(raw, 10);
  return n >= limit.min && n <= limit.max ? n : null;
}

interface Block {
  input: HTMLInputElement;
  hint: HTMLElement;
  /** The text under the field once the daemon's value is shown. */
  describe(): string;
}

function buildBlock(root: HTMLElement, hostLabel: string, limit: ArtifactLimit): Block {
  root.innerHTML = "";
  const input = numberField(`s-${limit.className}-${hostSuffix(hostLabel)}`, limit.className, limit.min, limit.max);
  const label = document.createElement("label");
  label.className = `${limit.className}-label`;
  label.style.cssText = SETTING_LABEL_CSS;
  label.htmlFor = input.id;
  label.append(document.createTextNode(limit.label(hostLabel)), input);
  const hint = document.createElement("p");
  hint.className = `${limit.className}-hint`;
  hint.style.cssText = SETTING_HINT_CSS;
  hint.textContent = "Checking…";
  root.append(label, hint);
  return { input, hint, describe: () => limit.describe(hostLabel) };
}

/** Bind the field to the daemon: show its value, apply changes at once. */
function bindBlock(
  block: Block,
  api: ArtifactSettingsApi,
  hostLabel: string,
  limit: ArtifactLimit,
  onSaved?: (s: ArtifactSettings) => void,
): void {
  const { input, hint, describe } = block;
  let current: number | null = null;
  const show = (s: ArtifactSettings) => {
    const value = s[limit.key];
    if (typeof value !== "number") {
      // A daemon from before this limit existed.
      hint.textContent = `Not available on the ${hostLabel} daemon (it needs updating).`;
      input.disabled = true;
      return;
    }
    current = value;
    input.value = String(value);
    hint.textContent = describe();
  };
  const revert = (message: string) => {
    if (current !== null) input.value = String(current);
    hint.textContent = message;
  };

  void api
    .getArtifactSettings()
    .then((s) => {
      input.disabled = false;
      show(s);
    })
    .catch((e) => {
      console.warn(`[settings] artifact limit unavailable on the ${hostLabel} daemon:`, e);
      hint.textContent = `Not available on the ${hostLabel} daemon (unreachable, or it needs updating).`;
    });

  input.addEventListener("change", () => {
    const n = parseArtifactMax(input.value, limit);
    if (n === null) {
      revert(`The limit must be a whole number from ${limit.min} to ${limit.max}.`);
      return;
    }
    input.disabled = true;
    void api
      .updateArtifactSettings({ [limit.key]: n })
      .then((s) => {
        show(s);
        onSaved?.(s);
      })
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
  limit: ArtifactLimit = CHAT_ARTIFACT_LIMIT,
  onSaved?: (s: ArtifactSettings) => void,
): void {
  const block = buildBlock(root, hostLabel, limit);
  let api: ArtifactSettingsApi;
  try {
    api = getApi();
  } catch (e) {
    console.warn(`[settings] no client for the ${hostLabel} daemon yet:`, e);
    block.hint.textContent = `Not available: the ${hostLabel} daemon is not connected yet.`;
    return;
  }
  bindBlock(block, api, hostLabel, limit, onSaved);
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
