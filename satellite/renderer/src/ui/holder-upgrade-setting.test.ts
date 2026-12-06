// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { HolderUpgradeSettings, HolderUpgradeSettingsUpdate } from "@proto/proto";
import {
  mountHolderUpgradeSetting,
  mountHolderUpgradeSettings,
  type HolderUpgradeApi,
} from "./holder-upgrade-setting";

const flush = async () => {
  for (let i = 0; i < 6; i++) await Promise.resolve();
};

const base: HolderUpgradeSettings = {
  available: true,
  enabled: true,
  idle_minutes: 30,
  orchestrator_idle_minutes: 120,
  gap_minutes: 5,
};

function api(over: Partial<HolderUpgradeSettings> = {}, fail = false): HolderUpgradeApi {
  let current = { ...base, ...over };
  return {
    getHolderUpgradeSettings: vi.fn(async () => ({ ...current })),
    updateHolderUpgradeSettings: vi.fn(async (u: HolderUpgradeSettingsUpdate) => {
      if (fail) throw new Error("boom");
      current = { ...current, ...u };
      return { ...current };
    }),
  };
}

describe("holder upgrade setting", () => {
  let root: HTMLElement;
  const box = () => root.querySelector("input[type=checkbox]") as HTMLInputElement;
  const field = (cls: string) => root.querySelector(`input.${cls}`) as HTMLInputElement;
  const hint = () => (root.querySelector(".holder-upgrade-hint") as HTMLElement).textContent ?? "";
  const err = () => (root.querySelector(".holder-upgrade-error") as HTMLElement).textContent ?? "";
  const change = (el: HTMLInputElement, v: string) => {
    el.value = v;
    el.dispatchEvent(new Event("change"));
  };

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
  });

  it("shows the daemon's values once it answers", async () => {
    mountHolderUpgradeSetting(root, () => api(), "station");
    expect(box().disabled).toBe(true);
    await flush();
    expect(box().disabled).toBe(false);
    expect(box().checked).toBe(true);
    expect(field("holder-upgrade-idle").value).toBe("30");
    expect(field("holder-upgrade-orch-idle").value).toBe("120");
    expect(field("holder-upgrade-gap").value).toBe("5");
    expect(hint()).toContain("station");
    // Says what a misjudged sleep costs (review): the chat's commands end.
    expect(root.querySelector(".holder-upgrade-default")?.textContent).toContain("would end");
  });

  it("says in one line that it is off by default and why", async () => {
    mountHolderUpgradeSetting(root, () => api({ enabled: false }), "station");
    await flush();
    expect(box().checked).toBe(false);
    const line = root.querySelector(".holder-upgrade-default")?.textContent ?? "";
    expect(line).toContain("Off by default");
    expect(line).toContain("only moves idle chats");
    expect(line).toContain("misjudge");
  });

  it("says when upgrades are paused after a failed wake", async () => {
    mountHolderUpgradeSetting(root, () => api({ paused: "a wake could not start a holder of build v9" }), "station");
    await flush();
    expect(root.querySelector(".holder-upgrade-paused")?.textContent).toContain("build v9");
  });

  it("shows no pause note when not paused", async () => {
    mountHolderUpgradeSetting(root, () => api(), "station");
    await flush();
    expect((root.querySelector(".holder-upgrade-paused") as HTMLElement).hidden).toBe(true);
  });

  it("applies a change at once", async () => {
    const a = api();
    mountHolderUpgradeSetting(root, () => a, "station");
    await flush();
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    await flush();
    expect(a.updateHolderUpgradeSettings).toHaveBeenCalledWith({ enabled: false });
    change(field("holder-upgrade-idle"), "45");
    await flush();
    expect(a.updateHolderUpgradeSettings).toHaveBeenLastCalledWith({ idle_minutes: 45 });
    change(field("holder-upgrade-orch-idle"), "0");
    await flush();
    expect(a.updateHolderUpgradeSettings).toHaveBeenLastCalledWith({ orchestrator_idle_minutes: 0 });
  });

  it("rejects values out of range without calling the daemon", async () => {
    const a = api();
    mountHolderUpgradeSetting(root, () => a, "station");
    await flush();
    change(field("holder-upgrade-idle"), "2");
    change(field("holder-upgrade-orch-idle"), "10");
    change(field("holder-upgrade-gap"), "x");
    await flush();
    expect(a.updateHolderUpgradeSettings).not.toHaveBeenCalled();
    expect(err()).toMatch(/1 to 240/);
    expect(field("holder-upgrade-idle").value).toBe("30");
    expect(field("holder-upgrade-gap").value).toBe("5");
  });

  it("keeps the controls disabled where chats have no holders (the Mac)", async () => {
    mountHolderUpgradeSetting(root, () => api({ available: false, note: "chats on this machine don't run in pane holders" }), "local");
    await flush();
    expect(box().disabled).toBe(true);
    expect(field("holder-upgrade-idle").disabled).toBe(true);
    expect(hint()).toContain("don't run in pane holders");
  });

  it("says so when the daemon is unreachable or too old", async () => {
    mountHolderUpgradeSetting(
      root,
      () => ({ getHolderUpgradeSettings: async () => Promise.reject(new Error("404")), updateHolderUpgradeSettings: vi.fn() }),
      "station",
    );
    await flush();
    expect(box().disabled).toBe(true);
    expect(hint()).toContain("needs updating");
  });

  it("restores the value when the daemon refuses", async () => {
    mountHolderUpgradeSetting(root, () => api({}, true), "station");
    await flush();
    change(field("holder-upgrade-gap"), "10");
    await flush();
    await flush();
    expect(field("holder-upgrade-gap").value).toBe("5");
    expect(err()).toContain("Could not change");
  });

  it("mounts one block per host", async () => {
    mountHolderUpgradeSettings(root, ["station", "local"], () => api());
    await flush();
    expect(root.querySelectorAll(".holder-upgrade-host").length).toBe(2);
    expect(root.querySelector("#s-holder-upgrade-station")).not.toBeNull();
    expect(root.querySelector("#s-holder-upgrade-local")).not.toBeNull();
  });
});
