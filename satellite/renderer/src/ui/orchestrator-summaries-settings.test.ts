// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { OrchestratorSettings, OrchestratorSettingsUpdate, SummariesSettings } from "@proto/proto";
import { mountOrchestratorSettings, type OrchestratorSettingsApi } from "./orchestrator-settings";

const flush = async () => {
  for (let i = 0; i < 8; i++) await Promise.resolve();
};

const DEFAULTS: SummariesSettings = {
  enabled: true,
  report_quiet_seconds: 60,
  settle_quiet_minutes: 10,
  settle_cap_minutes: 30,
  real_tool_calls: 5,
  real_file_edit: true,
  real_reply_chars: 2000,
  fork_timeout_seconds: 90,
  max_forks: 2,
  summary_words: 150,
};
const RANGES = {
  report_quiet_seconds: { min: 10, max: 1800 },
  settle_quiet_minutes: { min: 1, max: 50 },
  settle_cap_minutes: { min: 5, max: 1440 },
  real_tool_calls: { min: 1, max: 200 },
  real_reply_chars: { min: 100, max: 100000 },
  fork_timeout_seconds: { min: 20, max: 600 },
  max_forks: { min: 1, max: 8 },
  summary_words: { min: 30, max: 1000 },
};

function saved(over: Partial<OrchestratorSettings> = {}): OrchestratorSettings {
  return {
    use_pane_defaults: true,
    extra_args: [],
    prompt: "",
    default_prompt: "P",
    notes_path: "/n",
    summaries: { ...DEFAULTS },
    summaries_ranges: RANGES,
    ...over,
  };
}

function api(initial = saved()) {
  return {
    getOrchestratorSettings: vi.fn(async () => initial),
    setOrchestratorSettings: vi.fn(async (b: OrchestratorSettingsUpdate) => ({ ...initial, ...b })),
    restartOrchestrator: vi.fn(async (): Promise<unknown> => ({})),
  } satisfies OrchestratorSettingsApi;
}

describe("orchestrator settings: summaries and reports", () => {
  let root: HTMLElement;
  const q = <T extends Element>(sel: string) => root.querySelector(sel) as T;
  const field = (name: string) => q<HTMLInputElement>(`[data-summaries="${name}"]`);
  const status = () => q<HTMLElement>(".orch-settings-status").textContent ?? "";

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
  });

  it("shows every limit with its value and range", async () => {
    mountOrchestratorSettings(root, { getApi: () => api(), hostLabel: "station", openNotes: vi.fn() });
    await flush();
    const group = q<HTMLElement>(".orch-summaries");
    expect(group.hidden).toBe(false);
    expect(group.textContent).toContain("Summaries and reports");
    expect(field("enabled").checked).toBe(true);
    expect(field("real_file_edit").checked).toBe(true);
    for (const [name, r] of Object.entries(RANGES)) {
      const input = field(name);
      expect(input.type).toBe("number");
      expect(input.value).toBe(String(DEFAULTS[name as keyof SummariesSettings]));
      expect(input.min).toBe(String(r.min));
      expect(input.max).toBe(String(r.max));
    }
  });

  it("saves the group with the launch settings", async () => {
    const a = api();
    mountOrchestratorSettings(root, { getApi: () => a, hostLabel: "station", openNotes: vi.fn() });
    await flush();
    field("enabled").checked = false;
    field("report_quiet_seconds").value = "120";
    field("max_forks").value = "3";
    q<HTMLButtonElement>("#s-orch-save").click();
    await flush();
    expect(a.setOrchestratorSettings).toHaveBeenCalledTimes(1);
    const body = a.setOrchestratorSettings.mock.calls[0][0];
    expect(body.summaries).toEqual({ ...DEFAULTS, enabled: false, report_quiet_seconds: 120, max_forks: 3 });
  });

  it("refuses a value outside its range without saving", async () => {
    const a = api();
    mountOrchestratorSettings(root, { getApi: () => a, hostLabel: "station", openNotes: vi.fn() });
    await flush();
    field("max_forks").value = "20";
    q<HTMLButtonElement>("#s-orch-save").click();
    await flush();
    expect(a.setOrchestratorSettings).not.toHaveBeenCalled();
    expect(status()).toContain("between 1 and 8");
  });

  it("is hidden, and left out of the save, when the daemon has no summaries", async () => {
    const a = api(saved({ summaries: undefined, summaries_ranges: undefined }));
    mountOrchestratorSettings(root, { getApi: () => a, hostLabel: "station", openNotes: vi.fn() });
    await flush();
    expect(q<HTMLElement>(".orch-summaries").hidden).toBe(true);
    q<HTMLButtonElement>("#s-orch-save").click();
    await flush();
    expect(a.setOrchestratorSettings.mock.calls[0][0].summaries).toBeUndefined();
  });
});
