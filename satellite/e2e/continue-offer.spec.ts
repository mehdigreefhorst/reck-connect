import { test, expect } from "@playwright/test";
import {
  installApp,
  mockChat as chat,
  mockProject as project,
  startMockDaemon,
  type MockDaemon,
} from "./mock-daemons";

// A resumed chat that was cut off mid-turn offers Continue on its pane
// (phase 7). Nothing reaches the chat until the click; typing drops it.

const LOCAL = "local:e2e00001";
const A1 = chat("station", "alpha", "a1");
const PANE = A1.pane_id!;

let station: MockDaemon;
let local: MockDaemon;
test.afterEach(async () => {
  await station?.close();
  await local?.close();
});

async function open(page: import("@playwright/test").Page, offered: boolean) {
  station = await startMockDaemon({
    machine: "station",
    projects: [project("alpha", "Alpha")],
    chats: [A1],
    continueOffered: offered ? [PANE] : [],
    paneReplay: "earlier output\r\n— resumed after a restart at 14:03 —\r\n",
  });
  local = await startMockDaemon({ machine: LOCAL, projects: [], chats: [] });
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
  await expect(page.locator(".pane-terminal").first()).toBeVisible();
}

const continueCalls = (d: MockDaemon, method: string) =>
  d.requests.filter((r) => r.method === method && r.path.endsWith(`/panes/${PANE}/continue`));

test("Continue is offered, sends nothing until clicked, and goes once clicked", async ({ page }) => {
  await open(page, true);
  const banner = page.locator(".pane-continue-banner");
  await expect(banner).toBeVisible();
  await expect(banner).toContainText("cut off mid-reply");
  // The shared button styles, not a parallel button.
  const btn = banner.locator("button.pane-continue-continue");
  await expect(btn).toHaveClass(/\bbtn\b/);
  await expect(btn).toHaveClass(/\bbtn-primary\b/);
  await page.waitForTimeout(500);
  expect(continueCalls(station, "POST")).toHaveLength(0);
  expect(station.paneInputs.join("")).not.toContain("Continue");

  await btn.click();
  await expect(banner).toHaveCount(0);
  await expect.poll(() => continueCalls(station, "POST").length).toBe(1);
  // The daemon types the prompt; the satellite writes nothing itself.
  expect(station.paneInputs.join("")).not.toContain("Continue");
  // Later polls (offer gone on the daemon) keep it away.
  await page.waitForTimeout(1500);
  await expect(banner).toHaveCount(0);
});

test("typing into the pane drops the offer without a Continue", async ({ page }) => {
  await open(page, true);
  const banner = page.locator(".pane-continue-banner");
  await expect(banner).toBeVisible();
  await page.locator(".pane-terminal .xterm").first().click();
  await page.keyboard.type("h");
  await expect(banner).toHaveCount(0);
  expect(continueCalls(station, "POST")).toHaveLength(0);
  await page.waitForTimeout(1500);
  await expect(banner).toHaveCount(0);
});

test("Dismiss drops it; a chat that was not mid-turn shows none", async ({ page }) => {
  await open(page, true);
  await page.locator(".pane-continue-dismiss").click();
  await expect(page.locator(".pane-continue-banner")).toHaveCount(0);
  await expect.poll(() => continueCalls(station, "DELETE").length).toBe(1);
  expect(continueCalls(station, "POST")).toHaveLength(0);

  await station.close();
  await local.close();
  await open(page, false);
  await page.waitForTimeout(1000);
  await expect(page.locator(".pane-continue-banner")).toHaveCount(0);
});
