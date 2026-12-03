import { test, expect } from "@playwright/test";
import { launchApp, type LaunchedApp } from "./harness";
import { mockChat, mockProject, startMockDaemon, type MockDaemon } from "../e2e/mock-daemons";

// Leaving Preferences in the real app: opened from the app menu (as
// Cmd+, does), closed with Esc, Cmd+W and the menu's Cmd+, again. The
// browser e2e (e2e/settings.spec.ts) covers the renderer alone; this one
// goes through the main process and real key events.

let launched: LaunchedApp;
test.afterEach(async () => {
  await launched?.close();
});

/** Leave first launch with saved settings and no daemon to start. */
async function configured(l: LaunchedApp) {
  const w = l.window;
  await expect(w.locator(".settings-card")).toBeVisible({ timeout: 15_000 });
  await w.evaluate(async () => {
    const api = (window as unknown as { reckAPI: { config: { set(k: string, v: unknown): Promise<unknown> } } }).reckAPI;
    await api.config.set("settings", {
      station: { enabled: false, url: "", token: "" },
      local: { enabled: true, port: 1, autoStart: false },
    });
  });
  await w.reload();
  await expect(w.locator(".settings-card")).toHaveCount(0, { timeout: 15_000 });
}

const openFromMenu = (l: LaunchedApp) =>
  l.app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].webContents.send("menu:preferences"));

/** A key press through the window's native input path, like a real key. */
const nativeKey = (l: LaunchedApp, keyCode: string, modifiers: string[] = []) =>
  l.app.evaluate(({ BrowserWindow }, a) => {
    const wc = BrowserWindow.getAllWindows()[0].webContents;
    wc.sendInputEvent({ type: "keyDown", keyCode: a.keyCode, modifiers: a.modifiers as never });
    wc.sendInputEvent({ type: "keyUp", keyCode: a.keyCode, modifiers: a.modifiers as never });
  }, { keyCode, modifiers });

async function openPreferences(l: LaunchedApp) {
  // The menu listener is registered once boot gets far enough. A second
  // menu:preferences would close Settings again, so send only while it
  // is not showing.
  const card = l.window.locator(".settings-card");
  await expect
    .poll(async () => {
      if ((await card.count()) === 0) {
        await openFromMenu(l);
        await l.window.waitForTimeout(500);
      }
      return card.count();
    }, { timeout: 15_000 })
    .toBe(1);
  await l.window.waitForTimeout(300); // nothing else toggles it now
  await expect(card).toHaveCount(1);
}

test("Esc, Cmd+W and the menu's Cmd+, leave Preferences", async () => {
  launched = await launchApp();
  await configured(launched);
  const w = launched.window;

  await openPreferences(launched);
  await w.keyboard.press("Escape");
  await expect(w.locator(".settings-card")).toHaveCount(0);

  await openPreferences(launched);
  await w.mouse.click(5, 300); // an empty part of the window
  await w.keyboard.press("Escape");
  await expect(w.locator(".settings-card")).toHaveCount(0);

  await openPreferences(launched);
  await w.keyboard.press("Meta+w");
  await expect(w.locator(".settings-card")).toHaveCount(0);

  await openPreferences(launched);
  await nativeKey(launched, "Escape");
  await expect(w.locator(".settings-card")).toHaveCount(0);

  await openPreferences(launched);
  await w.mouse.click(5, 300);
  await nativeKey(launched, "Escape");
  await expect(w.locator(".settings-card")).toHaveCount(0);

  await openPreferences(launched);
  await nativeKey(launched, "W", ["meta"]);
  await expect(w.locator(".settings-card")).toHaveCount(0);

  await openPreferences(launched);
  await openFromMenu(launched);
  await expect(w.locator(".settings-card")).toHaveCount(0);
});

test("with a workspace and a focused terminal, Esc and Cmd+W still leave Preferences", async () => {
  const station: MockDaemon = await startMockDaemon({
    machine: "station",
    projects: [mockProject("alpha", "Alpha")],
    chats: [mockChat("station", "alpha", "a1")],
  });
  const local: MockDaemon = await startMockDaemon({ machine: "local:e2e00001", projects: [], chats: [] });
  try {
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
    const term = w.locator(".xterm").first();
    if (await term.count()) await term.click();

    await openPreferences(launched);
    await nativeKey(launched, "Escape");
    await expect(w.locator(".settings-card")).toHaveCount(0);

    await expect(w.locator(".rail")).toContainText("Alpha", { timeout: 15_000 });
    await openPreferences(launched);
    await nativeKey(launched, "W", ["meta"]);
    await expect(w.locator(".settings-card")).toHaveCount(0);
    expect(station.requests.filter((r) => r.method === "DELETE")).toHaveLength(0);
  } finally {
    await station.close();
    await local.close();
  }
});

test("Esc leaves Preferences even when the page never sees the key", async () => {
  launched = await launchApp();
  await configured(launched);
  const w = launched.window;
  // Stand-in for whatever ate the Escape in the installed app: a listener
  // ahead of Settings' own that swallows it.
  await w.evaluate(() =>
    window.addEventListener(
      "keydown",
      (e) => {
        if (e.key === "Escape") e.stopImmediatePropagation();
      },
      true,
    ),
  );
  await openPreferences(launched);
  await nativeKey(launched, "Escape");
  await expect(w.locator(".settings-card")).toHaveCount(0);
});
