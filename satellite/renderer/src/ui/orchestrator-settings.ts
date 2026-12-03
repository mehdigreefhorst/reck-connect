// Settings section: "Orchestrator".
//
// Like hibernation, these settings belong to the daemon the orchestrator
// runs on (the home daemon), so they are not saved with the page's form:
// the section reads the daemon's values and has its own Save. Changes
// apply the next time the orchestrator starts; "Restart orchestrator"
// does that now and keeps the conversation.

import type { OrchestratorSettings, OrchestratorSettingsUpdate } from "@proto/proto";
import { tokenizeClaudeArgs } from "@client-core/launch-args/tokenize";

export interface OrchestratorSettingsApi {
  getOrchestratorSettings(): Promise<OrchestratorSettings>;
  setOrchestratorSettings(body: OrchestratorSettingsUpdate): Promise<OrchestratorSettings>;
  restartOrchestrator(): Promise<unknown>;
}

export interface OrchestratorSettingsDeps {
  /** May throw when there is no client for the home daemon yet. */
  getApi: () => OrchestratorSettingsApi;
  /** Names the machine the orchestrator runs on. */
  hostLabel: string;
  /** Open the notes file (a path on the home daemon's machine). */
  openNotes: (path: string) => void | Promise<void>;
}

const SAFE_TOKEN = /^[^\s"'\\]+$/;

/** Join argv tokens into a string `tokenizeClaudeArgs` splits back the same. */
export function formatClaudeArgs(args: readonly string[]): string {
  return args
    .map((a) => (SAFE_TOKEN.test(a) ? a : `"${a.replace(/[\\"]/g, "\\$&")}"`))
    .join(" ");
}

const TEMPLATE = `
  <label class="orch-settings-toggle">
    <input id="s-orch-pane-defaults" type="checkbox" disabled />
    Launch like my other Claude chats
  </label>
  <p class="orch-settings-hint">
    Starts the orchestrator with the Claude launch flags this app gives new chats (for example <code>--remote-control</code>, so it shows in the Claude app). Its own permission bypass, tools and token are always added.
  </p>
  <div class="orch-settings-flags" hidden>
    <label for="s-orch-flags">Orchestrator flags</label>
    <input id="s-orch-flags" class="form-input" autocomplete="off" spellcheck="false" placeholder="--remote-control --effort high" />
  </div>
  <label for="s-orch-prompt">Prompt</label>
  <textarea id="s-orch-prompt" class="form-input orch-settings-prompt" rows="12" spellcheck="false" disabled></textarea>
  <div class="actions orch-settings-actions">
    <button id="s-orch-prompt-reset" class="secondary" type="button" disabled>Reset to default</button>
    <button id="s-orch-notes" class="secondary" type="button" disabled>Edit notes (CLAUDE.md)</button>
  </div>
  <div id="s-orch-list" class="orch-settings-list" hidden></div>
  <div class="actions orch-settings-actions">
    <button id="s-orch-save" class="secondary" type="button" disabled>Save orchestrator settings</button>
    <button id="s-orch-restart" class="secondary" type="button" disabled>Restart orchestrator</button>
  </div>
  <p class="orch-settings-hint orch-settings-status"></p>
`;

/**
 * Render the section into `root`. `#s-orch-list` is the place for the
 * list of orchestrators once there can be more than one.
 */
export function mountOrchestratorSettings(root: HTMLElement, deps: OrchestratorSettingsDeps): void {
  root.innerHTML = TEMPLATE;
  const q = <T extends Element>(sel: string) => root.querySelector(sel) as T;
  const box = q<HTMLInputElement>("#s-orch-pane-defaults");
  const flagsRow = q<HTMLElement>(".orch-settings-flags");
  const flags = q<HTMLInputElement>("#s-orch-flags");
  const prompt = q<HTMLTextAreaElement>("#s-orch-prompt");
  const resetBtn = q<HTMLButtonElement>("#s-orch-prompt-reset");
  const notesBtn = q<HTMLButtonElement>("#s-orch-notes");
  const saveBtn = q<HTMLButtonElement>("#s-orch-save");
  const restartBtn = q<HTMLButtonElement>("#s-orch-restart");
  const status = q<HTMLElement>(".orch-settings-status");
  const controls = [box, flags, prompt, resetBtn, notesBtn, saveBtn, restartBtn];
  const setEnabled = (on: boolean) => controls.forEach((c) => (c.disabled = !on));
  const syncFlags = () => {
    flagsRow.hidden = box.checked;
  };
  box.addEventListener("change", syncFlags);

  let api: OrchestratorSettingsApi;
  try {
    api = deps.getApi();
  } catch {
    status.textContent = `Not available: the ${deps.hostLabel} daemon is not connected yet.`;
    return;
  }

  let current: OrchestratorSettings | null = null;
  const show = (s: OrchestratorSettings) => {
    current = s;
    box.checked = s.use_pane_defaults;
    flags.value = formatClaudeArgs(s.extra_args ?? []);
    prompt.value = s.prompt || s.default_prompt;
    syncFlags();
  };

  status.textContent = "Loading…";
  void api
    .getOrchestratorSettings()
    .then((s) => {
      show(s);
      setEnabled(true);
      status.textContent = `On the ${deps.hostLabel} daemon. Changes apply the next time the orchestrator starts.`;
    })
    .catch((e) => {
      console.warn("[orchestrator-settings] load failed", e);
      status.textContent = `Not available on the ${deps.hostLabel} daemon (unreachable, or it needs updating).`;
    });

  resetBtn.addEventListener("click", () => {
    if (current) prompt.value = current.default_prompt;
  });

  notesBtn.addEventListener("click", () => {
    if (!current) return;
    Promise.resolve()
      .then(() => deps.openNotes(current!.notes_path))
      .catch((e) => {
        console.warn("[orchestrator-settings] open notes failed", e);
        status.textContent = `Could not open the notes: ${(e as Error).message}`;
      });
  });

  saveBtn.addEventListener("click", () => {
    let extraArgs: string[];
    try {
      extraArgs = tokenizeClaudeArgs(flags.value);
    } catch (e) {
      status.textContent = `Orchestrator flags: ${(e as Error).message}.`;
      return;
    }
    const body: OrchestratorSettingsUpdate = {
      use_pane_defaults: box.checked,
      extra_args: extraArgs,
      prompt: prompt.value,
    };
    setEnabled(false);
    void api
      .setOrchestratorSettings(body)
      .then((s) => {
        show(s);
        status.textContent = "Saved. Restart the orchestrator to apply.";
      })
      .catch((e) => {
        console.error("[orchestrator-settings] save failed", e);
        status.textContent = `Not saved: ${(e as Error).message}`;
      })
      .finally(() => setEnabled(true));
  });

  restartBtn.addEventListener("click", () => {
    setEnabled(false);
    void api
      .restartOrchestrator()
      .then(() => {
        status.textContent =
          "Orchestrator restarted. It continues the same conversation with the saved settings when the Orchestrate view opens.";
      })
      .catch((e) => {
        console.error("[orchestrator-settings] restart failed", e);
        status.textContent = "Could not restart the orchestrator. Try again.";
      })
      .finally(() => setEnabled(true));
  });
}
