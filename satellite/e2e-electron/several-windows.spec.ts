import { expect, test, type Page } from "@playwright/test";
import type { Chat } from "../../proto/proto";
import { mockProject, startMockDaemon, type MockDaemon } from "../e2e/mock-daemons";
import { launchApp, type LaunchedApp } from "./harness";

// Several Reck windows (#332) in the real app: what each may show, jumping
// to the window that has it, closing, and one orchestrator per window.

const PROJECTS = [mockProject("alpha", "alpha"), mockProject("beta", "beta")];
const chat = (id: string): Chat =>
  ({
    id: `station|${id}|s:1`, machine: "station", project_id: id, project_name: id, name: `chat ${id}`, kind: "claude",
    state: "running", awake: true, last_active_at: "2026-12-10T10:00:00Z", pane_id: `p_${id}`,
  }) as Chat;

let launched: LaunchedApp;
let station: MockDaemon;
let local: MockDaemon;

type Api = {
  config: { set(k: string, v: unknown): Promise<boolean>; get(k: string): Promise<unknown> };
  layout: { save(id: string, t: unknown): Promise<boolean> };
  windows: { open(c: unknown): Promise<string>; state(): { lead: boolean; count: number } };
};
const api = <T>(page: Page, fn: (a: Api) => T): Promise<Awaited<T>> =>
  page.evaluate(`(${fn.toString()})(window.reckAPI)`) as Promise<Awaited<T>>;
const titles = async () => Promise.all(launched.app.windows().map((w) => w.title()));
const clickProject = (page: Page, id: string) => page.locator(`.rail-item[data-project-id="${id}"]`).click();
const focusedTitle = () =>
  launched.app.evaluate(({ BrowserWindow }) => BrowserWindow.getFocusedWindow()?.getTitle() ?? null);

/** Right-click a project and open it in its own window. */
async function openInNewWindow(page: Page, id: string): Promise<Page> {
  const next = launched.app.waitForEvent("window");
  await page.locator(`.rail-item[data-project-id="${id}"]`).click({ button: "right" });
  await page.getByText("Open in new window").click();
  const win = await next;
  await win.waitForLoadState("domcontentloaded");
  return win;
}

/** The first orchestrator asks to show alpha's chat, as the daemon passes it on. */
function pushShow(): void {
  station.pushView({
    orchestrators: [
      { id: "main", name: "Orchestrator", first: true, stoplight: "gray", placed: [], show: { seq: 5, chat_id: "station|alpha|s:1" } },
      { id: "o-2", name: "Research", first: false, stoplight: "gray", placed: [] },
    ],
  } as never);
}

test.beforeEach(async () => {
  const chats = PROJECTS.map((p) => chat(p.id));
  station = await startMockDaemon({
    machine: "station", projects: PROJECTS, chats, extraOrchestrators: [{ id: "o-2", name: "Research" }],
    paneReplay: "hello\r\n\x1b[6n", // it also asks where the cursor is
  });
  local = await startMockDaemon({ machine: "local:mac", projects: [], chats: [] });
  launched = await launchApp();
  await launched.window.evaluate(
    async ({ url, port }) => {
      const a = (window as unknown as { reckAPI: Api }).reckAPI;
      await a.config.set("station.token", "e2e-station");
      await a.config.set("settings", { station: { enabled: true, url }, local: { enabled: true, port, autoStart: false } });
    },
    { url: station.url, port: local.port },
  );
  await launched.window.reload();
  await expect.poll(() => launched.window.title()).toBe("alpha");
});

test.afterEach(async () => {
  await launched?.close();
  await station?.close();
  await local?.close();
});

test("a project opens in its own window; picking it elsewhere jumps to that window", async () => {
  const a = launched.window;
  const b = await openInNewWindow(a, "beta");
  await expect.poll(titles).toEqual(["alpha", "beta"]);
  await clickProject(a, "beta");
  await expect.poll(focusedTitle).toBe("beta");
  expect(await a.title()).toBe("alpha");
  expect(await api(a, (x) => x.windows.state())).toMatchObject({ lead: true, count: 2 });
  expect(await api(b, (x) => x.windows.state())).toMatchObject({ lead: false, count: 2 });
});

test("opening this window's own project elsewhere moves it, and this one takes a free project", async () => {
  await openInNewWindow(launched.window, "alpha");
  await expect.poll(titles).toEqual(["beta", "alpha"]);
});

test("a window keeps its project over a reload", async () => {
  const b = await openInNewWindow(launched.window, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  await b.reload();
  await expect.poll(() => b.title()).toBe("beta");
  expect(await launched.window.title()).toBe("alpha");
});

test("only the window that shows a project may save its layout", async () => {
  const a = launched.window;
  const b = await openInNewWindow(a, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  expect(await api(a, (x) => x.layout.save("beta", null))).toBe(false);
  expect(await api(b, (x) => x.layout.save("beta", null))).toBe(true);
});

test("closing one window leaves the other, which then leads", async () => {
  const a = launched.window;
  const b = await openInNewWindow(a, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  await launched.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows().find((w) => w.getTitle() === "alpha")!.close(),
  );
  await expect.poll(() => launched.app.windows().length).toBe(1);
  expect(await api(b, (x) => x.windows.state())).toMatchObject({ lead: true, count: 1 });
  await clickProject(b, "alpha");
  await expect.poll(() => b.title()).toBe("alpha");
});

test("each window has its own orchestrator; a Show moves only the right one", async () => {
  const a = launched.window;
  const b = await openInNewWindow(a, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  await a.getByRole("button", { name: "Orchestrate" }).first().click();
  await expect.poll(() => a.title()).toBe("Orchestrator");
  await b.getByRole("button", { name: "Orchestrate" }).first().click();
  await expect.poll(() => b.title()).toBe("Research");
  // The other's tab jumps there instead of switching.
  await b.locator(".tab-pinned", { hasText: "Orchestrator" }).click();
  await expect.poll(focusedTitle).toBe("Orchestrator");
  expect(await b.title()).toBe("Research");
});

test("with several windows and none on it, a Show only marks the orchestrator", async () => {
  const a = launched.window;
  const b = await openInNewWindow(a, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  // The channel's first view is old news; wait until it is in.
  await expect.poll(() => station.channelMessages.length).toBeGreaterThan(1);
  pushShow();
  await expect(a.locator(".rail-orchestrate-marked")).toHaveCount(1);
  await expect(b.locator(".rail-orchestrate-marked")).toHaveCount(1);
  expect(await titles()).toEqual(["alpha", "beta"]);
  await a.locator(".rail-orchestrate").click();
  await expect.poll(() => a.title()).toBe("Orchestrator");
  await expect(a.locator(".tab.active", { hasText: "chat alpha" })).toHaveCount(1);
  await expect(b.locator(".rail-orchestrate-marked")).toHaveCount(0);
});

test("with one window, a Show switches it, as before", async () => {
  await expect.poll(() => station.channelMessages.length).toBeGreaterThan(0);
  pushShow();
  await expect.poll(() => launched.window.title()).toBe("Orchestrator");
  await expect(launched.window.locator(".tab.active", { hasText: "chat alpha" })).toHaveCount(1);
});

test("a chat live in two windows has one size: the window clicked last sets it", async () => {
  const a = launched.window;
  const b = await openInNewWindow(a, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  await launched.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows().find((w) => w.getTitle() === "beta")!.setSize(900, 700),
  );
  await expect.poll(() => station.paneResizes.some((r) => r.startsWith("p_alpha "))).toBe(true);
  const sizeInA = station.paneResizes.filter((r) => r.startsWith("p_alpha ")).at(-1);
  const answers = () => station.paneInputs.filter((t) => /^\x1b\[\d+;\d+R$/.test(t)).length;

  // b opens Orchestrate, where alpha's chat is live too.
  await b.locator(".rail-orchestrate").click();
  await expect.poll(() => b.title()).toBe("Orchestrator");
  await b.locator(".tab", { hasText: "chat alpha" }).first().click();
  const label = (p: Page) => p.locator(".pane-size-label:visible");
  await expect(label(b)).toHaveText("Sized for alpha. Click to fit this window");
  await expect(label(a)).toHaveCount(0);
  const before = answers();
  station.paneInputs.length = 0;
  // Focusing the follower must not resize the chat.
  await b.bringToFront();
  await b.waitForTimeout(800);
  expect(station.paneResizes.filter((r) => r.startsWith("p_alpha ")).at(-1)).toBe(sizeInA);
  expect(station.paneInputs.filter((t) => t === "\x0c")).toEqual([]);
  expect(before).toBeGreaterThan(0);

  await label(b).click();
  await expect(label(a)).toHaveText("Sized for Orchestrator. Click to fit this window");
  await expect(label(b)).toHaveCount(0);
  await expect.poll(() => station.paneResizes.filter((r) => r.startsWith("p_alpha ")).at(-1)).not.toBe(sizeInA);

  // Closing the owner hands the size back.
  await launched.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows().find((w) => w.getTitle() === "Orchestrator")!.close(),
  );
  await expect(label(a)).toHaveCount(0);
  await expect.poll(() => station.paneResizes.filter((r) => r.startsWith("p_alpha ")).at(-1)).toBe(sizeInA);
});

test("after a quit every window comes back on what it showed, where it was", async () => {
  const b = await openInNewWindow(launched.window, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  await launched.window.locator(".rail-orchestrate").click();
  await expect.poll(() => launched.window.title()).toBe("Orchestrator");
  await launched.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows().find((w) => w.getTitle() === "beta")!.setBounds({ x: 300, y: 200, width: 900, height: 700 }),
  );
  await b.waitForTimeout(800);
  const bounds = () =>
    launched.app.evaluate(({ BrowserWindow }) =>
      BrowserWindow.getAllWindows().find((w) => w.getTitle() === "beta")!.getBounds(),
    );
  const was = await bounds();
  const { userDataDir } = launched;
  await launched.app.close();

  launched = await launchApp({ userDataDir });
  await expect.poll(async () => (await titles()).sort(), { timeout: 15_000 }).toEqual(["Orchestrator", "beta"]);
  const now = await bounds();
  expect({ width: now.width, height: now.height }).toEqual({ width: was.width, height: was.height });
  // A window manager may shift a restored window by its frame.
  expect(Math.abs(now.x - was.x)).toBeLessThan(40);
  expect(Math.abs(now.y - was.y)).toBeLessThan(40);
});

test("a window that was closed does not come back", async () => {
  const b = await openInNewWindow(launched.window, "beta");
  await expect.poll(() => b.title()).toBe("beta");
  await launched.app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows().find((w) => w.getTitle() === "beta")!.close(),
  );
  await expect.poll(() => launched.app.windows().length).toBe(1);
  const { userDataDir } = launched;
  await launched.app.close();
  launched = await launchApp({ userDataDir });
  await expect.poll(titles, { timeout: 15_000 }).toEqual(["alpha"]);
});
