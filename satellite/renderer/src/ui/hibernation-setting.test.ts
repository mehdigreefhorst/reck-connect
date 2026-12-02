// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import { mountHibernationSetting, type HibernationApi } from "./hibernation-setting";

const flush = async () => {
  for (let i = 0; i < 6; i++) await Promise.resolve();
};

function api(over: Partial<HibernationApi> = {}): HibernationApi {
  return {
    getHibernationSettings: vi.fn(async () => ({ enabled: false, available: true, after_seconds: 4500 })),
    setHibernationEnabled: vi.fn(async (enabled: boolean) => ({ enabled, available: true, after_seconds: 4500 })),
    ...over,
  };
}

describe("hibernation setting", () => {
  let root: HTMLElement;
  const box = () => root.querySelector("input[type=checkbox]") as HTMLInputElement;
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
    expect(hint()).toContain("75 minutes");
    expect(hint()).toContain("station");
  });

  it("shows on when the daemon has it on", async () => {
    mountHibernationSetting(
      root,
      () => api({ getHibernationSettings: async () => ({ enabled: true, available: true, after_seconds: 4500 }) }),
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
    expect(a.setHibernationEnabled).toHaveBeenCalledWith(true);
    expect(box().checked).toBe(true);
  });

  it("puts the box back and says so when the change fails", async () => {
    const a = api({
      setHibernationEnabled: vi.fn(async () => {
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
      () => api({ getHibernationSettings: async () => ({ enabled: false, available: false, after_seconds: 0 }) }),
      "local",
    );
    await flush();
    expect(box().disabled).toBe(true);
    expect(hint()).toContain("--hibernate-after=0");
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
});
