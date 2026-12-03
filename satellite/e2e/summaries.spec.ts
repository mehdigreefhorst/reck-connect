import { test, expect } from "@playwright/test";
import type { ChatSummary } from "../../proto/proto";
import {
  installApp,
  mockChat as chat,
  mockProject as project,
  startMockDaemon,
  type MockDaemon,
} from "./mock-daemons";

// The summaries corner button and panel on a Claude pane, against the
// stand-in daemons.

const LOCAL = "local:e2e00001";
const A1 = chat("station", "alpha", "a1");

function history(n: number): ChatSummary[] {
  const base = Date.UTC(2026, 11, 3, 10, 0);
  return Array.from({ length: n }, (_, i) => ({
    at: new Date(base - i * 60_000).toISOString().replace(".000", ""),
    trigger: i === 0 ? "report" : "settle",
    outcome: i === 0 ? "finished" : "",
    kind: i === 3 ? "excerpt" : "summary",
    text: `Summary number ${i}.\nDecisions for you: none`,
  }));
}

let station: MockDaemon;
let local: MockDaemon;
test.afterEach(async () => {
  await station?.close();
  await local?.close();
});

test("summaries panel opens from the corner, pages older entries and runs Summarise now", async ({ page }) => {
  station = await startMockDaemon({
    machine: "station",
    projects: [project("alpha", "Alpha")],
    chats: [A1],
    summaries: { [A1.id]: history(25) },
  });
  local = await startMockDaemon({ machine: LOCAL, projects: [], chats: [] });
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");

  const button = page.locator(".pane-terminal .pane-controls-summaries").first();
  await expect(button).toBeVisible();
  const chatListsBefore = station.requests.filter((r) => r.method === "GET" && r.path.split("?")[0] === "/chats").length;
  await button.click();
  const panel = page.locator(".summaries-panel");
  await expect(panel).toBeVisible();
  await expect(button).toHaveAttribute("aria-pressed", "true");
  const entries = panel.locator(".summaries-entry");
  // The latest alone, then the next nine.
  await expect(entries).toHaveCount(10);
  const firstLoads = station.requests.filter((r) => r.path.startsWith("/chats/summaries?"));
  expect(new URL(firstLoads[0].path, "http://x").searchParams.get("limit")).toBe("1");
  expect(new URL(firstLoads[1].path, "http://x").searchParams.get("limit")).toBe("9");
  expect(firstLoads[0].path).not.toContain("chat=");
  // Opening the panel does not list every chat.
  expect(station.requests.filter((r) => r.method === "GET" && r.path.split("?")[0] === "/chats").length).toBe(chatListsBefore);
  await expect(entries.first().locator(".summaries-text")).toHaveText("Summary number 0.\nDecisions for you: none");
  await expect(entries.first().locator(".summaries-outcome")).toHaveText("finished");
  await expect(entries.nth(3).locator(".summaries-excerpt")).toBeVisible();

  // Scrolling to the end loads older ones, ten at a time.
  const scrollToEnd = () =>
    panel.locator(".summaries-list").evaluate((el) => {
      el.scrollTop = el.scrollHeight;
      el.dispatchEvent(new Event("scroll"));
    });
  await scrollToEnd();
  await expect(entries).toHaveCount(20);
  const older = station.requests.filter((r) => r.path.startsWith("/chats/summaries?") && r.path.includes("limit=10"));
  expect(older[0]?.path).toContain("before=" + encodeURIComponent(history(25)[9].at));
  await scrollToEnd();
  await expect(entries).toHaveCount(25);

  // Summarise now: writing shows, then the new summary arrives on the next poll.
  await panel.locator(".summaries-now").click();
  await expect(panel.locator(".summaries-writing")).toHaveText("Writing summary…");
  expect(station.requests.some((r) => r.method === "POST" && r.path === "/chats/summaries/now")).toBe(true);
  await expect(entries.first().locator(".summaries-text")).toHaveText("Fresh summary.", { timeout: 10_000 });
  await expect(panel.locator(".summaries-writing")).toHaveCount(0);

  // Esc closes it; the button clicks open and close it again.
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(button).toHaveAttribute("aria-pressed", "false");
  await button.click();
  await expect(panel).toBeVisible();
  await button.click();
  await expect(panel).toHaveCount(0);
  expect(station.unhandled.filter((r) => r.path.startsWith("/chats/summaries"))).toEqual([]);
});
