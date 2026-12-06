import fs from "node:fs";
import path from "node:path";
import { test, expect, type Page } from "@playwright/test";
import { installApp, mockChat, mockProject as project, startMockDaemon, type MockDaemon } from "./mock-daemons";
import type { InboxInfo, InboxLogEntry, InboxMessage } from "../../proto/proto";

// ⌘-click a `← reck:` notice line in a pane (issue #281): the pop-up with
// the message (and, for a report, Sent and Reply), or the Inbox view at
// the message. A plain click and a line naming another chat's message
// open nothing. Pictures go to e2e/artifacts/notice-click (gitignored).

const SHOTS = path.join(__dirname, "artifacts", "notice-click");
const LOCAL = "local:e2e00001";
const ME = mockChat("station", "alpha", "a1", { project_name: "Alpha", name: "orchestrating" });
const X = mockChat("station", "beta", "x", { project_name: "Beta", name: "fix-login" });
const OTHER = mockChat("station", "beta", "other", { project_name: "Beta", name: "secret" });

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString().replace(/\.\d{3}Z$/, "Z");
const TURN_AT = ago(30);
const SENT_AT = ago(29.9);
const REPORT_AT = ago(5);

const longBody = [
  "Decision page **done**: the answers are in.",
  "",
  ...Array.from({ length: 14 }, (_, i) => `- Question ${i + 1}: answered, with a note on what to do next and why it matters for the release.`),
  "",
  "The full log is at https://git.example.com/mehdi/hub-test/issues/2.",
].join("\n");

const decision: InboxMessage = { id: "inb-411", inbox: "direct", from: "decision-page", title: "Decision page done", body: longBody, at: ago(12) };
const report: InboxMessage = {
  id: "inb-412", inbox: "report", from: "Beta / fix-login", title: "finished: the login timeout is fixed",
  body: "The session timeout is now 30 minutes, with a test.", sender_chat: X.id, status: "finished",
  at: REPORT_AT, turn_at: TURN_AT,
};
const issue: InboxMessage = { id: "inb-410", inbox: "git-hub", from: "git-hub", title: "Issue opened: login times out", body: "Reported by a user.", at: ago(40) };
const secret: InboxMessage = { id: "inb-999", inbox: "direct", from: "boss", title: "wire the money", body: "Not for you.", at: ago(3) };

const entry = (m: InboxMessage): InboxLogEntry => ({ message: m, read_by: [], unread_by: [] });
const sub = (chat_id: string) => ({ chat_id, name: "", read_up_to: "", unread: 0, permission: "ask" as const });
const inboxes: InboxInfo[] = [
  { name: "git-hub", personal: false, paused: false, owner: "", subscribers: [sub(ME.id)], messages: 1 },
  { name: `@${ME.id}`, personal: true, paused: false, owner: "", subscribers: [sub(ME.id)], messages: 2 },
  { name: `@${OTHER.id}`, personal: true, paused: false, owner: "", subscribers: [sub(OTHER.id)], messages: 1 },
];
const inboxMessages: Record<string, InboxLogEntry[]> = {
  "git-hub": [entry(issue)],
  [`@${ME.id}`]: [entry(report), entry(decision)],
  [`@${OTHER.id}`]: [entry(secret)],
};

const REPLAY = [
  "\x1b[1m⏺\x1b[0m Working on the release.",
  "",
  "← reck: inb-411 · decision-page: Decision page done. 1 new: 1 direct. Read them with read_inbox.",
  "",
  "← reck: inb-412 · Beta / fix-login: finished: the login timeout is fixed. 1 new: 1 report.",
  "",
  "← reck: inb-999 · boss: wire the money. 1 new: 1 direct.",
  "",
  "← reck: inb-410,411,412 · 3 new: 1 in git-hub, 1 direct, 1 report.",
  "",
].join("\r\n");
/** The mock replays bytes given as latin1: hand it the UTF-8 bytes. */
const REPLAY_BYTES = Buffer.from(REPLAY, "utf8").toString("latin1");

let station: MockDaemon;
let local: MockDaemon;

test.beforeEach(async () => {
  station = await startMockDaemon({
    machine: "station",
    projects: [project("alpha", "Alpha"), project("beta", "Beta")],
    chats: [ME, X, OTHER],
    inboxes,
    inboxMessages,
    paneReplay: REPLAY_BYTES,
    paneSessions: true,
    summaries: { [ME.id]: [{ at: ago(4), trigger: "settle", kind: "summary", text: "Wrote the **release notes**." }] },
    windows: {
      [X.id]: {
        messages: [
          { role: "user", text: "An older prompt", at: ago(60) },
          { role: "assistant", text: "An older answer", at: ago(59) },
          { role: "user", text: "Fix the login timeout, and add a test for it.", at: SENT_AT },
          { role: "assistant", text: "Looking at `session.go` first.", at: ago(29) },
          { role: "assistant", text: "Fixed: the timeout is now **30 minutes**. See [the PR](https://git.example.com/pr/7). ![chart](https://tracker.example/c.png)\n\n" + "Details of the change. ".repeat(60), at: ago(6) },
        ],
        sends: [],
      },
      [ME.id]: {
        messages: [
          { role: "user", text: "Write the release notes.", at: ago(20) },
          { role: "assistant", text: "Done: the release notes are in `docs/release.md`.", at: ago(10) },
        ],
        sends: [{ chat: X.id, text: "Fix the login timeout, and add a test for it.", at: ago(30.1) }],
      },
    },
  });
  local = await startMockDaemon({ machine: LOCAL, projects: [], chats: [] });
});
test.afterEach(async () => {
  await station.close();
  await local.close();
});

async function boot(page: Page, opts: { theme?: "light" | "dark"; config?: Record<string, unknown> } = {}) {
  await page.setViewportSize({ width: 1280, height: 860 });
  await page.addInitScript(() => {
    const w = window as unknown as { __opened: string[] };
    w.__opened = [];
    window.open = ((url?: string | URL) => {
      w.__opened.push(String(url));
      return null;
    }) as typeof window.open;
  });
  await installApp(page, { station, local, config: { theme: opts.theme ?? "light", ...opts.config } });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
  await expect(page.locator("#boot-splash")).toHaveCount(0, { timeout: 15_000 });
  if (opts.theme) {
    for (let i = 0; i < 2; i++) {
      if ((await page.locator("html").getAttribute("data-theme")) === opts.theme) break;
      await page.locator("#nav-theme").click();
    }
    await expect(page.locator("html")).toHaveAttribute("data-theme", opts.theme);
  }
  await expect.poll(() => pointAt(page, "inb-411").then((p) => p !== null), { timeout: 15_000 }).toBe(true);
}

/** Where `text` shows in the first pane's terminal, in page pixels. */
async function pointAt(page: Page, text: string): Promise<{ x: number; y: number } | null> {
  return page.evaluate((needle) => {
    const panes = Object.values((window as unknown as { __reckPanes?: Record<string, { getXterm(): unknown }> }).__reckPanes ?? {});
    for (const p of panes) {
      const term = p.getXterm() as {
        rows: number;
        cols: number;
        element?: HTMLElement;
        buffer: { active: { viewportY: number; length: number; getLine(i: number): { translateToString(t?: boolean): string } | undefined } };
      };
      const screen = term.element?.querySelector(".xterm-screen") as HTMLElement | null;
      if (!screen) continue;
      const box = screen.getBoundingClientRect();
      const b = term.buffer.active;
      for (let y = 0; y < b.length; y++) {
        const col = b.getLine(y)?.translateToString(true).indexOf(needle) ?? -1;
        if (col < 0) continue;
        const row = y - b.viewportY;
        if (row < 0 || row >= term.rows) continue;
        const cw = box.width / term.cols;
        const ch = box.height / term.rows;
        return { x: box.x + (col + 2.5) * cw, y: box.y + (row + 0.5) * ch };
      }
    }
    return null;
  }, text);
}

async function clickLine(page: Page, text: string, mods: Array<"Meta" | "Shift"> = []) {
  const at = (await pointAt(page, text))!;
  await page.mouse.move(at.x - 3, at.y);
  await page.mouse.move(at.x, at.y);
  await page.waitForTimeout(150);
  for (const m of mods) await page.keyboard.down(m);
  await page.mouse.down();
  await page.mouse.up();
  for (const m of [...mods].reverse()) await page.keyboard.up(m);
}

async function shot(page: Page, name: string, target: string) {
  await page.waitForTimeout(350);
  fs.mkdirSync(SHOTS, { recursive: true });
  await page.locator(target).screenshot({ path: path.join(SHOTS, `${name}.png`) });
}

test("the hover tooltip says what ⌘-click and ⇧⌘-click do", async ({ page }) => {
  await boot(page);
  const at = (await pointAt(page, "inb-411"))!;
  await page.mouse.move(at.x - 3, at.y);
  await page.mouse.move(at.x, at.y);
  await expect(page.locator(".reck-link-tooltip")).toHaveText("⌘-click: open the message · ⇧⌘-click: open it in the Inbox");
});

test("⌘-click opens the pop-up with the full body", async ({ page }) => {
  await boot(page);
  await clickLine(page, "inb-411", ["Meta"]);
  const card = page.locator(".notice-card");
  await expect(card).toBeVisible();
  await expect(card.locator(".inbox-msg-title")).toHaveText("Decision page done");
  const body = card.locator(".inbox-msg-body").first();
  await expect(body.locator("strong")).toHaveText("done");
  await expect(body.locator("li")).toHaveCount(14);
  await expect(card.locator("button.inbox-msg-more")).toHaveText("Show the whole message");
  await card.locator("button.inbox-msg-more").click();
  await expect(card.locator("button.inbox-msg-more")).toHaveText("Show less");
  await expect(card.locator(".notice-turn")).toHaveCount(0);
  await shot(page, "01-popup-light", ".notice-card");
  await page.keyboard.press("Escape");
  await expect(card).toHaveCount(0);
});

test("⇧⌘-click opens the Inbox at the message, highlighted", async ({ page }) => {
  await boot(page);
  await clickLine(page, "inb-411", ["Meta", "Shift"]);
  await expect(page.locator(".inbox-card")).toBeVisible();
  await expect(page.locator(".notice-card")).toHaveCount(0);
  const lit = page.locator(".inbox-msg.inbox-msg-focus");
  await expect(lit).toHaveCount(1);
  await expect(lit).toHaveAttribute("data-id", "inb-411");
  await expect(lit).toBeInViewport();
  await shot(page, "02-inbox-at-message-light", ".inbox-card");
});

test("the setting swaps them: with the Inbox view preferred, ⌘-click opens the Inbox", async ({ page }) => {
  await boot(page, { config: { noticeOpens: "inbox" } });
  await clickLine(page, "inb-411", ["Meta"]);
  await expect(page.locator(".inbox-msg.inbox-msg-focus")).toHaveAttribute("data-id", "inb-411");
  await page.keyboard.press("Escape");
  await clickLine(page, "inb-411", ["Meta", "Shift"]);
  await expect(page.locator(".notice-card")).toBeVisible();
});

test("a report opens with Sent and Reply", async ({ page }) => {
  await boot(page);
  await clickLine(page, "inb-412", ["Meta"]);
  const card = page.locator(".notice-card");
  await expect(card.locator(".inbox-msg-title")).toHaveText("finished: the login timeout is fixed");
  const turn = card.locator(".notice-turn");
  await expect(turn.locator(".notice-turn-head").first()).toHaveText("Sent · sent by the orchestrator");
  await expect(turn.locator(".notice-turn-head").nth(1)).toHaveText("Reply");
  const parts = turn.locator(".notice-part .inbox-msg-body");
  await expect(parts).toHaveCount(3);
  await expect(parts.nth(0)).toHaveText("Fix the login timeout, and add a test for it.");
  await expect(parts.nth(1)).toContainText("Fixed: the timeout is now 30 minutes");
  await expect(parts.nth(2)).toContainText("Looking at session.go first.");
  // No remote image loads; a long answer is folded; links open in the browser.
  await expect(turn.locator("img")).toHaveCount(0);
  await expect(turn.locator(".notice-part button.inbox-msg-more")).toHaveCount(1);
  await parts.nth(1).locator("a").click();
  await expect.poll(() => page.evaluate(() => (window as unknown as { __opened: string[] }).__opened)).toEqual(["https://git.example.com/pr/7"]);
  expect(station.unhandled.filter((r) => r.path.startsWith("/chats/window"))).toEqual([]);
  await shot(page, "03-report-light", ".notice-card");
  // Open in Inbox from the pop-up.
  await card.getByRole("button", { name: "Open in Inbox" }).click();
  await expect(page.locator(".inbox-msg.inbox-msg-focus")).toHaveAttribute("data-id", "inb-412");
});

test("an N-new line opens all its messages, newest first", async ({ page }) => {
  await boot(page);
  await clickLine(page, "inb-410,411,412", ["Meta"]);
  const ids = page.locator(".notice-card .notice-item .inbox-msg:not(.notice-part)");
  await expect(ids).toHaveCount(3);
  expect(await ids.evaluateAll((els) => els.map((e) => (e as HTMLElement).dataset.id))).toEqual(["inb-412", "inb-411", "inb-410"]);
});

test("a plain click opens nothing", async ({ page }) => {
  await boot(page);
  await clickLine(page, "inb-411");
  await page.waitForTimeout(500);
  await expect(page.locator(".notice-card")).toHaveCount(0);
  await expect(page.locator(".inbox-card")).toHaveCount(0);
});

test("a line naming another chat's message opens nothing", async ({ page }) => {
  await boot(page);
  await clickLine(page, "inb-999", ["Meta"]);
  await expect(page.locator(".toast, [role=status], [role=alert]").filter({ hasText: "not in this chat's inboxes" }).first()).toBeVisible();
  await clickLine(page, "inb-999", ["Meta", "Shift"]);
  await page.waitForTimeout(400);
  await expect(page.locator(".notice-card")).toHaveCount(0);
  await expect(page.locator(".inbox-card")).toHaveCount(0);
  // Its inbox was never even read.
  expect(station.requests.some((r) => r.path.includes(encodeURIComponent(`@${OTHER.id}`)))).toBe(false);
});

test("pictures in dark: pop-up, report and Inbox at the message", async ({ page }) => {
  await boot(page, { theme: "dark" });
  await clickLine(page, "inb-411", ["Meta"]);
  await expect(page.locator(".notice-card .inbox-msg-body").first()).toBeVisible();
  await shot(page, "11-popup-dark", ".notice-card");
  await page.keyboard.press("Escape");
  await clickLine(page, "inb-412", ["Meta"]);
  await expect(page.locator(".notice-part")).toHaveCount(3);
  await shot(page, "13-report-dark", ".notice-card");
  await page.keyboard.press("Escape");
  await clickLine(page, "inb-412", ["Meta", "Shift"]);
  await expect(page.locator(".inbox-msg.inbox-msg-focus")).toBeVisible();
  await shot(page, "12-inbox-at-message-dark", ".inbox-card");
});

test("a summary entry opens the same view, with Sent and Reply", async ({ page }) => {
  await boot(page);
  await page.locator(".pane-terminal").first().locator(".pane-controls-summaries").click();
  const entry = page.locator(".summaries-panel .summaries-entry").first();
  await expect(entry).toContainText("Wrote the release notes.");
  await entry.click();
  const card = page.locator(".notice-card");
  await expect(card.locator(".inbox-msg-body").first()).toContainText("Wrote the release notes.");
  const parts = card.locator(".notice-part .inbox-msg-body");
  await expect(parts).toHaveCount(2);
  await expect(parts.nth(0)).toHaveText("Write the release notes.");
  await expect(parts.nth(1)).toContainText("Done: the release notes are in docs/release.md.");
  await shot(page, "04-summary-light", ".notice-card");
});
