import fs from "node:fs";
import path from "node:path";
import { test, expect, type Page } from "@playwright/test";
import { installApp, mockProject as project, startMockDaemon, type MockDaemon } from "./mock-daemons";
import { realChats, realInboxes, realMessages } from "./inbox-fixtures";
import type { InboxLogEntry } from "../../proto/proto";

// The Inbox view with data shaped like the live station: seed-named chats,
// Markdown bodies, links, a chat's full report, an empty inbox. Covers the
// follow-up to #270: readable names, rendered Markdown, clickable links,
// spacing, and how a long message reads.
//
// RECK_REAL_REPORT=<file.json> swaps a real report (an InboxLogEntry, kept
// outside the repo) in for the synthetic one, for pictures only.

const SHOTS = path.join(__dirname, "artifacts", "inbox-real", process.env.RECK_SHOT_TAG ?? "current");
const ORCH_INBOX = realInboxes[3].name;
let station: MockDaemon;
let local: MockDaemon;

function messages(): Record<string, InboxLogEntry[]> {
  const real = process.env.RECK_REAL_REPORT;
  if (!real) return realMessages;
  const entry = JSON.parse(fs.readFileSync(real, "utf8")) as InboxLogEntry;
  const orchId = realInboxes[3].subscribers[0].chat_id;
  const swapped = { ...entry, read_by: [orchId], unread_by: [] };
  return { ...realMessages, [ORCH_INBOX]: [swapped, ...realMessages[ORCH_INBOX].slice(1)] };
}

test.beforeEach(async () => {
  const projects = [project("cyborgstudio", "CyborgStudio"), project("reck-connect", "reck-connect")];
  station = await startMockDaemon({ machine: "station", projects, chats: realChats, inboxes: realInboxes, inboxMessages: messages() });
  local = await startMockDaemon({ machine: "local:e2e00001", projects, chats: [] });
});
test.afterEach(async () => {
  await station.close();
  await local.close();
});

async function open(page: Page, opts: { theme?: "light" | "dark"; width?: number; height?: number } = {}) {
  await page.setViewportSize({ width: opts.width ?? 1280, height: opts.height ?? 820 });
  // Record window.open instead of opening anything.
  await page.addInitScript(() => {
    const w = window as unknown as { __opened: string[] };
    w.__opened = [];
    window.open = ((url?: string | URL) => {
      w.__opened.push(String(url));
      return null;
    }) as typeof window.open;
  });
  await installApp(page, { station, local, config: { theme: opts.theme ?? "light" } });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("CyborgStudio");
  await expect(page.locator("#boot-splash")).toHaveCount(0, { timeout: 15_000 });
  if (opts.theme) {
    for (let i = 0; i < 2; i++) {
      if ((await page.locator("html").getAttribute("data-theme")) === opts.theme) break;
      await page.locator("#nav-theme").click();
    }
    await expect(page.locator("html")).toHaveAttribute("data-theme", opts.theme);
  }
  await page.locator("#nav-inbox").click();
  await expect(page.locator(".inbox-msg").first()).toBeVisible();
  await settle(page);
}

async function settle(page: Page) {
  await page.locator(".usage-overlay").evaluate((n) =>
    Promise.all(n.getAnimations({ subtree: true }).filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished.catch(() => undefined))),
  );
}

async function shot(page: Page, name: string, target = ".inbox-card") {
  await settle(page);
  fs.mkdirSync(SHOTS, { recursive: true });
  await page.locator(target).screenshot({ path: path.join(SHOTS, `${name}.png`) });
}

const pick = (page: Page, text: string) => page.locator(".inbox-row", { hasText: text }).first().click();

test("chats are named as the rest of the app names them, never by their seed", async ({ page }) => {
  await open(page);
  const card = page.locator(".inbox-card");
  await expect(card).not.toContainText("__reck_orchestrator__");
  await expect(card).not.toContainText("cyborgstudio/5aa8dca4");
  await expect(page.locator(".inbox-sub-name").first()).toHaveText("Orchestrator");
  await expect(page.locator(".inbox-sub-name").nth(1)).toHaveText("CyborgStudio / unnamed chat");
  await expect(page.locator(".inbox-msg-reads").first()).toContainText("read: Orchestrator");
  await expect(page.locator(".inbox-row-name", { hasText: /^Orchestrator$/ })).toHaveCount(1);
  await shot(page, "01-git-hub");
});

test("bodies are rendered Markdown, sender text still never markup", async ({ page }) => {
  await open(page);
  const forge = page.locator(".inbox-msg").first().locator(".inbox-msg-body");
  await expect(forge.locator("hr")).toHaveCount(1);
  await expect(forge.locator("em")).toHaveText("via forge, agent: claude-code");
  await expect(forge).not.toContainText("---");
  await pick(page, "decision-pages");
  const decision = page.locator(".inbox-msg").first().locator(".inbox-msg-body");
  await expect(decision.locator("strong")).toHaveCount(1);
  await expect(decision.locator("li")).toHaveCount(2);
  await expect(decision.locator("code")).toHaveText("read_inbox");
  await expect(decision.locator("script, img, iframe")).toHaveCount(0);
  // A message with no body shows no empty body block.
  await expect(page.locator(".inbox-msg").nth(1).locator(".inbox-msg-body")).toHaveCount(0);
  await shot(page, "02-decision-pages");
});

test("links open in the browser: the message's link and links in its body", async ({ page }) => {
  await open(page);
  const link = page.locator(".inbox-msg").first().locator("a.inbox-msg-url");
  await expect(link).toHaveAttribute("href", "https://git.example.com/mehdi/hub-test/issues/2");
  await link.click();
  // A link in the first of several bodies: each body keeps its own handling.
  await page.locator(".inbox-msg").first().locator(".inbox-msg-body a").click();
  await pick(page, "decision-pages");
  await page.locator(".inbox-msg").first().locator(".inbox-msg-body a").click();
  await expect
    .poll(() => page.evaluate(() => (window as unknown as { __opened: string[] }).__opened))
    .toEqual([
      "https://git.example.com/mehdi/hub-test/issues/2",
      "https://git.example.com/mehdi/hub-test/projects/1",
      "https://claude.ai/artifact/example",
    ]);
  // The app window never navigated away.
  await expect(page.locator(".inbox-card")).toBeVisible();
});

test("a long report reads well: measure, rhythm, collapsed with a way to expand", async ({ page }) => {
  await open(page);
  await pick(page, "Orchestrator");
  const report = page.locator(".inbox-msg").first();
  const body = report.locator(".inbox-msg-body");
  await expect(body.locator("p").first()).toBeVisible();
  await shot(page, "03-report-collapsed");

  const read = await body.evaluate((n) => {
    const cs = getComputedStyle(n);
    const p = n.querySelector("p")!;
    const ps = getComputedStyle(p);
    // Width of one "0" in the body font: the measure in characters.
    const probe = document.createElement("span");
    probe.textContent = "0".repeat(100);
    probe.style.font = cs.font;
    probe.style.position = "absolute";
    document.body.appendChild(probe);
    const ch = probe.getBoundingClientRect().width / 100;
    probe.remove();
    return {
      measure: p.getBoundingClientRect().width / ch,
      lineHeight: parseFloat(ps.lineHeight) / parseFloat(ps.fontSize),
      paraGap: parseFloat(ps.marginBottom),
      height: n.getBoundingClientRect().height,
      lineHeightPx: parseFloat(ps.lineHeight),
      scroll: n.scrollHeight,
    };
  });
  expect(read.measure, "line length in characters").toBeLessThanOrEqual(80);
  expect(read.lineHeight).toBeGreaterThanOrEqual(1.5);
  expect(read.paraGap).toBeGreaterThanOrEqual(8);
  // Collapsed: about ten lines, with the rest one click away.
  expect(read.height / read.lineHeightPx).toBeLessThanOrEqual(11);
  expect(read.scroll).toBeGreaterThan(read.height + read.lineHeightPx);

  const toggle = report.locator("button.inbox-msg-more");
  await expect(toggle).toHaveText("Show the whole message");
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(toggle).toHaveText("Show less");
  const full = await body.evaluate((n) => n.getBoundingClientRect().height);
  expect(full).toBeGreaterThanOrEqual(read.scroll - 1);
  await shot(page, "04-report-expanded");
  // Expanding survives the 10 s poll's re-render only if nothing changed; a
  // short message never gets the toggle.
  await expect(page.locator(".inbox-msg").nth(1).locator("button.inbox-msg-more")).toHaveCount(0);
});

test("spacing: inboxes, messages, card insides and controls have room", async ({ page }) => {
  await open(page);
  const m = await page.evaluate(() => {
    const box = (s: string, i = 0) => document.querySelectorAll(s)[i].getBoundingClientRect();
    const rows = [...document.querySelectorAll(".inbox-row")].map((r) => r.getBoundingClientRect());
    const cards = [box(".inbox-msg", 0), box(".inbox-msg", 1)];
    const card = document.querySelector(".inbox-msg")!;
    const cs = getComputedStyle(card);
    const head = card.querySelector(".inbox-msg-head")!.getBoundingClientRect();
    const bodyTop = card.querySelector(".inbox-msg-body")!.getBoundingClientRect().top;
    const sub = document.querySelector(".inbox-sub-row")!.getBoundingClientRect();
    const select = document.querySelector(".inbox-permission")!.getBoundingClientRect();
    const remove = document.querySelector(".inbox-remove")!.getBoundingClientRect();
    return {
      rowGap: rows[1].top - rows[0].bottom,
      rowHeight: rows[0].height,
      cardGap: cards[1].top - cards[0].bottom,
      cardPad: parseFloat(cs.paddingTop),
      headToBody: bodyTop - head.bottom,
      controlGap: remove.left - select.right,
      subRowHeight: sub.height,
      controlHeight: select.height,
    };
  });
  expect(m.rowGap, "between inboxes").toBeGreaterThanOrEqual(4);
  expect(m.rowHeight, "an inbox row").toBeGreaterThanOrEqual(52);
  expect(m.cardGap, "between messages").toBeGreaterThanOrEqual(14);
  expect(m.cardPad, "inside a message").toBeGreaterThanOrEqual(16);
  expect(m.headToBody, "sender and time set apart from the body").toBeGreaterThanOrEqual(10);
  expect(m.controlGap, "between controls").toBeGreaterThanOrEqual(8);
  expect(m.controlHeight, "controls are click-sized").toBeGreaterThanOrEqual(28);
  expect(m.subRowHeight).toBeGreaterThanOrEqual(m.controlHeight + 16);
});

test("pictures: empty inbox, dark, narrow, wide, and the app's other views", async ({ page }) => {
  await open(page);
  await pick(page, "nightly-builds");
  await expect(page.locator(".inbox-empty").first()).toBeVisible();
  await shot(page, "05-empty");
  await page.keyboard.press("Escape");
  await page.locator("#nav-usage").click();
  await page.waitForTimeout(800);
  await shot(page, "90-usage-view", ".usage-card");
  await page.keyboard.press("Escape");
  await page.evaluate(() => (window as unknown as { __openPreferences: () => void }).__openPreferences());
  await page.waitForTimeout(800);
  fs.mkdirSync(SHOTS, { recursive: true });
  await page.screenshot({ path: path.join(SHOTS, "91-settings.png") });
});

for (const [label, opts] of [
  ["light", {}],
  ["dark", { theme: "dark" as const }],
  ["narrow", { width: 720, height: 760 }],
  ["wide", { width: 1680, height: 1000 }],
] as const) {
  test(`pictures: report in ${label}`, async ({ page }) => {
    await open(page, opts);
    await pick(page, "Orchestrator");
    await expect(page.locator(".inbox-msg").first()).toBeVisible();
    await expect(page.locator("html")).toHaveAttribute("data-theme", "theme" in opts ? opts.theme : "light");
    await shot(page, `06-report-${label}`);
  });
}
