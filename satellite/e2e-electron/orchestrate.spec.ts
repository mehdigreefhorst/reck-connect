import { test, expect } from "@playwright/test";
import { launchApp, type LaunchedApp } from "./harness";

// The orchestrator's "show this chat" must put the app in front of the
// user even when its window is tucked away. The renderer side (a Show
// message opens the view, activates the tab and asks for a raise) is
// covered in e2e/orchestrate.spec.ts; this covers the part only the real
// app has: the main process restoring and focusing the window.

let launched: LaunchedApp;
test.afterEach(async () => {
  await launched?.close();
});

const mainWindowState = (l: LaunchedApp) =>
  l.app.evaluate(({ BrowserWindow }) => {
    const w = BrowserWindow.getAllWindows()[0];
    return { minimized: w.isMinimized(), visible: w.isVisible() };
  });

test("window:raise restores a minimised main window", async () => {
  launched = await launchApp();
  await launched.app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].minimize());
  await expect.poll(async () => (await mainWindowState(launched)).minimized).toBe(true);

  const res = await launched.window.evaluate(() =>
    (window as unknown as { reckAPI: { windows: { raise(id?: string): Promise<{ ok: boolean }> } } }).reckAPI.windows.raise(),
  );
  expect(res).toEqual({ ok: true });
  await expect.poll(async () => await mainWindowState(launched)).toEqual({ minimized: false, visible: true });
});

test("window:raise for a pane with no popout raises the main window; a malformed id is refused", async () => {
  launched = await launchApp();
  await launched.app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].minimize());
  await expect.poll(async () => (await mainWindowState(launched)).minimized).toBe(true);

  const api = (id: unknown) =>
    launched.window.evaluate(
      (paneId) =>
        (window as unknown as { reckAPI: { windows: { raise(id?: unknown): Promise<{ ok: boolean }> } } }).reckAPI.windows.raise(paneId),
      id,
    );
  expect(await api("../../etc")).toEqual({ ok: false });
  expect((await mainWindowState(launched)).minimized).toBe(true);
  expect(await api("p_abc123")).toEqual({ ok: true });
  await expect.poll(async () => (await mainWindowState(launched)).minimized).toBe(false);
});
