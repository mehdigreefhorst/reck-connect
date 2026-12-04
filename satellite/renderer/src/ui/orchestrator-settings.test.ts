// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { OrchestratorSettings, OrchestratorSettingsUpdate } from "@proto/proto";
import {
  formatClaudeArgs,
  mountOrchestratorSettings,
  type OrchestratorSettingsApi,
} from "./orchestrator-settings";
import { tokenizeClaudeArgs } from "@client-core/launch-args/tokenize";

const flush = async () => {
  for (let i = 0; i < 8; i++) await Promise.resolve();
};

const DEFAULT = "You are the Reck orchestrator.";
const NOTES = "/home/u/projects/.orchestrator/CLAUDE.md";

function saved(over: Partial<OrchestratorSettings> = {}): OrchestratorSettings {
  return {
    use_pane_defaults: true,
    extra_args: [],
    prompt: "",
    default_prompt: DEFAULT,
    notes_path: NOTES,
    ...over,
  };
}

function api(initial: OrchestratorSettings = saved()) {
  return {
    getOrchestratorSettings: vi.fn(async () => initial),
    setOrchestratorSettings: vi.fn(async (b: OrchestratorSettingsUpdate) => ({
      ...b,
      prompt: b.prompt === DEFAULT ? "" : b.prompt,
      default_prompt: DEFAULT,
      notes_path: NOTES,
    })),
    restartOrchestrator: vi.fn(async (): Promise<unknown> => ({})),
  } satisfies OrchestratorSettingsApi;
}

describe("orchestrator settings", () => {
  let root: HTMLElement;
  const q = <T extends Element>(sel: string) => root.querySelector(sel) as T;
  const box = () => q<HTMLInputElement>("#s-orch-pane-defaults");
  const flags = () => q<HTMLInputElement>("#s-orch-flags");
  const flagsRow = () => q<HTMLElement>(".orch-settings-flags");
  const prompt = () => q<HTMLTextAreaElement>("#s-orch-prompt");
  const status = () => q<HTMLElement>(".orch-settings-status").textContent ?? "";
  const click = (sel: string) => q<HTMLButtonElement>(sel).click();

  function mount(a: OrchestratorSettingsApi, openNotes = vi.fn()) {
    mountOrchestratorSettings(root, { getApi: () => a, hostLabel: "station", openNotes });
    return openNotes;
  }

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
  });

  it("renders the saved settings, with the built-in prompt when none is set", async () => {
    mount(api());
    expect(box().disabled).toBe(true);
    await flush();
    expect(box().disabled).toBe(false);
    expect(box().checked).toBe(true);
    expect(flagsRow().hidden).toBe(true);
    expect(prompt().value).toBe(DEFAULT);
  });

  it("renders saved own flags and a custom prompt", async () => {
    mount(api(saved({ use_pane_defaults: false, extra_args: ["--effort", "high", "--x", "a b"], prompt: "mine" })));
    await flush();
    expect(box().checked).toBe(false);
    expect(flagsRow().hidden).toBe(false);
    expect(tokenizeClaudeArgs(flags().value)).toEqual(["--effort", "high", "--x", "a b"]);
    expect(prompt().value).toBe("mine");
  });

  it("turning off 'Launch like my other Claude chats' shows the flags field", async () => {
    mount(api());
    await flush();
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    expect(flagsRow().hidden).toBe(false);
    box().checked = true;
    box().dispatchEvent(new Event("change"));
    expect(flagsRow().hidden).toBe(true);
  });

  it("saving sends PUT /orchestrator/settings with the form's values", async () => {
    const a = api();
    mount(a);
    await flush();
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    flags().value = `--effort high --name "x y"`;
    prompt().value = "be brief";
    click("#s-orch-save");
    await flush();
    expect(a.setOrchestratorSettings).toHaveBeenCalledWith({
      use_pane_defaults: false,
      extra_args: ["--effort", "high", "--name", "x y"],
      prompt: "be brief",
    });
    expect(status()).toContain("Restart");
  });

  it("refuses to save flags that do not parse", async () => {
    const a = api();
    mount(a);
    await flush();
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    flags().value = `--x "open`;
    click("#s-orch-save");
    await flush();
    expect(a.setOrchestratorSettings).not.toHaveBeenCalled();
    expect(status()).toMatch(/quote/);
  });

  it("'Reset to default' restores the built-in prompt", async () => {
    mount(api(saved({ prompt: "custom" })));
    await flush();
    expect(prompt().value).toBe("custom");
    click("#s-orch-prompt-reset");
    expect(prompt().value).toBe(DEFAULT);
  });

  it("'Edit notes' opens the notes file", async () => {
    const openNotes = mount(api());
    await flush();
    click("#s-orch-notes");
    await flush();
    expect(openNotes).toHaveBeenCalledWith(NOTES);
  });

  it("'Restart orchestrator' restarts it", async () => {
    const a = api();
    mount(a);
    await flush();
    click("#s-orch-restart");
    await flush();
    expect(a.restartOrchestrator).toHaveBeenCalledTimes(1);
    expect(status()).toContain("restarted");
  });

  it("shows the orchestrator's last failed start", async () => {
    mount(api(saved({ last_start_error: "Claude exited right after starting with --model x." })));
    await flush();
    expect(status()).toContain("--model x");
  });

  it("'Restart orchestrator' saves unsaved edits first, then restarts", async () => {
    const a = api();
    const order: string[] = [];
    a.setOrchestratorSettings.mockImplementation(async (b: OrchestratorSettingsUpdate) => {
      order.push("save");
      return { ...b, default_prompt: DEFAULT, notes_path: NOTES };
    });
    a.restartOrchestrator.mockImplementation(async () => {
      order.push("restart");
      return {};
    });
    mount(a);
    await flush();
    prompt().value = "edited";
    click("#s-orch-restart");
    await flush();
    expect(order).toEqual(["save", "restart"]);
    expect(a.setOrchestratorSettings).toHaveBeenCalledWith(expect.objectContaining({ prompt: "edited" }));
  });

  it("'Restart orchestrator' does not restart when saving the edits fails", async () => {
    const a = api();
    a.setOrchestratorSettings.mockRejectedValueOnce(new Error("400 bad flag"));
    mount(a);
    await flush();
    prompt().value = "edited";
    click("#s-orch-restart");
    await flush();
    expect(a.restartOrchestrator).not.toHaveBeenCalled();
    expect(status()).toContain("bad flag");
  });

  it("'Restart orchestrator' with nothing edited does not save", async () => {
    const a = api();
    mount(a);
    await flush();
    click("#s-orch-restart");
    await flush();
    expect(a.setOrchestratorSettings).not.toHaveBeenCalled();
    expect(a.restartOrchestrator).toHaveBeenCalledTimes(1);
  });

  it("stays disabled with a message when the daemon cannot be reached", async () => {
    mountOrchestratorSettings(root, {
      getApi: () => {
        throw new Error("no client");
      },
      hostLabel: "station",
      openNotes: vi.fn(),
    });
    expect(box().disabled).toBe(true);
    expect(q<HTMLButtonElement>("#s-orch-save").disabled).toBe(true);
    expect(status()).toContain("station");
  });

  it("has a place for the list of orchestrators", () => {
    mount(api());
    expect(root.querySelector("#s-orch-list")).not.toBeNull();
  });
  it("saves the New chats group with the rest, and sends none to a daemon without it", async () => {
    const a = api(saved({ chat_start: { default: { model: "opus", remote_control: "on" }, projects: {} } }));
    mount({ ...a, listProjects: vi.fn(async () => ({ projects: [{ id: "web", name: "Website" }] })) });
    await flush();
    expect(q('[data-start-row="*"] .chat-start-name').textContent).toBe("Every project");
    q<HTMLInputElement>('[data-start-row="*"] input').value = "sonnet";
    click("#s-orch-save");
    await flush();
    expect(a.setOrchestratorSettings.mock.calls[0][0].chat_start).toEqual({ default: { model: "sonnet", remote_control: "on" }, projects: {} });

    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
    const old = api();
    mount(old);
    await flush();
    prompt().value = "be brief";
    click("#s-orch-save");
    await flush();
    expect(old.setOrchestratorSettings.mock.calls[0][0]).not.toHaveProperty("chat_start");

    // Unchanged, the group is not sent: the daemon keeps what it has.
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
    const same = api(saved({ chat_start: { default: { model: "opus" }, projects: {} } }));
    mount(same);
    await flush();
    prompt().value = "be brief";
    click("#s-orch-save");
    await flush();
    expect(same.setOrchestratorSettings.mock.calls[0][0]).not.toHaveProperty("chat_start");
  });
});

describe("orchestrator settings: notes errors", () => {
  it("says so when the notes cannot be opened", async () => {
    document.body.innerHTML = "";
    const root = document.createElement("div");
    document.body.appendChild(root);
    mountOrchestratorSettings(root, {
      getApi: () => api(),
      hostLabel: "station",
      openNotes: async () => {
        throw new Error("unreachable");
      },
    });
    await flush();
    (root.querySelector("#s-orch-notes") as HTMLButtonElement).click();
    await flush();
    expect(root.querySelector(".orch-settings-status")!.textContent).toContain("unreachable");
  });
});

describe("formatClaudeArgs", () => {
  it("round-trips through the tokenizer", () => {
    const args = ["--a", "b c", `q"uote`, "back\\slash", "it's", ""];
    expect(tokenizeClaudeArgs(formatClaudeArgs(args))).toEqual(args);
  });


});
