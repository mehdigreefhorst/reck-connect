// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { OrchestratorInfo, OrchestratorList } from "@proto/proto";
import { mountOrchestratorList, type OrchestratorListApi } from "./orchestrator-list-settings";

const flush = async () => {
  for (let i = 0; i < 8; i++) await Promise.resolve();
};

const FIRST: OrchestratorInfo = { id: "main", name: "Orchestrator", first: true, stoplight: "green" };
const OB: OrchestratorInfo = { id: "o-0000000b", name: "Research", first: false, stoplight: "gray" };
const OC: OrchestratorInfo = { id: "o-0000000c", name: "Old", first: false, closed: true, stoplight: "gray" };

function fakeApi(start: OrchestratorInfo[] = [FIRST, OB]) {
  let list = [...start];
  const answer = (): OrchestratorList => ({ orchestrators: list });
  return {
    listOrchestrators: vi.fn(async () => answer()),
    createOrchestrator: vi.fn(async (name: string) => {
      if (name.trim() === "") throw new Error("an orchestrator's name is 1 to 40 characters");
      const made = { id: "o-0000000d", name, first: false, stoplight: "gray" as const };
      list = [...list, made];
      return made;
    }),
    renameOrchestrator: vi.fn(async (id: string, name: string) => {
      list = list.map((o) => (o.id === id ? { ...o, name } : o));
      return answer();
    }),
    reopenOrchestrator: vi.fn(async (id: string) => {
      list = list.map((o) => (o.id === id ? { ...o, closed: false } : o));
      return answer();
    }),
  } satisfies OrchestratorListApi;
}

describe("orchestrator list in Settings → Orchestrator", () => {
  let root: HTMLElement;
  const rows = () => [...root.querySelectorAll<HTMLElement>(".orch-list-row")];
  const nameOf = (row: HTMLElement) => row.querySelector<HTMLInputElement>(".orch-list-name")!;
  const status = () => root.querySelector(".orch-list-status")?.textContent ?? "";
  const openSettings = vi.fn(async () => {});

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
    openSettings.mockClear();
  });

  it("lists every orchestrator with a Change… button and no Remove: deleting is in the pop-up only", async () => {
    mountOrchestratorList(root, { api: fakeApi(), openSettings });
    await flush();
    expect(root.hidden).toBe(false);
    expect(rows().map((r) => nameOf(r).value)).toEqual(["Orchestrator", "Research"]);
    expect(root.querySelector(".orch-list-remove")).toBeNull();
    expect(rows().every((r) => r.querySelector(".orch-list-change") !== null)).toBe(true);
  });

  it("Change… opens the same settings pop-up and reads the list again after it", async () => {
    const api = fakeApi();
    mountOrchestratorList(root, { api, openSettings });
    await flush();
    const calls = api.listOrchestrators.mock.calls.length;
    rows()[1].querySelector<HTMLButtonElement>(".orch-list-change")!.click();
    await flush();
    expect(openSettings).toHaveBeenCalledWith({ id: "o-0000000b", name: "Research", first: false });
    expect(api.listOrchestrators.mock.calls.length).toBeGreaterThan(calls);
  });

  it("marks a closed orchestrator and opens it again", async () => {
    const api = fakeApi([FIRST, OB, OC]);
    mountOrchestratorList(root, { api, openSettings });
    await flush();
    const closed = rows()[2];
    expect(closed.classList.contains("orch-list-closed")).toBe(true);
    expect(closed.textContent).toContain("closed");
    expect(rows()[1].querySelector(".orch-list-open")).toBeNull();
    closed.querySelector<HTMLButtonElement>(".orch-list-open")!.click();
    await flush();
    expect(api.reopenOrchestrator).toHaveBeenCalledWith("o-0000000c");
    expect(rows()[2].classList.contains("orch-list-closed")).toBe(false);
  });

  it("adds an orchestrator under a name", async () => {
    const api = fakeApi();
    mountOrchestratorList(root, { api, openSettings });
    await flush();
    root.querySelector<HTMLInputElement>("#s-orch-new-name")!.value = "Ops";
    root.querySelector<HTMLButtonElement>("#s-orch-add")!.click();
    await flush();
    expect(api.createOrchestrator).toHaveBeenCalledWith("Ops");
    expect(rows().map((r) => nameOf(r).value)).toEqual(["Orchestrator", "Research", "Ops"]);
    expect(root.querySelector<HTMLInputElement>("#s-orch-new-name")!.value).toBe("");
  });

  it("shows why a name was refused", async () => {
    mountOrchestratorList(root, { api: fakeApi(), openSettings });
    await flush();
    root.querySelector<HTMLButtonElement>("#s-orch-add")!.click();
    await flush();
    expect(status()).toContain("1 to 40 characters");
    expect(rows()).toHaveLength(2);
  });

  it("renames on change", async () => {
    const api = fakeApi();
    mountOrchestratorList(root, { api, openSettings });
    await flush();
    const input = nameOf(rows()[1]);
    input.value = "Deep research";
    input.dispatchEvent(new Event("change"));
    await flush();
    expect(api.renameOrchestrator).toHaveBeenCalledWith("o-0000000b", "Deep research");
  });

  it("stays hidden on a daemon that has no list", async () => {
    const api = { ...fakeApi(), listOrchestrators: vi.fn(async () => { throw new Error("404"); }) };
    mountOrchestratorList(root, { api, openSettings });
    await flush();
    expect(root.hidden).toBe(true);
  });
});
