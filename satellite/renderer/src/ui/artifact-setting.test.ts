// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { ArtifactSettings, ArtifactSettingsUpdate } from "@proto/proto";
import {
  ORCHESTRATOR_ARTIFACT_LIMIT,
  mountArtifactSetting,
  mountArtifactSettings,
  parseArtifactMax,
  type ArtifactSettingsApi,
} from "./artifact-setting";

const flush = async () => {
  for (let i = 0; i < 6; i++) await Promise.resolve();
};

function api(over: Partial<ArtifactSettingsApi> = {}): ArtifactSettingsApi {
  let current: ArtifactSettings = { max_per_chat: 20, max_per_orchestrator: 50 };
  return {
    getArtifactSettings: vi.fn(async () => ({ ...current })),
    updateArtifactSettings: vi.fn(async (s: ArtifactSettingsUpdate) => {
      current = { ...current, ...s };
      return { ...current };
    }),
    ...over,
  };
}

describe("artifact setting", () => {
  let root: HTMLElement;
  const input = () => root.querySelector("input.artifact-max") as HTMLInputElement;
  const hint = () => (root.querySelector(".artifact-max-hint") as HTMLElement).textContent ?? "";
  const change = (v: string) => {
    input().value = v;
    input().dispatchEvent(new Event("change"));
  };

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  it("shows the daemon's value and enables the field once it is known", async () => {
    mountArtifactSetting(root, () => api(), "station");
    expect(input().disabled).toBe(true);
    await flush();
    expect(input().value).toBe("20");
    expect(input().disabled).toBe(false);
    expect(hint()).toContain("station daemon");
  });

  it("applies a valid change to the daemon at once", async () => {
    const a = api();
    mountArtifactSetting(root, () => a, "station");
    await flush();
    change("7");
    await flush();
    expect(a.updateArtifactSettings).toHaveBeenCalledWith({ max_per_chat: 7 });
    expect(input().value).toBe("7");
    expect(input().disabled).toBe(false);
  });

  it("refuses a value out of range without calling the daemon", async () => {
    const a = api();
    mountArtifactSetting(root, () => a, "station");
    await flush();
    for (const bad of ["0", "101", "abc", "", "2.5", "-3"]) {
      change(bad);
      expect(input().value).toBe("20");
      expect(hint()).toContain("1 to 100");
    }
    expect(a.updateArtifactSettings).not.toHaveBeenCalled();
  });

  it("puts the old value back when the daemon refuses", async () => {
    const a = api({
      updateArtifactSettings: vi.fn(async () => {
        throw new Error("500");
      }),
    });
    mountArtifactSetting(root, () => a, "station");
    await flush();
    change("9");
    await flush();
    expect(input().value).toBe("20");
    expect(hint()).toContain("Could not change");
    expect(input().disabled).toBe(false);
  });

  it("stays disabled when the daemon cannot be reached or there is no client", async () => {
    mountArtifactSetting(
      root,
      () =>
        api({
          getArtifactSettings: vi.fn(async () => {
            throw new Error("404");
          }),
        }),
      "local",
    );
    await flush();
    expect(input().disabled).toBe(true);
    expect(hint()).toContain("Not available on the local daemon");
    mountArtifactSetting(
      root,
      () => {
        throw new Error("no client");
      },
      "local",
    );
    expect(input().disabled).toBe(true);
    expect(hint()).toContain("not connected yet");
  });

  it("renders one block per host", async () => {
    mountArtifactSettings(root, ["station", "local"], () => api());
    await flush();
    const blocks = root.querySelectorAll<HTMLElement>(".artifact-setting-host");
    expect(Array.from(blocks).map((b) => b.dataset.host)).toEqual(["station", "local"]);
    expect(root.querySelectorAll("input.artifact-max")).toHaveLength(2);
  });
});

describe("the orchestrator strip's limit", () => {
  let root: HTMLElement;
  const input = () => root.querySelector("input.artifact-orch-max") as HTMLInputElement;
  const hint = () => (root.querySelector(".artifact-orch-max-hint") as HTMLElement).textContent ?? "";
  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
  });

  it("edits only its own field, allows up to 200 and reports the saved value", async () => {
    const a = api();
    const saved = vi.fn();
    mountArtifactSetting(root, () => a, "station", ORCHESTRATOR_ARTIFACT_LIMIT, saved);
    await flush();
    expect(input().value).toBe("50");
    expect(hint()).toContain("orchestrator");
    input().value = "150";
    input().dispatchEvent(new Event("change"));
    await flush();
    expect(a.updateArtifactSettings).toHaveBeenCalledWith({ max_per_orchestrator: 150 });
    expect(saved).toHaveBeenCalledWith({ max_per_chat: 20, max_per_orchestrator: 150 });
    input().value = "201";
    input().dispatchEvent(new Event("change"));
    expect(hint()).toContain("1 to 200");
    expect(input().value).toBe("150");
  });

  it("says so when the daemon predates the limit", async () => {
    mountArtifactSetting(
      root,
      () => api({ getArtifactSettings: vi.fn(async () => ({ max_per_chat: 20 }) as ArtifactSettings) }),
      "station",
      ORCHESTRATOR_ARTIFACT_LIMIT,
    );
    await flush();
    expect(input().disabled).toBe(true);
    expect(hint()).toContain("needs updating");
  });
});

describe("parseArtifactMax", () => {
  it("accepts whole numbers from 1 to 100", () => {
    expect(parseArtifactMax("1")).toBe(1);
    expect(parseArtifactMax(" 100 ")).toBe(100);
    expect(parseArtifactMax("0")).toBeNull();
    expect(parseArtifactMax("101")).toBeNull();
    expect(parseArtifactMax("1e2")).toBeNull();
  });
});
