import { test, expect, type Page } from "@playwright/test";
import {
  installApp,
  mockChat as chat,
  mockProject as project,
  startMockDaemon,
  type MockDaemon,
  type MockDaemonOptions,
} from "./mock-daemons";

// The Orchestrate view in a browser, against two stand-in daemons: the
// station (home of the orchestrator) and this Mac's local daemon.

const LOCAL = "local:e2e00001";
const PROJECTS = [project("alpha", "Alpha"), project("beta", "Beta")];
const A1 = chat("station", "alpha", "a1");
const N1 = chat(LOCAL, "beta", "n1");

let station: MockDaemon;
let local: MockDaemon;
const open: MockDaemon[] = [];

async function daemons(over: { station?: Partial<MockDaemonOptions>; local?: Partial<MockDaemonOptions> } = {}) {
  station = await startMockDaemon({ machine: "station", projects: PROJECTS, chats: [A1], ...over.station });
  local = await startMockDaemon({ machine: LOCAL, projects: PROJECTS, chats: [N1], ...over.local });
  open.push(station, local);
}
test.afterEach(async () => {
  for (const d of open.splice(0)) await d.close();
});

async function boot(page: Page, config?: Record<string, unknown>) {
  await installApp(page, { station, local, config });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
  // A project is selected first, as on a normal launch.
  await expect(page.locator(".rail-item.selected, .rail-item.active").first()).toBeVisible();
}
const tab = (page: Page, chatId: string) => page.locator(`.tab[data-tab-id="o_${chatId}"]`);
const layoutWrites = (d: MockDaemon) =>
  d.requests.filter((r) => r.method === "PUT" && /\/layout$/.test(r.path));

test("Orchestrate opens with the orchestrator pinned and one chat from each machine", async ({ page }) => {
  await daemons();
  await boot(page);
  await page.locator(".rail-orchestrate").click();

  const tabs = page.locator(".tab");
  await expect(tabs.first()).toHaveClass(/tab-pinned/);
  await expect(tabs.first()).toContainText("Orchestrator");
  await expect(tab(page, A1.id)).toBeVisible();
  await expect(tab(page, N1.id)).toBeVisible();
  await expect(tab(page, A1.id).locator(".tab-project-tag")).toBeVisible();
  await expect(tab(page, N1.id).locator(".tab-project-tag")).toHaveAttribute("data-host", "local");
  await expect(page.locator(".rail-orchestrate")).toHaveAttribute("aria-pressed", "true");
  // The orchestrator's own tab has neither a close button nor a report toggle.
  await expect(tabs.first().locator(".tab-close")).toHaveCount(0);
});

test("the pinned tab stays visible when the strip scrolls", async ({ page }) => {
  const many = Array.from({ length: 30 }, (_, i) => chat("station", "alpha", `long-chat-name-${i}`));
  await daemons({ station: { chats: many } });
  await boot(page, { orchestrate: { format: "single", ratio: 0.42 } });
  await page.locator(".rail-orchestrate").click();
  await expect(page.locator(".tab")).toHaveCount(32);

  const pinned = page.locator(".tab-pinned");
  const before = (await pinned.boundingBox())!;
  const strip = page.locator(".tab-bar").first();
  const scrolled = await strip.evaluate((el) => {
    const scroller = [el, ...Array.from(el.querySelectorAll<HTMLElement>("*"))].find(
      (n) => n.scrollWidth > n.clientWidth + 50,
    )!;
    scroller.scrollLeft = 600;
    return scroller.scrollLeft;
  });
  expect(scrolled).toBeGreaterThan(100);
  const after = (await pinned.boundingBox())!;
  expect(after.x).toBeCloseTo(before.x, 0);
  // It is on top of the tabs that slid under it, and still clickable.
  await pinned.click();
  await expect(pinned).toHaveClass(/active/);
});

test("× removes a chat from the view without closing it", async ({ page }) => {
  await daemons();
  await boot(page);
  await page.locator(".rail-orchestrate").click();
  await tab(page, A1.id).hover();
  await tab(page, A1.id).locator(".tab-close").click();
  await expect(tab(page, A1.id)).toHaveCount(0);
  await expect(tab(page, N1.id)).toBeVisible();
  // Still gone after the next refreshes, and nothing was deleted.
  await page.waitForTimeout(2500);
  await expect(tab(page, A1.id)).toHaveCount(0);
  expect([...station.requests, ...local.requests].filter((r) => r.method === "DELETE")).toEqual([]);
});

test("a Show message switches to the view, activates the tab and raises the window", async ({ page }) => {
  await daemons();
  await boot(page);
  await expect(page.locator(".rail-orchestrate")).toHaveAttribute("aria-pressed", "false");
  station.pushView({ placed: [N1.id], show: { chat_id: N1.id, seq: 1 } });

  await expect(tab(page, N1.id)).toHaveClass(/active/);
  await expect(page.locator(".rail-orchestrate")).toHaveAttribute("aria-pressed", "true");
  await expect.poll(() => page.evaluate(() => (window as unknown as { __raised: unknown[] }).__raised)).toEqual([N1.pane_id]);
});

test("a Show that was already there when the satellite connected is not replayed", async ({ page }) => {
  await daemons();
  station.pushView({ placed: [A1.id], show: { chat_id: A1.id, seq: 7 } });
  await boot(page);
  await page.waitForTimeout(1500);
  await expect(page.locator(".rail-orchestrate")).toHaveAttribute("aria-pressed", "false");
});

test("mini rail: the mark opens the view and does not expand the rail", async ({ page }) => {
  await daemons();
  await boot(page, { railMode: "mini" });
  await expect(page.locator(".rail")).toHaveClass(/rail-mini/);
  await page.locator(".rail-header-mark").click();
  await expect(page.locator(".tab-pinned")).toBeVisible();
  await expect(page.locator(".rail")).toHaveClass(/rail-mini/);
  await expect(page.locator(".rail")).toHaveClass(/rail-orchestrate-active/);
});

test("opening and leaving Orchestrate leaves the project's saved layout unchanged", async ({ page }) => {
  await daemons();
  await boot(page);
  await expect(page.locator(".tab").first()).toBeVisible();
  await page.waitForTimeout(800);
  const before = [...layoutWrites(station), ...layoutWrites(local)].length;

  await page.locator(".rail-orchestrate").click();
  await expect(page.locator(".tab-pinned")).toBeVisible();
  // Switch its format too: that is the view's own setting, not a layout.
  await page.locator('.tab-actions [data-act="split-right"]').first().click();
  await page.waitForTimeout(2500); // several project refreshes pass
  // No project was selected behind the view's back.
  await expect(page.locator(".tab-pinned")).toBeVisible();
  await expect(page.locator(".rail-orchestrate")).toHaveAttribute("aria-pressed", "true");

  await page.locator(".rail-item", { hasText: "Alpha" }).click();
  await expect(page.locator(".tab-pinned")).toHaveCount(0);
  await page.waitForTimeout(800);
  const writes = [...layoutWrites(station), ...layoutWrites(local)].slice(before);
  expect(writes.filter((w) => JSON.stringify(w.body).includes("orch"))).toEqual([]);
  const saved = await page.evaluate(() => (window as unknown as { __configSets: [string, unknown][] }).__configSets);
  expect(saved.filter(([k]) => k === "orchestrate").at(-1)?.[1]).toMatchObject({ format: "single" });
});

test("chats have no report-back toggle", async ({ page }) => {
  await daemons({});
  await boot(page);
  await page.locator(".rail-orchestrate").click();
  await tab(page, A1.id).click();
  await expect(tab(page, A1.id)).toHaveClass(/active/);
  await expect(page.locator(".pane-controls-history:visible").first()).toBeVisible();
  await expect(page.locator(".pane-controls-report-back")).toHaveCount(0);
});

test("a slow orchestrator start still opens the view, not the first project", async ({ page }) => {
  // Longer than a project poll: the poll must not take the click back.
  await daemons({ station: { openDelayMs: 3500 } });
  await boot(page);
  await page.locator(".rail-orchestrate").click();
  await expect(page.locator(".tab-pinned")).toBeVisible({ timeout: 10_000 });
  await expect(page.locator(".rail-orchestrate")).toHaveAttribute("aria-pressed", "true");
});

test("switching orchestrators shows each one's own chats", async ({ page }) => {
  const RESEARCH = "o-0000000b";
  // Asleep chats appear only in the view of the orchestrator that placed them.
  const mine = chat("station", "alpha", "first-only", { state: "asleep", awake: false });
  const theirs = chat("station", "alpha", "research-only", { state: "asleep", awake: false });
  await daemons({
    station: {
      chats: [A1, mine, theirs],
      extraOrchestrators: [{ id: RESEARCH, name: "Research", placed: [theirs.id] }],
    },
  });
  await boot(page);
  station.pushView({ placed: [mine.id] });
  await page.locator(".rail-orchestrate").click();

  const pinned = page.locator(".tab-pinned");
  await expect(pinned).toHaveCount(2);
  await expect(pinned.nth(0)).toContainText("Orchestrator");
  await expect(pinned.nth(1)).toContainText("Research");
  await expect(tab(page, mine.id)).toBeVisible();
  await expect(tab(page, theirs.id)).toHaveCount(0);

  await pinned.nth(1).click();
  await expect(pinned.nth(1)).toHaveClass(/active/);
  await expect(tab(page, theirs.id)).toBeVisible();
  await expect(tab(page, mine.id)).toHaveCount(0);
  // Chats nobody placed (awake ones) are in both views.
  await expect(tab(page, A1.id)).toBeVisible();
  expect(station.requests.filter((r) => r.path === "/orchestrator/open").map((r) => (r.body as { orchestrator?: string })?.orchestrator ?? "main").sort())
    .toEqual(["main", RESEARCH].sort());

  await pinned.nth(0).click();
  await expect(tab(page, mine.id)).toBeVisible();
  await expect(tab(page, theirs.id)).toHaveCount(0);
});

test.describe("orchestrator tab menus", () => {
  const RESEARCH = "o-0000000b";
  const withResearch = () => daemons({ station: { extraOrchestrators: [{ id: RESEARCH, name: "Research" }] } });
  const menuItem = (page: Page, label: string) => page.locator(".context-menu button", { hasText: label });

  test("right-click → Settings… → limit to one project → Save stores it on the home daemon", async ({ page }) => {
    await withResearch();
    await boot(page);
    await page.locator(".rail-orchestrate").click();
    const pinned = page.locator(".tab-pinned");
    await expect(pinned).toHaveCount(2);

    await pinned.nth(1).click({ button: "right" });
    await expect(page.locator(".context-menu button")).toHaveText(["Settings…", "New orchestrator…", "Close orchestrator"]);
    await menuItem(page, "Settings…").click();

    const dialog = page.locator(".orch-dialog");
    await expect(dialog).toBeVisible();
    await expect(dialog.locator('input[name="name"]')).toHaveValue("Research");
    // Both daemons' projects are offered.
    await expect(dialog.locator('input[name="project"]')).toHaveCount(4);
    await dialog.locator('input[name="projects-mode"][value="list"]').check();
    await dialog.locator('input[name="project"][value="mac:beta"]').check();
    await dialog.locator('input[name="action-send"]').uncheck();
    await dialog.locator('[data-action="save"]').click();
    await expect(dialog).toHaveCount(0);

    const put = station.requests.find((r) => r.method === "PUT" && r.path === `/orchestrator/${RESEARCH}/permissions`);
    expect(put?.body).toMatchObject({
      projects: { mode: "list", list: [{ machine: "mac", project_id: "beta" }] },
      actions: { read: true, send: false },
    });
    expect(local.requests.some((r) => r.path.includes("/permissions"))).toBe(false);
  });

  test("the first orchestrator cannot be closed or deleted from the menus", async ({ page }) => {
    await withResearch();
    await boot(page);
    await page.locator(".rail-orchestrate").click();
    await page.locator(".tab-pinned").first().click({ button: "right" });
    await expect(menuItem(page, "Close orchestrator")).toBeDisabled();
    await menuItem(page, "Settings…").click();
    await expect(page.locator(".orch-dialog")).toBeVisible();
    await expect(page.locator('.orch-dialog [data-action="delete"]')).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(page.locator(".orch-dialog")).toHaveCount(0);
  });

  test("Close hides the tab and keeps it; the empty bar offers Open, which brings it back", async ({ page }) => {
    await withResearch();
    await boot(page);
    await page.locator(".rail-orchestrate").click();
    const pinned = page.locator(".tab-pinned");
    await expect(pinned).toHaveCount(2);
    await pinned.nth(1).click({ button: "right" });
    await menuItem(page, "Close orchestrator").click();
    await expect(pinned).toHaveCount(1);
    expect(station.requests.some((r) => r.method === "DELETE")).toBe(false);

    // The empty part of the bar that holds the orchestrator tabs.
    const bar = page.locator(".tab-bar").first();
    const tabBox = (await pinned.first().boundingBox())!;
    const barBox = (await bar.boundingBox())!;
    await page.mouse.click(tabBox.x + tabBox.width + 30, barBox.y + barBox.height / 2, { button: "right" });
    await expect(page.locator(".context-menu button")).toHaveText(["New orchestrator…", "Open Research"]);
    await menuItem(page, "Open Research").click();
    await expect(pinned).toHaveCount(2);
    expect(station.requests.some((r) => r.path === `/orchestrator/${RESEARCH}/reopen`)).toBe(true);
  });

  test("Delete asks first; Enter does not confirm and the orchestrator stays", async ({ page }) => {
    await withResearch();
    await boot(page);
    await page.locator(".rail-orchestrate").click();
    await page.locator(".tab-pinned").nth(1).click({ button: "right" });
    await menuItem(page, "Settings…").click();
    await page.locator('.orch-dialog [data-action="delete"]').click();
    const confirm = page.locator('.new-pane-dialog [role="alertdialog"]');
    await expect(confirm).toContainText("Research");
    await expect(confirm).toContainText("chats it started are kept");
    await page.keyboard.press("Enter"); // not the default: cancels
    await expect(confirm).toHaveCount(0);
    await expect(page.locator(".orch-dialog")).toBeVisible();
    expect(station.requests.some((r) => r.method === "DELETE")).toBe(false);
  });
});

