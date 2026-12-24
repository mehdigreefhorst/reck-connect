import { test, expect, type Locator, type Page } from "@playwright/test";
import { installApp, mockProject as project, startMockDaemon, type MockDaemon } from "./mock-daemons";

// The toggles in dialogs must look chosen when they are. Unit tests see only
// the class; a broader button rule once outranked the chosen style, so this
// reads the painted colours.

const PROJECTS = [project("alpha", "Alpha")];
let station: MockDaemon;
let local: MockDaemon;

test.beforeEach(async ({ page }) => {
  station = await startMockDaemon({ machine: "station", projects: PROJECTS, chats: [] });
  local = await startMockDaemon({ machine: "local:e2e00001", projects: PROJECTS, chats: [] });
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
});
test.afterEach(async () => {
  await station.close();
  await local.close();
});

async function openDialog(page: Page) {
  await page.evaluate(async () => {
    const path = "/src/ui/close-orchestrator-dialog.ts";
    const { askChatFates } = await import(/* @vite-ignore */ path);
    const row = { host: "station", projectId: "alpha", projectName: "Alpha", sleeping: false };
    void askChatFates("Session", [
      { ...row, chatId: "a", paneId: "p_a", title: "first" },
      { ...row, chatId: "b", paneId: "p_b", title: "second" },
    ]);
  });
  await expect(page.locator(".close-orch")).toBeVisible();
}

const chip = (page: Page, chat: string, fate: string) =>
  page.locator(`[data-chat="${chat}"] button[data-fate="${fate}"]`);

/** Filled, not just marked: an unchosen chip has no background. */
async function expectChosen(chip: Locator) {
  await expect(chip).toHaveAttribute("aria-pressed", "true");
  await expect(chip).not.toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
}
async function expectNotChosen(chip: Locator) {
  await expect(chip).toHaveAttribute("aria-pressed", "false");
  await expect(chip).toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
}

test("a clicked choice looks chosen, and the one before it no longer does", async ({ page }) => {
  await openDialog(page);
  await expectChosen(chip(page, "a", "leave"));

  await chip(page, "a", "sleep").click();
  await expectChosen(chip(page, "a", "sleep")); // pointer still on it
  await page.mouse.move(0, 0);
  await expectChosen(chip(page, "a", "sleep"));
  await expectNotChosen(chip(page, "a", "leave"));
  await expectChosen(chip(page, "b", "leave"));
});

test("Close all shows every chat as chosen to close", async ({ page }) => {
  await openDialog(page);
  await page.locator('.close-orch button[data-action="all-close"]').click();
  for (const chat of ["a", "b"]) {
    await expectChosen(chip(page, chat, "close"));
    await expectNotChosen(chip(page, chat, "leave"));
  }
});
