// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { HibernationSettings, HibernationSettingsUpdate } from "@proto/proto";
import {
  mountHibernationSetting,
  mountHibernationSettings,
  type HibernationApi,
} from "./hibernation-setting";

const flush = async () => {
  for (let i = 0; i < 6; i++) await Promise.resolve();
};

const base: HibernationSettings = {
  enabled: false,
  available: true,
  after_seconds: 4500,
  floor_percent: 25,
  budget_mb: 0,
};

function api(over: Partial<HibernationApi> = {}): HibernationApi {
  let current = { ...base };
  return {
    getHibernationSettings: vi.fn(async () => ({ ...current })),
    updateHibernationSettings: vi.fn(async (u: HibernationSettingsUpdate) => {
      current = { ...current, ...u };
      return { ...current };
    }),
    ...over,
  };
}

describe("hibernation setting", () => {
  let root: HTMLElement;
  const box = () => root.querySelector("input[type=checkbox]") as HTMLInputElement;
  const floor = () => root.querySelector("input.hibernation-floor") as HTMLInputElement;
  const budget = () => root.querySelector("input.hibernation-budget") as HTMLInputElement;
  const fieldErr = () => (root.querySelector(".hibernation-limits-error") as HTMLElement).textContent ?? "";
  const change = (el: HTMLInputElement, v: string) => {
    el.value = v;
    el.dispatchEvent(new Event("change"));
  };
  const hint = () => (root.querySelector(".hibernation-hint") as HTMLElement).textContent ?? "";

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
  });

  it("starts unchecked and disabled until the daemon answers, then shows its value", async () => {
    mountHibernationSetting(root, () => api(), "station");
    expect(box().checked).toBe(false);
    expect(box().disabled).toBe(true);
    await flush();
    expect(box().disabled).toBe(false);
    expect(box().checked).toBe(false);
    expect(hint()).toContain(
      "Chats sleep when free memory drops below the floor or chats use more than the budget, longest idle first.",
    );
    expect(hint()).toContain("station");
  });

  it("shows on when the daemon has it on", async () => {
    mountHibernationSetting(
      root,
      () => api({ getHibernationSettings: async () => ({ ...base, enabled: true }) }),
      "station",
    );
    await flush();
    expect(box().checked).toBe(true);
  });

  it("ticking it switches the daemon setting on at once", async () => {
    const a = api();
    mountHibernationSetting(root, () => a, "station");
    await flush();
    box().checked = true;
    box().dispatchEvent(new Event("change"));
    await flush();
    expect(a.updateHibernationSettings).toHaveBeenCalledWith({ enabled: true });
    expect(box().checked).toBe(true);
  });

  it("puts the box back and says so when the change fails", async () => {
    const a = api({
      updateHibernationSettings: vi.fn(async () => {
        throw new Error("boom");
      }),
    });
    mountHibernationSetting(root, () => a, "station");
    await flush();
    box().checked = true;
    box().dispatchEvent(new Event("change"));
    await flush();
    expect(box().checked).toBe(false);
    expect(hint()).toContain("Could not change");
  });

  it("stays disabled with an explanation when the daemon cannot hibernate", async () => {
    mountHibernationSetting(
      root,
      () => api({ getHibernationSettings: async () => ({ ...base, available: false, after_seconds: 0 }) }),
      "local",
    );
    await flush();
    expect(box().disabled).toBe(true);
    expect(hint()).toContain("cannot put chats to sleep");
    expect(floor().disabled).toBe(true);
    expect(budget().disabled).toBe(true);
  });

  it("stays disabled when the daemon is unreachable or too old", async () => {
    mountHibernationSetting(
      root,
      () =>
        api({
          getHibernationSettings: async () => {
            throw new Error("404");
          },
        }),
      "station",
    );
    await flush();
    expect(box().disabled).toBe(true);
    expect(hint()).toContain("not available");
  });

  it("stays disabled when no daemon client exists yet", async () => {
    mountHibernationSetting(
      root,
      () => {
        throw new Error("registry not initialised");
      },
      "local",
    );
    await flush();
    expect(box().disabled).toBe(true);
  });

  it("shows the daemon's floor and budget", async () => {
    mountHibernationSetting(
      root,
      () => api({ getHibernationSettings: async () => ({ ...base, floor_percent: 30, budget_mb: 4096 }) }),
      "station",
    );
    expect(floor().disabled).toBe(true);
    await flush();
    expect(floor().value).toBe("30");
    expect(budget().value).toBe("4096");
    expect(floor().disabled).toBe(false);
    expect(budget().disabled).toBe(false);
  });

  it("saves a changed floor and budget to the daemon at once", async () => {
    const a = api();
    mountHibernationSetting(root, () => a, "station");
    await flush();
    change(floor(), "35");
    await flush();
    expect(a.updateHibernationSettings).toHaveBeenCalledWith({ enabled: false, floor_percent: 35 });
    change(budget(), "2048");
    await flush();
    expect(a.updateHibernationSettings).toHaveBeenCalledWith({ enabled: false, budget_mb: 2048 });
    expect(budget().value).toBe("2048");
    expect(fieldErr()).toBe("");
  });

  it("refuses out-of-range values without asking the daemon", async () => {
    const a = api();
    mountHibernationSetting(root, () => a, "station");
    await flush();
    for (const v of ["9", "61", "abc", ""]) {
      change(floor(), v);
      await flush();
      expect(fieldErr()).toContain("10");
      expect(floor().value).toBe("25");
    }
    for (const v of ["100", "65537", "-1"]) {
      change(budget(), v);
      await flush();
      expect(fieldErr()).toContain("512");
      expect(budget().value).toBe("0");
    }
    expect(a.updateHibernationSettings).not.toHaveBeenCalled();
  });

  it("puts a field back when the daemon refuses it", async () => {
    const a = api({
      updateHibernationSettings: vi.fn(async () => {
        throw new Error("400");
      }),
    });
    mountHibernationSetting(root, () => a, "station");
    await flush();
    change(floor(), "40");
    await flush();
    expect(floor().value).toBe("25");
    expect(fieldErr()).toContain("Could not");
  });

  it("mounts one block per host, each talking to its own daemon", async () => {
    const station = api({ getHibernationSettings: async () => ({ ...base, floor_percent: 20 }) });
    const local = api({ getHibernationSettings: async () => ({ ...base, floor_percent: 40 }) });
    mountHibernationSettings(root, ["station", "local"], (h) => (h === "station" ? station : local));
    await flush();
    const floors = Array.from(root.querySelectorAll("input.hibernation-floor")) as HTMLInputElement[];
    expect(floors.map((f) => f.value)).toEqual(["20", "40"]);
    expect(root.textContent).toContain("station");
    expect(root.textContent).toContain("local");
    const ids = Array.from(root.querySelectorAll("input")).map((i) => i.id);
    expect(new Set(ids).size).toBe(ids.length);
    floors[1].value = "45";
    floors[1].dispatchEvent(new Event("change"));
    await flush();
    expect(local.updateHibernationSettings).toHaveBeenCalledWith({ enabled: false, floor_percent: 45 });
    expect(station.updateHibernationSettings).not.toHaveBeenCalled();
  });

  // An older daemon ignores the limits and reads a missing `enabled` as
  // false, so every limit change carries the current on/off value.
  it("sends the current on/off value with every limit change", async () => {
    const a = api({ getHibernationSettings: async () => ({ ...base, enabled: true }) });
    mountHibernationSetting(root, () => a, "station");
    await flush();
    change(floor(), "30");
    await flush();
    expect(a.updateHibernationSettings).toHaveBeenCalledWith({ enabled: true, floor_percent: 30 });
  });

  it("disables the limits and asks for a daemon update when the daemon predates them", async () => {
    const old = { enabled: true, available: true, after_seconds: 4500 } as unknown as HibernationSettings;
    const a = api({
      getHibernationSettings: async () => old,
      updateHibernationSettings: vi.fn(async (u: HibernationSettingsUpdate) => ({ ...old, enabled: !!u.enabled })),
    });
    mountHibernationSetting(root, () => a, "local");
    await flush();
    expect(box().disabled).toBe(false);
    expect(box().checked).toBe(true);
    expect(floor().disabled).toBe(true);
    expect(budget().disabled).toBe(true);
    expect(floor().value).not.toContain("undefined");
    expect(budget().value).not.toContain("undefined");
    expect(fieldErr()).toContain("update the daemon on this machine");
    // Toggling still works, and leaves the limit fields disabled.
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    await flush();
    expect(a.updateHibernationSettings).toHaveBeenCalledWith({ enabled: false });
    expect(floor().disabled).toBe(true);
  });

  // The settings card gives every label a top and bottom margin; the two
  // limit rows must not inherit it, and the error line takes no room
  // until there is an error.
  it("keeps the floor and budget rows together and the error line collapsed", async () => {
    mountHibernationSetting(root, () => api(), "station");
    await flush();
    const rows = Array.from(root.querySelectorAll(".hibernation-limits label")) as HTMLElement[];
    expect(rows).toHaveLength(2);
    for (const r of rows) expect(r.style.margin).toBe("0px");
    const err = root.querySelector(".hibernation-limits-error") as HTMLElement;
    expect(err.hidden).toBe(true);
    change(floor(), "99");
    await flush();
    expect(err.hidden).toBe(false);
    change(floor(), "30");
    await flush();
    expect(err.hidden).toBe(true);
  });
});
