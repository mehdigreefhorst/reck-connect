import { test, expect, type Page } from "@playwright/test";
import path from "node:path";
import type { PaneArtifact } from "../../proto/proto";
import { launchApp, type LaunchedApp } from "./harness";
import { ORCH_PANE, mockChat, mockProject, startMockDaemon, type MockDaemon } from "../e2e/mock-daemons";

// The artifact strip in the real app: the main process, its link handling
// and a real popout window, against the stand-in daemons. The browser e2e
// (e2e/artifact-strip.spec.ts) covers the renderer alone.
//
// RECK_E2E_SHOTS=<dir> saves a screenshot of each state for a visual check.

const A1 = mockChat("station", "alpha", "a1");
const N1 = mockChat("local:e2e00001", "beta", "n1");
const PANE = A1.pane_id!;
const SHOTS = process.env.RECK_E2E_SHOTS;

function art(id: string, title: string): PaneArtifact {
  return { url: `https://claude.ai/artifact/${id}`, title, updated_at: "2026-12-06T12:00:00Z" };
}

const THREE = [
  art("AAAAAAAAAAAA", "Q4 usage dashboard"),
  art("BBBBBBBBBBBB", "Deploy plan"),
  art("CCCCCCCCCCCC", "Artifact chip strip: decisions"),
];

let launched: LaunchedApp | undefined;
let station: MockDaemon;
let local: MockDaemon;
test.afterEach(async () => {
  await launched?.close();
  launched = undefined;
  await station?.close();
  await local?.close();
});

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: path.join(SHOTS, `${name}.png`) });
}

/** The app, configured against the mocks, showing the Alpha chat. */
async function openApp(
  artifacts: PaneArtifact[],
  more: { orch?: PaneArtifact[]; mac?: PaneArtifact[] } = {},
): Promise<Page> {
  station = await startMockDaemon({
    machine: "station",
    projects: [mockProject("alpha", "Alpha"), mockProject("beta", "Beta")],
    chats: [A1],
    artifacts: { [PANE]: artifacts, ...(more.orch ? { [ORCH_PANE]: more.orch } : {}) },
  });
  local = await startMockDaemon({
    machine: "local:e2e00001",
    projects: [mockProject("alpha", "Alpha"), mockProject("beta", "Beta")],
    chats: more.mac ? [N1] : [],
    artifacts: more.mac ? { [N1.pane_id!]: more.mac } : {},
  });
  launched = await launchApp();
  const w = launched.window;
  await expect(w.locator(".settings-card")).toBeVisible({ timeout: 15_000 });
  await w.evaluate(
    async (a) => {
      const api = (window as unknown as { reckAPI: { config: { set(k: string, v: unknown): Promise<unknown> } } }).reckAPI;
      await api.config.set("station.token", "e2e-station");
      await api.config.set("settings", {
        station: { enabled: true, url: a.stationUrl, token: "" },
        local: { enabled: true, port: a.localPort, autoStart: false },
      });
    },
    { stationUrl: station.url, localPort: local.port },
  );
  await w.reload();
  await expect(w.locator(".rail")).toContainText("Alpha", { timeout: 15_000 });
  // Links leave through the main process; record them instead of opening a browser.
  await launched.app.evaluate(({ shell }) => {
    const g = globalThis as unknown as { __opened: string[] };
    g.__opened = [];
    shell.openExternal = async (url: string) => {
      g.__opened.push(url);
    };
  });
  return w;
}

const opened = () =>
  launched!.app.evaluate(() => (globalThis as unknown as { __opened: string[] }).__opened);

test("the strip shows a chat's artifacts, opens one through the main process and removes one", async () => {
  const w = await openApp(THREE);
  const strip = w.locator(".artifact-strip");
  await expect(strip).toBeVisible({ timeout: 15_000 });
  await expect(strip.locator(".artifact-chip-title")).toHaveText(THREE.map((a) => a.title));
  await shot(w, "01-strip");

  // It sits on the pane's bottom edge, and the terminal ends above it.
  const pane = w.locator(".pane-terminal.has-artifact-strip").first();
  const paneBox = (await pane.boundingBox())!;
  const stripBox = (await strip.boundingBox())!;
  expect(Math.abs(stripBox.y + stripBox.height - (paneBox.y + paneBox.height))).toBeLessThan(1.5);
  const term = pane.locator("> .pane-terminal");
  const termBox = (await term.boundingBox())!;
  expect(termBox.y + termBox.height).toBeLessThanOrEqual(stripBox.y + 0.5);

  // Hover: the cross shows on the corner, and the chip keeps its size and place.
  const chip = strip.locator(".artifact-chip").nth(1);
  const before = (await chip.boundingBox())!;
  const cross = chip.locator(".artifact-chip-remove");
  await expect(cross).toHaveCSS("opacity", "0");
  await chip.hover();
  await expect(cross).toHaveCSS("opacity", "1");
  const after = (await chip.boundingBox())!;
  expect(after.width).toBeCloseTo(before.width, 0);
  expect(after.height).toBeCloseTo(before.height, 0);
  expect(after.x - (await strip.boundingBox())!.x).toBeCloseTo(before.x - stripBox.x, 0);
  const crossBox = (await cross.boundingBox())!;
  expect(crossBox.x + crossBox.width).toBeGreaterThan(after.x + after.width - 4);
  expect(crossBox.y).toBeLessThan(after.y + 4);
  await shot(w, "02-hover");

  // A click opens it in the browser, through the main process's allowlist.
  await chip.locator(".artifact-chip-open").click();
  await expect.poll(opened).toEqual([THREE[1].url]);

  // The cross takes it off the strip, and the daemon is told.
  await chip.hover();
  await cross.click();
  await expect(strip.locator(".artifact-chip-title")).toHaveText([THREE[0].title, THREE[2].title]);
  expect(
    station.requests.some((r) => r.method === "POST" && r.path.endsWith(`/panes/${PANE}/artifacts/remove`)),
  ).toBe(true);
  // A poll later it is still gone (no flicker back).
  await w.waitForTimeout(2500);
  await expect(strip.locator(".artifact-chip-title")).toHaveText([THREE[0].title, THREE[2].title]);
  expect(await opened()).toEqual([THREE[1].url]);
  await shot(w, "03-removed");
});

test("many artifacts stay on one row that scrolls sideways", async () => {
  const many = Array.from({ length: 14 }, (_, i) =>
    art(`MANY${String(i).padStart(8, "0")}`, `Artifact number ${i + 1} with a longer title`),
  );
  const w = await openApp(many);
  const strip = w.locator(".artifact-strip");
  await expect(strip.locator(".artifact-chip")).toHaveCount(14, { timeout: 15_000 });
  const tops = await strip.locator(".artifact-chip").evaluateAll((els) => els.map((e) => e.getBoundingClientRect().top));
  expect(new Set(tops.map(Math.round)).size).toBe(1);
  const m = await strip.evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth }));
  expect(m.sw).toBeGreaterThan(m.cw);
  // The edge with more past it fades: only the right one at the start.
  await expect(strip).toHaveClass(/artifact-strip-more-right/);
  await expect(strip).not.toHaveClass(/artifact-strip-more-left/);
  await shot(w, "04-many");
  // A vertical wheel over the strip scrolls it sideways.
  await strip.hover();
  await w.mouse.wheel(0, 400);
  await expect.poll(() => strip.evaluate((el) => el.scrollLeft)).toBeGreaterThan(0);
  await expect(strip).toHaveClass(/artifact-strip-more-left/);
  await expect(strip).toHaveClass(/artifact-strip-more-right/);
  await w.mouse.move(5, 5); // away, so no chip is hovered in the picture
  await shot(w, "05-many-scrolled");
  // At the far end only the left edge fades.
  await strip.evaluate((el) => (el.scrollLeft = el.scrollWidth));
  await expect(strip).not.toHaveClass(/artifact-strip-more-right/);
  await expect(strip).toHaveClass(/artifact-strip-more-left/);
});

test("a chat without artifacts has no strip, and one appears when it publishes", async () => {
  const w = await openApp([]);
  await expect(w.locator(".pane-terminal").first()).toBeVisible({ timeout: 15_000 });
  await w.waitForTimeout(2500);
  await expect(w.locator(".artifact-strip")).toHaveCount(0);
  await shot(w, "06-no-strip");
  station.setArtifacts(PANE, [THREE[0]]);
  await expect(w.locator(".artifact-strip .artifact-chip-title")).toHaveText([THREE[0].title], { timeout: 5_000 });
  await shot(w, "07-first-chip");
});

test("a popped-out pane has the same strip", async () => {
  const w = await openApp(THREE);
  await expect(w.locator(".artifact-strip")).toBeVisible({ timeout: 15_000 });
  const popoutPromise = launched!.app.waitForEvent("window");
  await w.locator('[data-act="detach"]').first().click();
  const popout = await popoutPromise;
  await popout.waitForLoadState("domcontentloaded");
  const strip = popout.locator(".artifact-strip");
  await expect(strip.locator(".artifact-chip-title")).toHaveText(THREE.map((a) => a.title), { timeout: 15_000 });
  const body = popout.locator(".has-artifact-strip");
  await expect(body).toHaveCount(1);
  if (SHOTS) await popout.screenshot({ path: path.join(SHOTS, "08-popout.png") });
  await strip.locator(".artifact-chip-open").first().click();
  await expect.poll(opened).toEqual([THREE[0].url]);
});

test("the limit is a setting", async () => {
  const w = await openApp(THREE);
  await expect(w.locator(".artifact-strip")).toBeVisible({ timeout: 15_000 });
  await launched!.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows()[0].webContents.send("menu:preferences"),
  );
  const field = w.locator("input.artifact-max").first();
  await expect(field).toBeEnabled({ timeout: 15_000 });
  await expect(field).toHaveValue("20");
  await field.scrollIntoViewIfNeeded();
  if (SHOTS) {
    await field.locator("xpath=ancestor::div[contains(@class,'artifact-setting-host')]").screenshot({
      path: path.join(SHOTS, "09-setting.png"),
    });
  }
  await field.fill("5");
  await field.press("Enter");
  await field.blur();
  await expect
    .poll(() => station.requests.filter((r) => r.method === "PUT" && r.path === "/settings/artifacts").length)
    .toBeGreaterThan(0);
  const put = station.requests.find((r) => r.method === "PUT" && r.path === "/settings/artifacts")!;
  expect(put.body).toEqual({ max_per_chat: 5 });
});

test("an orchestrator's strip gathers the chats in its view, tagged, and its limit is a setting", async () => {
  const at = (id: string, title: string, minute: number): PaneArtifact => ({
    url: `https://claude.ai/artifact/${id}`,
    title,
    updated_at: new Date(Date.UTC(2026, 11, 6, 12, minute)).toISOString(),
  });
  const w = await openApp([at("ALPHANEW0001", "Alpha deploy plan", 30), at("ALPHAOLD0001", "Alpha decisions", 1)], {
    orch: [at("ORCHOWN00001", "Orchestrator overview", 10)],
    mac: [at("BETA00000001", "Beta usage dashboard", 20)],
  });
  await w.locator(".rail-orchestrate").click();
  const strip = w.locator('[data-leaf-id="l_orch"] .artifact-strip');
  await expect(strip.locator(".artifact-chip-title")).toHaveText(
    ["Alpha deploy plan", "Beta usage dashboard", "Orchestrator overview", "Alpha decisions"],
    { timeout: 15_000 },
  );
  await expect(strip.locator(".artifact-chip-tag")).toHaveText(["al", "be", "al"]);
  // The tag is drawn like the tab's: same font size and border.
  const tagFont = await strip.locator(".artifact-chip-tag").first().evaluate((el) => getComputedStyle(el).fontSize);
  const tabFont = await w.locator(".tab .tab-project-tag").first().evaluate((el) => getComputedStyle(el).fontSize);
  expect(tagFont).toBe(tabFont);
  await w.mouse.move(5, 5);
  await shot(w, "10-orchestrator-strip");

  // A click opens it through the main process.
  await strip.locator(".artifact-chip-open").nth(1).click();
  await expect.poll(opened).toEqual(["https://claude.ai/artifact/BETA00000001"]);

  // The limit sits in the Orchestrator section of Settings.
  await launched!.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows()[0].webContents.send("menu:preferences"),
  );
  const field = w.locator("input.artifact-orch-max");
  await expect(field).toBeEnabled({ timeout: 15_000 });
  await expect(field).toHaveValue("50");
  await field.scrollIntoViewIfNeeded();
  if (SHOTS) {
    await w.locator("#s-orch-artifact-slot").screenshot({ path: path.join(SHOTS, "11-orchestrator-setting.png") });
  }
  await field.fill("2");
  await field.press("Enter");
  await field.blur();
  await expect
    .poll(() => station.requests.find((r) => r.method === "PUT" && r.path === "/settings/artifacts")?.body)
    .toEqual({ max_per_orchestrator: 2 });
});
