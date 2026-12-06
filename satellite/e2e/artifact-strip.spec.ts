import { test, expect } from "@playwright/test";
import type { PaneArtifact } from "../../proto/proto";
import {
  installApp,
  mockChat as chat,
  mockProject as project,
  startMockDaemon,
  type MockDaemon,
} from "./mock-daemons";

// The artifact strip at the bottom of a Claude pane, against the stand-in
// daemons: it appears when the chat publishes, takes its height from the
// terminal, scrolls sideways, opens a chip in the browser and removes one.

const LOCAL = "local:e2e00001";
const A1 = chat("station", "alpha", "a1");
const PANE = A1.pane_id!;

function art(id: string, title: string): PaneArtifact {
  return { url: `https://claude.ai/artifact/${id}`, title, updated_at: "2026-12-06T12:00:00Z" };
}

let station: MockDaemon;
let local: MockDaemon;
test.afterEach(async () => {
  await station?.close();
  await local?.close();
});

async function open(page: import("@playwright/test").Page, artifacts: PaneArtifact[]) {
  station = await startMockDaemon({
    machine: "station",
    projects: [project("alpha", "Alpha")],
    chats: [A1],
    artifacts: { [PANE]: artifacts },
  });
  local = await startMockDaemon({ machine: LOCAL, projects: [], chats: [] });
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
}

test("a chat with no artifacts has no strip, and gets one when it publishes", async ({ page }) => {
  await open(page, []);
  const wrapper = page.locator(".pane-terminal.has-artifact-strip");
  const strip = page.locator(".artifact-strip");
  await expect(page.locator(".pane-terminal").first()).toBeVisible();
  await expect(strip).toHaveCount(0);
  const terminal = page.locator(".pane-terminal > .pane-terminal").first();
  const fullHeight = (await terminal.boundingBox())!.height;

  // The chat publishes: the next poll brings the chip.
  station.setArtifacts(PANE, [art("AAAAAAAAAAAA", "Usage dashboard")]);
  await expect(strip).toBeVisible();
  await expect(wrapper).toHaveCount(1);
  await expect(strip.locator(".artifact-chip-title")).toHaveText(["Usage dashboard"]);

  // The terminal gave up exactly the strip's height: nothing sits under it.
  const stripBox = (await strip.boundingBox())!;
  const termBox = (await terminal.boundingBox())!;
  expect(Math.round(fullHeight - termBox.height)).toBe(Math.round(stripBox.height));
  expect(termBox.y + termBox.height).toBeLessThanOrEqual(stripBox.y + 0.5);

  // A second publish goes in front; a republish of the first moves it there.
  station.setArtifacts(PANE, [art("BBBBBBBBBBBB", "Deploy plan"), art("AAAAAAAAAAAA", "Usage dashboard")]);
  await expect(strip.locator(".artifact-chip-title")).toHaveText(["Deploy plan", "Usage dashboard"]);
  await expect(strip.locator(".artifact-chip-new .artifact-chip-title")).toHaveText(["Deploy plan"]);
  station.setArtifacts(PANE, [art("AAAAAAAAAAAA", "Usage dashboard v2"), art("BBBBBBBBBBBB", "Deploy plan")]);
  await expect(strip.locator(".artifact-chip-title")).toHaveText(["Usage dashboard v2", "Deploy plan"]);

  // The chat deletes everything: the strip goes and the terminal is whole again.
  station.setArtifacts(PANE, []);
  await expect(strip).toHaveCount(0);
  await expect.poll(async () => Math.round((await terminal.boundingBox())!.height)).toBe(Math.round(fullHeight));
});

test("a chip opens its artifact in the browser", async ({ page }) => {
  await open(page, [art("AAAAAAAAAAAA", "Usage dashboard")]);
  await page.evaluate(() => {
    (window as unknown as { __opened: unknown[] }).__opened = [];
    window.open = ((...args: unknown[]) => {
      (window as unknown as { __opened: unknown[] }).__opened.push(args);
      return null;
    }) as typeof window.open;
  });
  await page.locator(".artifact-chip-open").click();
  const opened = await page.evaluate(() => (window as unknown as { __opened: unknown[] }).__opened);
  expect(opened).toEqual([["https://claude.ai/artifact/AAAAAAAAAAAA", "_blank", "noopener"]]);
});

test("the cross appears on hover without moving anything, and removes the chip", async ({ page }) => {
  await open(page, [art("BBBBBBBBBBBB", "Deploy plan"), art("AAAAAAAAAAAA", "Usage dashboard")]);
  const chips = page.locator(".artifact-chip");
  await expect(chips).toHaveCount(2);
  const first = chips.first();
  const cross = first.locator(".artifact-chip-remove");
  await expect(cross).toHaveCSS("opacity", "0");
  // Sizes and spacing, measured inside the strip (the pane itself may
  // shift when the pointer enters it).
  const measure = () =>
    page.locator(".artifact-strip").evaluate((strip) => {
      const origin = strip.getBoundingClientRect();
      return Array.from(strip.querySelectorAll(".artifact-chip")).map((chip) => {
        const r = chip.getBoundingClientRect();
        return { x: r.x - origin.x, y: r.y - origin.y, width: r.width, height: r.height };
      });
    });
  const before = await measure();
  await first.hover();
  await expect(cross).toHaveCSS("opacity", "1");
  expect(await measure()).toEqual(before);
  // The cross sits on the chip's top-right corner.
  const chipBox = (await first.boundingBox())!;
  const crossBox = (await cross.boundingBox())!;
  expect(crossBox.x + crossBox.width).toBeGreaterThan(chipBox.x + chipBox.width - 1);
  expect(crossBox.y).toBeLessThan(chipBox.y + 1);

  await cross.click();
  await expect(page.locator(".artifact-chip-title")).toHaveText(["Usage dashboard"]);
  const removal = station.requests.find((r) => r.method === "POST" && r.path.endsWith("/artifacts/remove"));
  expect(removal?.path).toBe(`/projects/alpha/panes/${PANE}/artifacts/remove`);
  expect(removal?.body).toEqual({ artifact: "https://claude.ai/artifact/BBBBBBBBBBBB" });
  // It stays gone across the next polls.
  await page.waitForTimeout(2500);
  await expect(page.locator(".artifact-chip-title")).toHaveText(["Usage dashboard"]);
});

test("more chips than fit stay on one row and scroll sideways", async ({ page }) => {
  const many = Array.from({ length: 20 }, (_, i) =>
    art(`CCCCCCCCCC${String(i).padStart(2, "0")}`, `A fairly long artifact title number ${i}`),
  );
  await open(page, many);
  const strip = page.locator(".artifact-strip");
  await expect(strip.locator(".artifact-chip")).toHaveCount(20);
  const size = await strip.evaluate((el) => ({
    scrollWidth: el.scrollWidth,
    clientWidth: el.clientWidth,
    height: el.getBoundingClientRect().height,
  }));
  expect(size.scrollWidth).toBeGreaterThan(size.clientWidth);
  expect(size.height).toBe(32);
  // Every chip is on the same row.
  const tops = await strip.locator(".artifact-chip").evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().top)));
  expect(new Set(tops).size).toBe(1);
  // A mouse wheel moves the row sideways.
  await strip.hover();
  await page.mouse.wheel(0, 300);
  await expect.poll(() => strip.evaluate((el) => el.scrollLeft)).toBeGreaterThan(0);
  const last = strip.locator(".artifact-chip").last();
  await last.scrollIntoViewIfNeeded();
  await expect(last).toBeInViewport();
});
