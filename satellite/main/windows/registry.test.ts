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

  it("lets go of what a window showed", () => {
    reg.claim("a", project("x"));
    reg.release("a");
    expect(reg.claim("b", project("x"))).toEqual({ granted: true });
    expect(reg.contentOf("a")).toEqual(NOTHING);
  });
});

describe("claimFirst", () => {
  let reg: WindowRegistry;
  beforeEach(() => {
    reg = new WindowRegistry();
    reg.add("a");
    reg.add("b");
  });

  it("takes the first free one of the list", () => {
    reg.claim("a", project("x"));
    expect(reg.claimFirst("b", [project("x"), project("y")])).toEqual({ granted: project("y"), owner: null, show: null });
    expect(reg.contentOf("b")).toEqual(project("y"));
  });

  it("prefers the first in the list over what the window has", () => {
    reg.claim("a", project("x"));
    expect(reg.claimFirst("a", [project("y"), project("x")]).granted).toEqual(project("y"));
  });

  it("keeps what the window had when all are taken, and names the owner last used", () => {
    reg.add("c");
    reg.claim("a", orch("main"));
    reg.claim("c", orch("two"));
    reg.claim("b", project("x"));
    reg.touch("a");
    expect(reg.claimFirst("b", [orch("two"), orch("main")])).toEqual({ granted: null, owner: "a", show: null });
    expect(reg.contentOf("b")).toEqual(project("x"));
  });

  it("grants nothing from an empty list", () => {
    expect(reg.claimFirst("a", [])).toEqual({ granted: null, owner: null, show: null });
  });
});

describe("Show and marks", () => {
  let reg: WindowRegistry;
  beforeEach(() => {
    reg = new WindowRegistry();
    reg.add("a");
  });

  it("with one window, it may always act (as before)", () => {
    reg.claim("a", project("x"));
    expect(reg.routeShow("a", "main", "m|1")).toBe(true);
    expect(reg.snapshot("a").marks).toEqual([]);
  });

  it("with several, only the window on that orchestrator acts", () => {
    reg.add("b");
    reg.claim("b", orch("main"));
    expect(reg.routeShow("a", "main", "m|1")).toBe(false);
    expect(reg.routeShow("b", "main", "m|1")).toBe(true);
    expect(reg.snapshot("a").marks).toEqual([]);
  });

  it("with several and none on it, it is marked, and opening it gives the chat once", () => {
    reg.add("b");
    expect(reg.routeShow("a", "main", "m|1")).toBe(false);
    expect(reg.routeShow("b", "main", "m|2")).toBe(false);
    expect(reg.snapshot("a").marks).toEqual(["main"]);
    expect(reg.claimFirst("a", [orch("main")]).show).toBe("m|2");
    expect(reg.snapshot("b").marks).toEqual([]);
    expect(reg.claimFirst("a", [orch("main")]).show).toBeNull();
  });

  it("lets a window that is gone do nothing", () => {
    expect(reg.routeShow("gone", "main", "m|1")).toBe(false);
    expect(reg.snapshot("a").marks).toEqual([]);
  });
});

describe("snapshot", () => {
  it("tells a window what it shows, whether it leads, and which orchestrators others show", () => {
    const reg = new WindowRegistry();
    reg.add("a");
    reg.add("b");
    reg.claim("a", orch("main"));
    reg.claim("b", project("x"));
    expect(reg.snapshot("a")).toEqual({ content: orch("main"), lead: true, count: 2, orchestratorsElsewhere: [], marks: [] });
    expect(reg.snapshot("b")).toEqual({ content: project("x"), lead: false, count: 2, orchestratorsElsewhere: ["main"], marks: [] });
  });
});

describe("may save a project's layout", () => {
  it("only the window that shows it", () => {
    const reg = new WindowRegistry();
    reg.add("a");
    reg.add("b");
    reg.claim("a", project("x"));
    expect(reg.maySaveLayout("a", "x")).toBe(true);
    expect(reg.maySaveLayout("b", "x")).toBe(false);
    expect(reg.maySaveLayout("a", "y")).toBe(false);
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
