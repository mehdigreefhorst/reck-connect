import { beforeEach, describe, expect, it } from "vitest";
import { checkContent, NOTHING, WindowRegistry, type WindowContent } from "./registry";

const project = (id: string): WindowContent => ({ kind: "project", id });
const orch = (id: string): WindowContent => ({ kind: "orchestrator", id });

describe("WindowRegistry", () => {
  let reg: WindowRegistry;
  beforeEach(() => {
    reg = new WindowRegistry();
    reg.add("a");
    reg.add("b");
  });

  it("grants what no window shows", () => {
    expect(reg.claim("a", project("x"))).toEqual({ granted: true });
    expect(reg.contentOf("a")).toEqual(project("x"));
  });

  it("refuses what another window shows, and names that window", () => {
    reg.claim("a", project("x"));
    expect(reg.claim("b", project("x"))).toEqual({ granted: false, owner: "a" });
    expect(reg.contentOf("b")).toEqual(NOTHING);
  });

  it("grants a window its own content again (a reload)", () => {
    reg.claim("a", project("x"));
    expect(reg.claim("a", project("x"))).toEqual({ granted: true });
  });

  it("frees the old content when a window claims something else", () => {
    reg.claim("a", project("x"));
    reg.claim("a", orch("main"));
    expect(reg.claim("b", project("x"))).toEqual({ granted: true });
  });

  it("frees the content of a closed window", () => {
    reg.claim("a", project("x"));
    reg.remove("a");
    expect(reg.claim("b", project("x"))).toEqual({ granted: true });
  });

  it("keeps a project and an orchestrator with the same id apart", () => {
    reg.claim("a", project("x"));
    expect(reg.claim("b", orch("x"))).toEqual({ granted: true });
  });

  it("lets any number of windows show nothing", () => {
    expect(reg.claim("a", NOTHING)).toEqual({ granted: true });
    expect(reg.claim("b", NOTHING)).toEqual({ granted: true });
  });

  it("grants nothing to an unknown window", () => {
    expect(reg.claim("gone", project("x"))).toEqual({ granted: false, owner: null });
    expect(reg.ownerOf(project("x"))).toBeNull();
  });

  it("makes the oldest open window the lead", () => {
    expect(reg.lead()).toBe("a");
    reg.remove("a");
    expect(reg.lead()).toBe("b");
    reg.remove("b");
    expect(reg.lead()).toBeNull();
  });

  it("remembers the window last used", () => {
    reg.touch("a");
    expect(reg.lastUsed()).toBe("a");
    reg.remove("a");
    expect(reg.lastUsed()).toBe("b");
  });

  it("moves content to another window in one step", () => {
    reg.claim("a", project("x"));
    reg.move("a", "b");
    expect(reg.contentOf("a")).toEqual(NOTHING);
    expect(reg.contentOf("b")).toEqual(project("x"));
  });

  it("picks the first project no window shows", () => {
    reg.claim("a", project("x"));
    expect(reg.firstFreeProject(["x", "y", "z"])).toBe("y");
    expect(reg.firstFreeProject(["x"])).toBeNull();
    expect(reg.firstFreeProject([])).toBeNull();
  });
});

describe("checkContent", () => {
  it("accepts the three kinds", () => {
    expect(checkContent({ kind: "none" })).toEqual(NOTHING);
    expect(checkContent({ kind: "project", id: "my-app" })).toEqual(project("my-app"));
    expect(checkContent({ kind: "orchestrator", id: "o_1" })).toEqual(orch("o_1"));
  });

  it.each([null, undefined, "project", {}, { kind: "project" }, { kind: "project", id: "" }, { kind: "project", id: 3 }, { kind: "pane", id: "x" }, { kind: "project", id: "x".repeat(300) }])(
    "refuses %j",
    (raw) => expect(checkContent(raw)).toBeNull(),
  );
});
