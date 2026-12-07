import { test, expect, type Page } from "@playwright/test";
import type { OrchArtifact, PaneArtifact } from "../../proto/proto";
import {
  installApp,
  mockChat as chat,
  mockProject as project,
  startMockDaemon,
  ORCH_PANE,
  type MockDaemon,
} from "./mock-daemons";

// The orchestrator's artifact strip: it gathers the strips of the chats in
// its view, from both machines, newest first, each chip tagged with its
// project. Removing a chip there takes it off the chat's own strip.

const LOCAL = "local:e2e00001";
const PROJECTS = [project("alpha", "Alpha"), project("beta", "Beta")];
const A1 = chat("station", "alpha", "a1");
const N1 = chat(LOCAL, "beta", "n1");

function art(id: string, title: string, minute: number): PaneArtifact {
  return {
    url: `https://claude.ai/artifact/${id}`,
    title,
    updated_at: new Date(Date.UTC(2026, 11, 6, 12, minute)).toISOString(),
  };
}
const ALPHA_OLD = art("ALPHAOLD0001", "Alpha decisions", 1);
const ALPHA_NEW = art("ALPHANEW0001", "Alpha deploy plan", 30);
const BETA = art("BETA00000001", "Beta usage dashboard", 20);
const OWN = art("ORCHOWN00001", "Orchestrator overview", 10);

let station: MockDaemon;
let local: MockDaemon;
const open: MockDaemon[] = [];
test.afterEach(async () => {
  for (const d of open.splice(0)) await d.close();
});

async function boot(page: Page, limit?: number, orchestratorStrip?: OrchArtifact[]) {
  station = await startMockDaemon({
    machine: "station",
    projects: PROJECTS,
    chats: [A1],
    artifacts: { [A1.pane_id!]: [ALPHA_NEW, ALPHA_OLD], [ORCH_PANE]: [OWN] },
    orchestratorStrip,
  });
  local = await startMockDaemon({ machine: LOCAL, projects: PROJECTS, chats: [N1], artifacts: { [N1.pane_id!]: [BETA] } });
  open.push(station, local);
  if (limit !== undefined) {
    await fetch(`${station.url}/settings/artifacts`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ max_per_orchestrator: limit }),
    });
  }
  await installApp(page, { station, local });
  await page.goto("/");
  await expect(page.locator(".rail")).toContainText("Alpha");
  await page.locator(".rail-orchestrate").click();
  await expect(page.locator(".tab").first()).toContainText("Orchestrator");
}

// Split format: the orchestrator on the left, the chat in view on the right.
const orchStrip = (page: Page) => page.locator(`[data-leaf-id="l_orch"] .artifact-strip`);
const chatStrip = (page: Page) => page.locator(`[data-leaf-id="l_orch_chats"] .artifact-strip:visible`);
const chipTitles = (page: Page) => orchStrip(page).locator(".artifact-chip-title");

test("the orchestrator's strip gathers its chats' artifacts from both machines, newest first, tagged", async ({ page }) => {
  await boot(page);
  await expect(chipTitles(page)).toHaveText(
    [ALPHA_NEW.title, BETA.title, OWN.title, ALPHA_OLD.title],
    { timeout: 15_000 },
  );
  const tags = orchStrip(page).locator(".artifact-chip-tag");
  // Its own chip has no tag; the others carry the mini rail's initials.
  await expect(tags).toHaveText(["al", "be", "al"]);
  // A Mac chat's tag is outlined as on its tab.
  await expect(tags.nth(1)).toHaveAttribute("data-host", "local");
  await expect(orchStrip(page).locator(".artifact-chip-open").nth(1)).toHaveAttribute("title", /from beta \/ n1/i);
});

test("removing a chip on the orchestrator's strip takes it off the chat's strip", async ({ page }) => {
  await boot(page);
  await expect(chipTitles(page)).toHaveCount(4, { timeout: 15_000 });
  const chip = orchStrip(page).locator(".artifact-chip").nth(1);
  await chip.hover();
  await chip.locator(".artifact-chip-remove").click();
  await expect(chipTitles(page)).toHaveText([ALPHA_NEW.title, OWN.title, ALPHA_OLD.title]);
  // The Mac chat's daemon was told, for that chat's pane.
  await expect
    .poll(() => local.requests.find((r) => r.method === "POST" && r.path.endsWith("/artifacts/remove"))?.path)
    .toBe(`/projects/beta/panes/${N1.pane_id}/artifacts/remove`);
  expect(station.requests.some((r) => r.method === "POST" && r.path.endsWith("/artifacts/remove"))).toBe(false);
  // A few polls later it is still gone.
  await page.waitForTimeout(2500);
  await expect(chipTitles(page)).toHaveText([ALPHA_NEW.title, OWN.title, ALPHA_OLD.title]);
});

test("a chip the chat dismisses leaves the orchestrator's strip too", async ({ page }) => {
  await boot(page);
  await expect(chipTitles(page)).toHaveCount(4, { timeout: 15_000 });
  station.setArtifacts(A1.pane_id!, [ALPHA_OLD]);
  await expect(chipTitles(page)).toHaveText([BETA.title, OWN.title, ALPHA_OLD.title], { timeout: 6_000 });
});

test("the chats beside the orchestrator show their own strips", async ({ page }) => {
  await boot(page);
  // Bring the station chat into the right-hand side.
  await page.locator(`.tab[data-tab-id="o_${A1.id}"]`).click();
  await expect(chatStrip(page).locator(".artifact-chip-title")).toHaveText(
    [ALPHA_NEW.title, ALPHA_OLD.title],
    { timeout: 15_000 },
  );
  // No tags there: they are the chat's own.
  await expect(chatStrip(page).locator(".artifact-chip-tag")).toHaveCount(0);
});

test("the orchestrator's strip shows at most its limit, the newest", async ({ page }) => {
  await boot(page, 2);
  await expect(chipTitles(page)).toHaveText([ALPHA_NEW.title, BETA.title], { timeout: 15_000 });
});

// Step 3 of the Reck database: a station with reck.db answers the strip
// with one query; the app shows it, adds the chips of Mac chats (which that
// database does not hold) and tells the daemon its panel.
test("with reck.db the orchestrator's strip comes from the daemon, Mac chats added, and the app sends its panel", async ({ page }) => {
  const fromDb: OrchArtifact = {
    ...art("FROMDB000001", "Only in the database", 40),
    sources: [{ chat_id: A1.id, updated_at: new Date(Date.UTC(2026, 11, 6, 12, 40)).toISOString() }],
  };
  await boot(page, undefined, [fromDb]);
  // The station's own gathered chips (ALPHA_*, OWN) are not shown: the
  // database is the truth for station chats. BETA is the Mac chat's.
  await expect(chipTitles(page)).toHaveText([fromDb.title, BETA.title], { timeout: 15_000 });
  const tags = orchStrip(page).locator(".artifact-chip-tag");
  await expect(tags).toHaveText(["al", "be"]);
  await expect(tags.nth(1)).toHaveAttribute("data-host", "local");
  const panels = () => station.requests.filter((r) => r.method === "PUT" && r.path === "/orchestrator/panel");
  await expect.poll(() => panels().length).toBeGreaterThan(0);
  const last = panels().at(-1)!.body as { chat_ids: string[] };
  expect([...last.chat_ids].sort()).toEqual([A1.id, N1.id].sort());
});
