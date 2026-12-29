import { test, expect, type Page } from "@playwright/test";
import { installApp, mockChat, mockProject, startMockDaemon, type MockDaemon } from "./mock-daemons";
import type { Chat } from "../../proto/proto";

// What a click on a project opens (#368): the running and recent chats. The
// older ones fold into one button and cost nothing until they are opened.

const hoursAgo = (h: number) => new Date(Date.now() - h * 3_600_000).toISOString();
const run = (n: string) => mockChat("station", "alpha", n);
const asleep = (n: string, h: number): Chat => ({
  ...run(n),
  state: "asleep",
  last_sleep: { slept_at: hoursAgo(h), reason: "memory_floor" },
});
const line = (text: string) =>
  JSON.stringify({ type: "user", uuid: text, timestamp: hoursAgo(1), message: { role: "user", content: text } }) + "\n";
const leaf = (id: string, names: string[]) => ({
  kind: "leaf",
  id,
  tabs: names.map((n) => ({ id: "t_" + n, paneId: "p_" + n, title: n, kind: "claude", host: "station", sessionId: n })),
  activeTabId: "t_" + names[0],
});

test.describe.configure({ timeout: 60_000 });

let station: MockDaemon;
let local: MockDaemon;
test.afterEach(async () => {
  await station?.close();
  await local?.close();
});

async function open(page: Page, chats: Chat[], layout: unknown, uptimeSec?: number): Promise<void> {
  station = await startMockDaemon({
    machine: "station",
    projects: [mockProject("alpha", "Alpha")],
    chats,
    paneSessions: true,
    uptimeSec,
    transcripts: Object.fromEntries(chats.map((c) => [c.session_id!, line(`said in ${c.name}`)])),
  });
  local = await startMockDaemon({ machine: "local:e2e00001", projects: [], chats: [] });
  await installApp(page, { station, local, config: { layouts_v2: { alpha: layout } } });
  await page.goto("/");
  // The first load compiles the whole app; the station can be busy.
  await expect(page.locator(".rail")).toContainText("Alpha", { timeout: 20_000 });
}
const tabs = (page: Page) => page.locator(".tab .tab-title");
const savedLayout = (page: Page) =>
  page.evaluate(() =>
    JSON.stringify((window as unknown as { __configSets: [string, unknown][] }).__configSets.filter(([k]) => k === "layouts_v2").at(-1)),
  );
const deleted = () => station.requests.filter((r) => r.method === "DELETE").map((r) => r.path);
const transcripts = () => station.requests.filter((r) => r.path.includes("/transcript")).map((r) => r.path.split("/")[4]);

test("older chats open no socket and no transcript until they are clicked", async ({ page }) => {
  const split = { kind: "split", id: "s", dir: "vertical", ratio: 0.5, a: leaf("l1", ["old1", "busy", "recent"]), b: leaf("l2", ["old2"]) };
  await open(page, [asleep("old1", 200), run("busy"), asleep("recent", 3), asleep("old2", 30)], split);
  await expect(tabs(page)).toHaveText(["busy", "recent"]);
  await expect(page.locator(".pane-leaf")).toHaveCount(1);
  await expect.poll(transcripts).toContain("recent");
  // Let two polls pass: nothing may open them behind the user's back.
  await page.waitForTimeout(5000);
  expect([...new Set(station.paneSockets)].sort()).toEqual(["p_busy", "p_recent"]);
  expect(transcripts()).not.toContain("old1");
  expect(transcripts()).not.toContain("old2");

  await page.locator(".tab-older").click();
  await expect(page.locator(".context-menu button")).toHaveText(["old2 · 1 d ago", "old1 · 8 d ago"]);
  if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/older-menu.png` });
  await page.locator(".context-menu button").first().click();
  await expect(page.locator(".pane-leaf")).toHaveCount(2);
  await expect(page.locator(".pane-layout")).toContainText("said in old2");
  await expect(page.locator(".tab-older")).toHaveText(/^1 older/);
  // Opening one saved the layout: the folded tab is still in it.
  const saved = await savedLayout(page);
  for (const n of ["old1", "busy", "recent", "old2"]) expect(saved).toContain(`"t_${n}"`);
});

test("closing a pane-box leaves the older chats in it alone", async ({ page }) => {
  await open(page, [run("busy"), asleep("old1", 200)], leaf("l1", ["busy", "old1"]));
  await page.locator('[data-act="close-leaf"]').click();
  await page.getByRole("button", { name: "Close tab" }).click();
  await expect(page.locator(".older-chats button")).toHaveText(["old1 · 8 d ago"]);
  await expect(page.locator(".empty-state")).toContainText("Nothing ran here in the last 24 hours");
  expect(deleted()).toEqual(["/projects/alpha/panes/p_busy"]);
  if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/older-only.png` });
});

test("an older chat that starts running appears by itself", async ({ page }) => {
  await open(page, [run("busy"), asleep("old1", 200)], leaf("l1", ["busy", "old1"]));
  await expect(tabs(page)).toHaveText(["busy"]);
  station.setChats([run("busy"), run("old1")]);
  await expect(tabs(page)).toHaveText(["busy", "old1"]);
  await expect(page.locator(".tab-older")).toHaveCount(0);
});

test("a chat that is gone does not hold up the project", async ({ page }) => {
  await open(page, [run("busy")], leaf("l1", ["busy", "gone"]));
  await expect(page.locator(".tab-ended")).toHaveText(/gone/, { timeout: 5000 });
  await expect(page.locator(".restoring-layout")).toHaveCount(0);
});

test("a daemon that just started is still given time to bring chats back", async ({ page }) => {
  await open(page, [run("busy")], leaf("l1", ["busy", "slow"]), 5);
  await expect(page.locator(".restoring-layout")).toHaveCount(1);
  station.setChats([run("busy"), run("slow")]);
  await expect(page.locator(".restoring-layout")).toHaveCount(0);
  await expect(tabs(page)).toHaveText(["busy", "slow"]);
  await expect(page.locator(".tab-ended")).toHaveCount(0);
});

test("the keyboard reaches only the chats on screen", async ({ page }) => {
  await open(page, [asleep("old1", 200), asleep("old2", 90)], {
    kind: "split", id: "s", dir: "vertical", ratio: 0.5, a: leaf("l1", ["old1"]), b: leaf("l2", ["old2"]),
  });
  await expect(page.locator(".older-chats button")).toHaveCount(2);
  // A new chat in a project with only older ones keeps their tabs and split.
  await page.keyboard.press("Meta+t");
  await page.locator('[data-kind="claude"]').click();
  await expect(page.locator(".tab")).toHaveCount(1);
  await expect(page.locator(".tab-older")).toHaveText(/^2 older/);
  const saved = await savedLayout(page);
  for (const part of ['"t_old1"', '"t_old2"', '"p_new"', '"split"']) expect(saved).toContain(part);
  // Next tab has nowhere to go; closing asks about the new chat only.
  await page.keyboard.press("Meta+Shift+BracketRight");
  await expect(page.locator(".tab")).toHaveCount(1);
  await page.keyboard.press("Meta+w");
  await page.getByRole("button", { name: "Close tab" }).click();
  await expect(page.locator(".older-chats button")).toHaveCount(2);
  await page.keyboard.press("Meta+w");
  await expect(page.getByRole("button", { name: "Close tab" })).toHaveCount(0);
  expect(deleted()).toEqual(["/projects/alpha/panes/p_new"]);
});

test("the layout cannot be edited while a daemon is asked how old it is", async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((r) => (release = r));
  let asked = 0;
  await page.route("**/health", async (route) => {
    // The first answer starts the app; the next ones wait.
    if (route.request().url().startsWith(station.url) && ++asked > 1) await held;
    await route.continue();
  });
  await open(page, [run("busy"), run("other")], leaf("l1", ["busy", "other", "gone"]));
  await expect.poll(() => asked).toBeGreaterThan(1);
  await page.locator('.tab[data-tab-id="t_other"]').click();
  await expect(page.locator(".tab.active .tab-title")).toHaveText("busy");
  release();
  await expect(page.locator(".tab-ended")).toHaveCount(1);
  await page.locator('.tab[data-tab-id="t_other"]').click();
  await expect(page.locator(".tab.active .tab-title")).toHaveText("other");
});
