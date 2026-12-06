import { afterEach, describe, expect, it, vi } from "vitest";

// #312: the browser tests' Vite dev server inherits process.env from the
// Playwright config. Like vitest.config.ts, that config seeds the station
// root, so the renderer boots in a shell that never sourced satellite.env.
describe("playwright.config.ts", () => {
  const saved = { a: process.env.RECK_STATION_ROOT, b: process.env.VITE_RECK_STATION_ROOT };
  const put = (name: string, v: string | undefined) => {
    if (v === undefined) delete process.env[name];
    else process.env[name] = v;
  };
  afterEach(() => {
    put("RECK_STATION_ROOT", saved.a);
    put("VITE_RECK_STATION_ROOT", saved.b);
    vi.resetModules();
  });

  it("seeds the station root when the shell has none", async () => {
    delete process.env.RECK_STATION_ROOT;
    delete process.env.VITE_RECK_STATION_ROOT;
    vi.resetModules();
    await import("../playwright.config");
    expect(process.env.VITE_RECK_STATION_ROOT).toBeTruthy();
    expect(process.env.RECK_STATION_ROOT).toBeTruthy();
  });

  it("keeps a value the developer set", async () => {
    process.env.VITE_RECK_STATION_ROOT = "/Users/me/projects";
    vi.resetModules();
    await import("../playwright.config");
    expect(process.env.VITE_RECK_STATION_ROOT).toBe("/Users/me/projects");
  });
});
