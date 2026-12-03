import { test, expect } from "@playwright/test";
import { installApp, mockChat as chat, mockProject as project, startMockDaemon, type MockDaemon } from "./mock-daemons";

const LOCAL = "local:e2e00001";
let station: MockDaemon;
let local: MockDaemon;
test.beforeEach(async () => {
  // The local daemon mirrors the station's projects (the satellite pushes
  // the catalogue to it), so both mocks serve the same project ids.
  const projects = [project("alpha", "Alpha"), project("beta", "Beta")];
  station = await startMockDaemon({ machine: "station", projects, chats: [chat("station", "alpha", "a1")] });
  local = await startMockDaemon({ machine: LOCAL, projects, chats: [chat(LOCAL, "beta", "n1")] });
});
test.afterEach(async () => {
  await station.close();
  await local.close();
});

test("the satellite boots against two mock daemons with both hosts connected", async ({ page }) => {
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
  await expect(page.locator(".rail")).toContainText("Beta");
  await expect(page.locator(".rail-orchestrate")).toBeVisible();
  // Both daemons were reached, and the satellite named its local daemon
  // on the station's orchestrator channel.
  await expect.poll(() => local.requests.some((r) => r.path === "/projects")).toBe(true);
  await expect.poll(() => station.channelMessages).toContainEqual({ type: "hello", machine: LOCAL });
  expect([...station.unhandled, ...local.unhandled].map((r) => `${r.method} ${r.path}`)).toEqual([]);
});
