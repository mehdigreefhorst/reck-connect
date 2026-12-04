// Settings section: "Orchestrator".
//
// Like hibernation, these settings belong to the daemon the orchestrator
// runs on (the home daemon), so they are not saved with the page's form:
// the section reads the daemon's values and has its own Save. Changes
// apply the next time the orchestrator starts; "Restart orchestrator"
// does that now and keeps the conversation.

import type { OrchestratorSettings, OrchestratorSettingsUpdate } from "@proto/proto";
import { tokenizeClaudeArgs } from "@client-core/launch-args/tokenize";
import { mountSummariesGroup } from "./orchestrator-summaries-settings";
import { mountChatStartGroup, type ChatStartProject } from "./orchestrator-chat-start-settings";
import { mountOrchestratorList, type OrchestratorListApi } from "./orchestrator-list-settings";

export interface OrchestratorSettingsApi extends Partial<OrchestratorListApi> {
  getOrchestratorSettings(): Promise<OrchestratorSettings>;
  setOrchestratorSettings(body: OrchestratorSettingsUpdate): Promise<OrchestratorSettings>;
  /** With no id: every orchestrator. */
  restartOrchestrator(): Promise<unknown>;
  /** Names the projects in the New chats group; absent: rows show project ids. */
  listProjects?(): Promise<{ projects: ChatStartProject[] }>;
}

export interface OrchestratorSettingsDeps {
  /** May throw when there is no client for the home daemon yet. */
  getApi: () => OrchestratorSettingsApi;
  /** Names the machine the orchestrator runs on. */
  hostLabel: string;
  /** Open the notes file (a path on the home daemon's machine). */
  openNotes: (path: string) => void | Promise<void>;
  /**
   * Opens one orchestrator's settings pop-up (the same one as its tab's
   * "Settings…"); resolves once it is closed. Absent: no list.
   */
  openOrchestratorSettings?: (o: { id: string; name: string; first: boolean }) => Promise<void>;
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
    Starts the orchestrator with the Claude launch flags this app gives new chats (for example <code>--remote-control</code>, so it shows in the Claude app). Its own permission bypass, tools and token are always added; of your flags it takes only <code>--remote-control</code>, <code>--chrome</code>, <code>--verbose</code>, <code>--enable-auto-mode</code>, <code>--model</code>, <code>--effort</code>, <code>--betas</code> and <code>--add-dir</code>.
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
  <div id="s-orch-chat-start"></div>
  <div id="s-orch-summaries"></div>
  <div id="s-orch-list" class="orch-settings-list" hidden></div>
  <div class="actions orch-settings-actions">
    <button id="s-orch-save" class="secondary" type="button" disabled>Save orchestrator settings</button>
    <button id="s-orch-restart" class="secondary" type="button" disabled>Restart orchestrators</button>
  </div>
  <p class="orch-settings-hint orch-settings-status"></p>
`;

/**
 * Render the section into `root`, the list of orchestrators included
 * (`#s-orch-list`).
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
  const summaries = mountSummariesGroup(q<HTMLElement>("#s-orch-summaries"));
  const chatStart = mountChatStartGroup(q<HTMLElement>("#s-orch-chat-start"));
  const controls = [box, flags, prompt, resetBtn, notesBtn, saveBtn, restartBtn, ...summaries.controls];
  const setEnabled = (on: boolean) => [...controls, ...chatStart.controls].forEach((c) => (c.disabled = !on));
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

  const { listOrchestrators, createOrchestrator, renameOrchestrator, reopenOrchestrator } = api;
  const openSettings = deps.openOrchestratorSettings;
  if (listOrchestrators && createOrchestrator && renameOrchestrator && reopenOrchestrator && openSettings) {
    mountOrchestratorList(q<HTMLElement>("#s-orch-list"), {
      api: {
        listOrchestrators: () => listOrchestrators.call(api),
        createOrchestrator: (name) => createOrchestrator.call(api, name),
        renameOrchestrator: (id, name) => renameOrchestrator.call(api, id, name),
        reopenOrchestrator: (id) => reopenOrchestrator.call(api, id),
      },
      openSettings,
    });
  }

  let projects: ChatStartProject[] = [];
  let current: OrchestratorSettings | null = null;
  const show = (s: OrchestratorSettings) => {
    current = s;
    box.checked = s.use_pane_defaults;
    flags.value = formatClaudeArgs(s.extra_args ?? []);
    prompt.value = s.prompt || s.default_prompt;
    summaries.show(s.summaries, s.summaries_ranges);
    chatStart.show(s.chat_start, projects);
    syncFlags();
  };

  status.textContent = "Loading…";
  const named = api.listProjects
    ? api.listProjects().then(
        (r) => (projects = r.projects.map(({ id, name }) => ({ id, name }))),
        (e) => console.warn("[orchestrator-settings] projects", e),
      )
    : Promise.resolve();
  void named
    .then(() => api.getOrchestratorSettings())
    .then((s) => {
      show(s);
      setEnabled(true);
      status.textContent = s.last_start_error
        ? s.last_start_error
        : `On the ${deps.hostLabel} daemon. Changes apply the next time the orchestrator starts.`;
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

  /** The form as a settings body, or an error message for the flags. */
  const formBody = (): OrchestratorSettingsUpdate | string => {
    const sum = summaries.read();
    if (typeof sum === "string") return sum;
    const start = chatStart.read();
    if (typeof start === "string") return start;
    try {
      const body: OrchestratorSettingsUpdate = {
        use_pane_defaults: box.checked,
        extra_args: tokenizeClaudeArgs(flags.value),
        prompt: prompt.value,
      };
      if (sum) body.summaries = sum;
      // Sent only when changed, so a stored built-in default can follow
      // a later change of the built-in one.
      if (start && chatStart.isDirty()) body.chat_start = start;
      return body;
    } catch (e) {
      return `Orchestrator flags: ${(e as Error).message}.`;
    }
  };

  const isDirty = (body: OrchestratorSettingsUpdate): boolean => {
    if (!current) return false;
    const savedPrompt = current.prompt || current.default_prompt;
    return (
      summaries.isDirty() ||
      chatStart.isDirty() ||
      body.use_pane_defaults !== current.use_pane_defaults ||
      body.prompt !== savedPrompt ||
      formatClaudeArgs(body.extra_args) !== formatClaudeArgs(current.extra_args ?? [])
    );
  };

  /** Save the form; true when saved. Reports failures in the status line. */
  const save = async (): Promise<boolean> => {
    const body = formBody();
    if (typeof body === "string") {
      status.textContent = body;
      return false;
    }
    try {
      show(await api.setOrchestratorSettings(body));
      return true;
    } catch (e) {
      console.error("[orchestrator-settings] save failed", e);
      status.textContent = `Not saved: ${(e as Error).message}`;
      return false;
    }
  };

  saveBtn.addEventListener("click", () => {
    setEnabled(false);
    void save()
      .then((ok) => {
        if (ok) status.textContent = "Saved. Summary and report limits apply now. Restart the orchestrator to apply its launch settings.";
      })
      .finally(() => setEnabled(true));
  });

  // Restart applies what is on screen: unsaved edits are saved first, and
  // a failed save means no restart.
  restartBtn.addEventListener("click", () => {
    setEnabled(false);
    const body = formBody();
    const needsSave = typeof body === "string" || isDirty(body);
    void (needsSave ? save() : Promise.resolve(true))
      .then(async (ok) => {
        if (!ok) return;
        try {
          await api.restartOrchestrator();
          status.textContent =
            "Orchestrators restarted. Each continues its own conversation with the saved settings.";
        } catch (e) {
          console.error("[orchestrator-settings] restart failed", e);
          status.textContent = "Could not restart the orchestrator. Try again.";
        }
      })
      .finally(() => setEnabled(true));
  });
}
