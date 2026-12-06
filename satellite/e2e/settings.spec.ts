import { test, expect, type Page } from "@playwright/test";
import { installApp, mockProject as project, startMockDaemon, type MockDaemon } from "./mock-daemons";

// Leaving Preferences without saving.

const PROJECTS = [project("alpha", "Alpha")];
let station: MockDaemon;
let local: MockDaemon;

test.beforeEach(async () => {
  station = await startMockDaemon({ machine: "station", projects: PROJECTS, chats: [] });
  local = await startMockDaemon({ machine: "local:e2e00001", projects: PROJECTS, chats: [] });
});
test.afterEach(async () => {
  await station.close();
  await local.close();
});

/** Open Preferences as the menu's Cmd+, does, once the app has booted. */
async function reopen(page: Page) {
  await expect(page.locator(".rail")).toContainText("Alpha");
  await expect
    .poll(() => page.evaluate(() => typeof (window as unknown as { __openPreferences?: unknown }).__openPreferences))
    .toBe("function");
  await page.evaluate(() => (window as unknown as { __openPreferences: () => void }).__openPreferences());
  await expect(page.locator(".settings-card")).toBeVisible();
}

async function openPreferences(page: Page) {
  await installApp(page, { station, local });
  await page.goto("/");
  await reopen(page);
}

const paneDeletes = (d: MockDaemon) => d.requests.filter((r) => r.method === "DELETE");

test("Esc, Back, Cmd+, and Cmd+W leave Preferences without saving; Cmd+W closes no pane", async ({ page }) => {
  await openPreferences(page);
  await page.keyboard.press("Meta+w");
  await expect(page.locator(".settings-card")).toHaveCount(0);
  await expect(page.locator(".rail")).toContainText("Alpha");
  expect(paneDeletes(station)).toHaveLength(0);
  expect(paneDeletes(local)).toHaveLength(0);

  await reopen(page);
  await page.keyboard.press("Escape");
  await expect(page.locator(".settings-card")).toHaveCount(0);
  await expect(page.locator(".rail")).toContainText("Alpha");

  await reopen(page);
  await page.locator("#s-back").click();
  await expect(page.locator(".settings-card")).toHaveCount(0);

  await reopen(page);
  await page.keyboard.press("Meta+Comma");
  await expect(page.locator(".settings-card")).toHaveCount(0);
});

test("leaving with unsaved changes asks first", async ({ page }) => {
  await openPreferences(page);
  await page.locator("#s-hover-to-focus").click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("alertdialog")).toBeVisible();
  await page.getByRole("button", { name: "Keep editing" }).click();
  await expect(page.locator(".settings-card")).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "Discard" }).click();
  await expect(page.locator(".settings-card")).toHaveCount(0);
});

test("moving idle chats to the updated chat helper: set on the station, applied at once", async ({ page }) => {
  await openPreferences(page);
  const box = page.locator("#s-holder-upgrade-station");
  await expect(box).toBeEnabled();
  // Off until the owner turns it on.
  await expect(box).not.toBeChecked();
  await box.check();
  const idle = page.locator("#s-holder-upgrade-idle-station");
  await expect(idle).toHaveValue("30");
  await idle.fill("45");
  await idle.press("Tab");
  const puts = () => station.requests.filter((r) => r.method === "PUT" && r.path === "/settings/holder-upgrade");
  await expect.poll(() => puts().length).toBe(2);
  expect(puts().map((r) => r.body)).toEqual([{ enabled: true }, { idle_minutes: 45 }]);
  // The Mac's daemon has no helpers: the block says so and stays off.
  await expect(page.locator("#s-holder-upgrade-local")).toBeDisabled();
  await expect(page.locator(".holder-upgrade-host[data-host=local] .holder-upgrade-hint")).toContainText(
    "don't run in pane holders",
  );
  // Applied on the daemon, not part of the form: leaving asks nothing.
  await page.keyboard.press("Escape");
  await expect(page.locator(".settings-card")).toHaveCount(0);
});
