// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from "vitest";
import type { OrchestratorInfo, OrchestratorList } from "@proto/proto";
import { mountOrchestratorList, type OrchestratorListApi } from "./orchestrator-list-settings";

const flush = async () => {
  for (let i = 0; i < 8; i++) await Promise.resolve();
};

const FIRST: OrchestratorInfo = { id: "main", name: "Orchestrator", first: true, stoplight: "green" };
const OB: OrchestratorInfo = { id: "o-0000000b", name: "Research", first: false, stoplight: "gray" };

function fakeApi(start: OrchestratorInfo[] = [FIRST, OB]) {
  let list = [...start];
  const answer = (): OrchestratorList => ({ orchestrators: list });
  return {
    listOrchestrators: vi.fn(async () => answer()),
    createOrchestrator: vi.fn(async (name: string) => {
      if (name.trim() === "") throw new Error("an orchestrator's name is 1 to 40 characters");
      const made = { id: "o-0000000c", name, first: false, stoplight: "gray" as const };
      list = [...list, made];
      return made;
    }),
    renameOrchestrator: vi.fn(async (id: string, name: string) => {
      list = list.map((o) => (o.id === id ? { ...o, name } : o));
      return answer();
    }),
    removeOrchestrator: vi.fn(async (id: string) => {
      list = list.filter((o) => o.id !== id);
      return answer();
    }),
  } satisfies OrchestratorListApi;
}

describe("orchestrator list in Settings → Orchestrator", () => {
  let root: HTMLElement;
  const rows = () => [...root.querySelectorAll<HTMLElement>(".orch-list-row")];
  const nameOf = (row: HTMLElement) => row.querySelector<HTMLInputElement>(".orch-list-name")!;
  const status = () => root.querySelector(".orch-list-status")?.textContent ?? "";

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    document.body.appendChild(root);
  });

  it("lists every orchestrator; the first cannot be removed", async () => {
    mountOrchestratorList(root, { api: fakeApi(), confirm: async () => true });
    await flush();
    expect(root.hidden).toBe(false);
    expect(rows().map((r) => nameOf(r).value)).toEqual(["Orchestrator", "Research"]);
    expect(rows()[0].querySelector(".orch-list-remove")).toBeNull();
    expect(rows()[1].querySelector(".orch-list-remove")).not.toBeNull();
  });

  it("adds an orchestrator under a name", async () => {
    const api = fakeApi();
    mountOrchestratorList(root, { api, confirm: async () => true });
    await flush();
    root.querySelector<HTMLInputElement>("#s-orch-new-name")!.value = "Ops";
    root.querySelector<HTMLButtonElement>("#s-orch-add")!.click();
    await flush();
    expect(api.createOrchestrator).toHaveBeenCalledWith("Ops");
    expect(rows().map((r) => nameOf(r).value)).toEqual(["Orchestrator", "Research", "Ops"]);
    expect(root.querySelector<HTMLInputElement>("#s-orch-new-name")!.value).toBe("");
  });

  it("shows why a name was refused", async () => {
    const api = fakeApi();
    mountOrchestratorList(root, { api, confirm: async () => true });
    await flush();
    root.querySelector<HTMLButtonElement>("#s-orch-add")!.click();
    await flush();
    expect(status()).toContain("1 to 40 characters");
    expect(rows()).toHaveLength(2);
  });

  it("renames on change", async () => {
    const api = fakeApi();
    mountOrchestratorList(root, { api, confirm: async () => true });
    await flush();
    const input = nameOf(rows()[1]);
    input.value = "Deep research";
    input.dispatchEvent(new Event("change"));
    await flush();
    expect(api.renameOrchestrator).toHaveBeenCalledWith("o-0000000b", "Deep research");
  });

  it("removes after asking, and not when the user says no", async () => {
    const api = fakeApi();
    const confirm = vi.fn(async () => false);
    mountOrchestratorList(root, { api, confirm });
    await flush();
    rows()[1].querySelector<HTMLButtonElement>(".orch-list-remove")!.click();
    await flush();
    expect(confirm).toHaveBeenCalled();
    expect(api.removeOrchestrator).not.toHaveBeenCalled();
    confirm.mockResolvedValueOnce(true);
    rows()[1].querySelector<HTMLButtonElement>(".orch-list-remove")!.click();
    await flush();
    expect(api.removeOrchestrator).toHaveBeenCalledWith("o-0000000b");
    expect(rows()).toHaveLength(1);
  });

  it("stays hidden on a daemon that has no list", async () => {
    const api = { ...fakeApi(), listOrchestrators: vi.fn(async () => { throw new Error("404"); }) };
    mountOrchestratorList(root, { api, confirm: async () => true });
    await flush();
    expect(root.hidden).toBe(true);
  });
});
