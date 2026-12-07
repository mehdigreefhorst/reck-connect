import { describe, it, expect } from "vitest";
import type { PaneArtifact } from "@proto/proto";
import { gatherOrchestratorArtifacts, type OrchStripSource } from "./artifacts";

function art(id: string, title: string, minute: number): PaneArtifact {
  return {
    url: `https://claude.ai/artifact/test-${id}`,
    title,
    updated_at: new Date(Date.UTC(2026, 11, 6, 12, minute)).toISOString(),
  };
}

function chat(paneId: string, projectName: string, tag: string, title = paneId): OrchStripSource {
  return { host: "station", projectId: projectName.toLowerCase(), paneId, projectTag: tag, projectName, title };
}

const titles = (list: { title: string }[]) => list.map((a) => a.title);

describe("gatherOrchestratorArtifacts", () => {
  it("merges every chat's artifacts, newest first, tagged with their project", () => {
    const reck = chat("p1", "Reck", "RE", "strip work");
    const nexa = chat("p2", "Nexa", "NE", "dashboards");
    const got = gatherOrchestratorArtifacts(
      [
        { source: reck, artifacts: [art("b", "Deploy plan", 30), art("a", "Decisions", 10)] },
        { source: nexa, artifacts: [art("c", "Q4 usage", 20)] },
      ],
      50,
    );
    expect(titles(got)).toEqual(["Deploy plan", "Q4 usage", "Decisions"]);
    expect(got[1]).toMatchObject({ tag: "NE", from: "Nexa / dashboards", sources: [nexa] });
  });

  it("shows an artifact two chats hold once, credited to its latest publisher, removable from both", () => {
    const one = chat("p1", "Reck", "RE", "first");
    const two = chat("p2", "Brain", "BR", "second");
    const got = gatherOrchestratorArtifacts(
      [
        { source: one, artifacts: [art("x", "Shared page", 5)] },
        { source: two, artifacts: [art("x", "Shared page v2", 15)] },
      ],
      50,
    );
    expect(got).toHaveLength(1);
    expect(got[0]).toMatchObject({ title: "Shared page v2", tag: "BR", from: "Brain / second" });
    expect(got[0].sources.map((s) => s.paneId)).toEqual(["p2", "p1"]);
  });

  it("keeps the newest within the limit", () => {
    const src = chat("p1", "Reck", "RE");
    const many = Array.from({ length: 8 }, (_, i) => art(`m${i}`, `n${i}`, i));
    expect(titles(gatherOrchestratorArtifacts([{ source: src, artifacts: many }], 3))).toEqual(["n7", "n6", "n5"]);
  });

  it("the orchestrator's own chat has no tag", () => {
    const own = chat("orch", "", "", "Orchestrator");
    const [chip] = gatherOrchestratorArtifacts([{ source: own, artifacts: [art("o", "Plan", 1)] }], 50);
    expect(chip.tag).toBeUndefined();
    expect(chip.from).toBe("Orchestrator");
  });

  it("nothing in, nothing out; the input is left alone", () => {
    expect(gatherOrchestratorArtifacts([], 50)).toEqual([]);
    const list = [art("b", "B", 2), art("a", "A", 1)];
    const frozen = JSON.stringify(list);
    gatherOrchestratorArtifacts([{ source: chat("p", "P", "P"), artifacts: list }], 1);
    expect(JSON.stringify(list)).toBe(frozen);
  });
});

describe("mergeStrips", () => {
  it("adds the chips of chats on other machines to the daemon's, one per artifact, newest first, capped", async () => {
    const { mergeStrips } = await import("./artifacts");
    const station = chat("p1", "Reck", "RE");
    const mac = { ...chat("p9", "Notes", "NO"), host: "local" as const };
    const fromDb = gatherOrchestratorArtifacts([{ source: station, artifacts: [art("A", "A", 10), art("B", "B", 30)] }], 0);
    const fromMac = gatherOrchestratorArtifacts([{ source: mac, artifacts: [art("C", "C", 20), art("A", "A", 40)] }], 0);
    const got = mergeStrips(fromDb, fromMac, 3);
    expect(titles(got)).toEqual(["A", "B", "C"]);
    expect(got[0].sources.map((x) => x.paneId)).toEqual(["p9", "p1"]);
    expect(got[0].tag).toBe("NO");
    expect(titles(mergeStrips(fromDb, fromMac, 2))).toEqual(["A", "B"]);
  });
});
