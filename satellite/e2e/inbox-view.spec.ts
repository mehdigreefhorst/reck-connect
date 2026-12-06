import fs from "node:fs";
import path from "node:path";
import { test, expect, type Page } from "@playwright/test";
import { installApp, mockProject as project, startMockDaemon, type MockDaemon } from "./mock-daemons";
import { inboxChats, inboxMessages, inboxes } from "./inbox-fixtures";
import { measureContrast, type ContrastSample } from "./contrast";

// The Inbox view against a station-shaped mock: two named inboxes
// (git-hub, decision-pages), personal ones, and enough messages to scroll.
// Screenshots land in e2e/artifacts/inbox/ (RECK_SHOT_TAG names a set, so
// a before and an after run sit side by side).

const SHOTS = path.join(__dirname, "artifacts", "inbox", process.env.RECK_SHOT_TAG ?? "current");
const LOCAL = "local:e2e00001";
let station: MockDaemon;
let local: MockDaemon;

test.beforeEach(async () => {
  const projects = [project("cyborgstudio", "CyborgStudio"), project("reck-connect", "reck-connect")];
  station = await startMockDaemon({ machine: "station", projects, chats: inboxChats, inboxes, inboxMessages });
  local = await startMockDaemon({ machine: LOCAL, projects, chats: [] });
});
test.afterEach(async () => {
  await station.close();
  await local.close();
});

async function openInbox(page: Page, opts: { theme?: "light" | "dark"; width?: number; height?: number } = {}) {
  await page.setViewportSize({ width: opts.width ?? 1280, height: opts.height ?? 820 });
  await installApp(page, { station, local, config: { theme: opts.theme ?? "light" } });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("CyborgStudio");
  // The boot splash fades out and removes itself; until then it covers the page.
  await expect(page.locator("#boot-splash")).toHaveCount(0, { timeout: 15_000 });
  if (opts.theme) {
    // Click the app's own theme toggle until the page has the wanted theme.
    for (let i = 0; i < 2; i++) {
      if ((await page.locator("html").getAttribute("data-theme")) === opts.theme) break;
      await page.locator("#nav-theme").click();
    }
    await expect(page.locator("html")).toHaveAttribute("data-theme", opts.theme);
  }
  await page.locator("#nav-inbox").click();
  await expect(page.locator(".inbox-card")).toBeVisible();
  await expect(page.locator(".inbox-msg").first()).toBeVisible();
  await settle(page);
}

/** Wait out the card's fade-in (the app's own looping animations never end). */
async function settle(page: Page) {
  await page.locator(".usage-overlay").evaluate((n) =>
    Promise.all(n.getAnimations({ subtree: true }).filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished.catch(() => undefined))),
  );
}

async function shot(page: Page, name: string) {
  if (await page.locator(".usage-overlay").count()) await settle(page);
  fs.mkdirSync(SHOTS, { recursive: true });
  await page.screenshot({ path: path.join(SHOTS, `${name}.png`) });
}

const TEXT_SELECTORS = [
  ".usage-title", ".inbox-row-name", ".inbox-row-facts", ".inbox-title", ".inbox-facts",
  ".inbox-section", ".inbox-sub-name", ".inbox-sub-read", ".inbox-permission", ".inbox-remove",
  ".inbox-picker-select", ".inbox-msg-title", ".inbox-msg-meta", ".inbox-msg-url",
  ".inbox-msg-body", ".inbox-msg-reads", ".inbox-row.active .inbox-row-name", ".inbox-row.active .inbox-row-facts",
  ".inbox-group",
];

/** Every role measured, and every one at or above its AA ratio. */
function expectAA(samples: ContrastSample[], selectors: string[]) {
  expect(samples.filter((s) => s.missing).map((s) => s.selector), "roles not on the page").toEqual([]);
  expect(samples.map((s) => s.selector)).toEqual(selectors);
  const failing = samples.filter((s) => !(s.ratio >= s.required)).map((s) => `${s.selector} ${s.ratio.toFixed(3)} < ${s.required}`);
  expect(failing).toEqual([]);
}

function report(theme: string, samples: ContrastSample[]) {
  fs.mkdirSync(SHOTS, { recursive: true });
  fs.writeFileSync(path.join(SHOTS, `contrast-${theme}.json`), JSON.stringify(samples, null, 2));
}

for (const theme of ["light", "dark"] as const) {
  test(`every text in the Inbox view meets WCAG AA in ${theme}`, async ({ page }) => {
    await openInbox(page, { theme });
    const samples = await measureContrast(page, ".inbox-card", TEXT_SELECTORS);
    report(theme, samples);
    expectAA(samples, TEXT_SELECTORS);
  });

  test(`an empty, paused inbox's text meets WCAG AA in ${theme}`, async ({ page }) => {
    await openInbox(page, { theme });
    await page.locator(".inbox-row", { hasText: "nightly-builds" }).click();
    await expect(page.locator(".inbox-empty").first()).toBeVisible();
    const empty = [".inbox-facts", ".inbox-empty"];
    expectAA(await measureContrast(page, ".inbox-card", empty), empty);
  });
}

test("tour: lists scroll, inboxes and messages respond, every control works", async ({ page }) => {
  await openInbox(page);
  await shot(page, "01-light-open");

  // Both columns stay inside the card: nothing spills past its bottom edge.
  const cardBox = (await page.locator(".inbox-card").boundingBox())!;
  for (const col of [".inbox-list", ".inbox-main"]) {
    const box = (await page.locator(col).boundingBox())!;
    expect(box.y + box.height, `${col} ends inside the card`).toBeLessThanOrEqual(cardBox.y + cardBox.height + 0.5);
  }

  // Pick another inbox: the title and its messages follow.
  await page.locator(".inbox-row", { hasText: "decision-pages" }).click();
  await expect(page.locator(".inbox-title")).toHaveText("decision-pages");
  await expect(page.locator(".inbox-msg")).toHaveCount(9);
  await expect(page.locator(".inbox-msg-meta").first()).toContainText("decision-pages-9");
  await shot(page, "03-light-decision-pages");

  // The main column scrolls through the messages.
  await page.locator(".inbox-row", { hasText: "git-hub" }).click();
  await expect(page.locator(".inbox-title")).toHaveText("git-hub");
  const main = page.locator(".inbox-main");
  await main.hover();
  await page.mouse.wheel(0, 900);
  await expect.poll(() => main.evaluate((n) => n.scrollTop)).toBeGreaterThan(0);
  await shot(page, "04-light-messages-scrolled");

  // Click a message: it stays put (no action), and its body is selectable text.
  await page.locator(".inbox-msg").nth(2).click();
  await shot(page, "05-light-message-clicked");
  await main.evaluate((n) => (n.scrollTop = 0));

  // Permission, add and remove.
  // The first chat is on "act" in the fixture; switching it sends "ask".
  await expect(page.locator(".inbox-permission").first()).toHaveValue("act");
  await page.locator(".inbox-permission").first().selectOption("ask");
  await expect
    .poll(() => station.requests.find((r) => r.path === "/inboxes/permission")?.body)
    .toEqual({ chat_id: inboxChats[0].id, mode: "ask" });
  await expect(page.locator(".inbox-permission").first()).toHaveValue("ask");
  await page.locator(".inbox-picker-select").selectOption({ label: "MySkills / skill audit" });
  await expect(page.locator(".inbox-sub-row")).toHaveCount(3);
  await shot(page, "06-light-chat-added");
  await page.locator(".inbox-sub-row", { hasText: "MySkills" }).locator(".inbox-remove").click();
  await expect(page.locator(".inbox-sub-row")).toHaveCount(2);

  // A personal inbox has no picker and no remove.
  await page.locator(".inbox-row", { hasText: "MySkills / skill audit" }).click();
  await expect(page.locator(".inbox-picker-select")).toHaveCount(0);
  await shot(page, "07-light-personal");

  // A paused inbox with nobody and nothing.
  await page.locator(".inbox-row", { hasText: "nightly-builds" }).click();
  await expect(page.locator(".inbox-facts", { hasText: "paused" })).toContainText("paused");
  await shot(page, "08-light-paused-empty");

  // Escape closes it.
  await page.keyboard.press("Escape");
  await expect(page.locator(".inbox-card")).toHaveCount(0);
  expect(station.unhandled.map((r) => `${r.method} ${r.path}`)).toEqual([]);
});

test("tour: dark theme", async ({ page }) => {
  await openInbox(page, { theme: "dark" });
  await shot(page, "09-dark-open");
  await page.locator(".inbox-row", { hasText: "decision-pages" }).click();
  await shot(page, "10-dark-decision-pages");
});

for (const [label, width, height] of [["narrow", 720, 760], ["wide", 1680, 1000]] as const) {
  test(`tour: ${label} window keeps both columns usable`, async ({ page }) => {
    await openInbox(page, { width, height });
    await shot(page, `11-${label}`);
    const card = await page.locator(".inbox-card").boundingBox();
    expect(card!.width).toBeLessThanOrEqual(width);
    // Nothing in the card overflows sideways.
    const overflow = await page.locator(".inbox-card").evaluate((n) => n.scrollWidth - n.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });
}

test("a short window keeps the whole card on screen, its columns scrolling", async ({ page }) => {
  await openInbox(page, { width: 1024, height: 480 });
  await shot(page, "12-short");
  const card = (await page.locator(".inbox-card").boundingBox())!;
  expect(card.y).toBeGreaterThanOrEqual(0);
  expect(card.y + card.height).toBeLessThanOrEqual(480);
  // Both columns end inside the card and scroll; at this height the eight
  // inboxes are taller than their column, so the list must scroll too.
  for (const col of [".inbox-list", ".inbox-main"]) {
    const column = page.locator(col);
    const box = (await column.boundingBox())!;
    expect(box.y + box.height, `${col} ends inside the card`).toBeLessThanOrEqual(card.y + card.height + 0.5);
    expect(await column.evaluate((n) => n.scrollHeight > n.clientHeight), `${col} overflows`).toBe(true);
    await column.hover();
    await page.mouse.wheel(0, 600);
    await expect.poll(() => column.evaluate((n) => n.scrollTop)).toBeGreaterThan(0);
  }
  await shot(page, "13-short-scrolled");
});
