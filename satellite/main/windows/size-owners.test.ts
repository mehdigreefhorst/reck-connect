import { beforeEach, describe, expect, it } from "vitest";
import { SizeOwners } from "./size-owners";

// Terminals "a" and "b" show the same chat "c" in two windows.
describe("SizeOwners", () => {
  let o: SizeOwners;
  beforeEach(() => {
    o = new SizeOwners();
  });
  const role = (t: string) => o.roleOf(t);

  it("a lone visible terminal sets the size and answers", () => {
    o.attach("a", "c", true);
    expect(role("a")).toEqual({ owner: null, size: null, answers: true });
  });

  it("the second one follows the first, at its size, and does not answer", () => {
    o.attach("a", "c", true);
    o.report("a", { cols: 120, rows: 40 });
    o.attach("b", "c", true);
    expect(role("b")).toEqual({ owner: "a", size: { cols: 120, rows: 40 }, answers: false });
    expect(role("a")).toEqual({ owner: null, size: null, answers: true });
  });

  it("the one clicked last becomes the owner", () => {
    o.attach("a", "c", true);
    o.attach("b", "c", true);
    o.click("b");
    o.report("b", { cols: 60, rows: 20 });
    expect(role("a")).toEqual({ owner: "b", size: { cols: 60, rows: 20 }, answers: false });
  });

  it("only the owner's size counts", () => {
    o.attach("a", "c", true);
    o.attach("b", "c", true);
    o.report("b", { cols: 60, rows: 20 });
    expect(role("b").size).toBeNull();
    o.report("a", { cols: 120, rows: 40 });
    expect(role("b").size).toEqual({ cols: 120, rows: 40 });
  });

  it("when the owner is hidden, closed or popped out, the last clicked one left takes over", () => {
    for (const t of ["a", "b", "d"]) o.attach(t, "c", true);
    o.click("b");
    o.click("d");
    o.setVisible("d", false);
    expect(role("a").owner).toBe("b");
    o.detach("b");
    expect(role("a").owner).toBeNull();
    expect(role("d").owner).toBe("a");
  });

  it("with no visible terminal nobody owns the size, and one still answers", () => {
    o.attach("a", "c", false);
    o.attach("b", "c", false);
    expect(role("a")).toEqual({ owner: null, size: null, answers: true });
    expect(role("b")).toEqual({ owner: null, size: null, answers: false });
    o.setVisible("b", true);
    expect(role("a")).toMatchObject({ owner: "b", answers: false });
    expect(role("b")).toMatchObject({ owner: null, answers: true });
  });

  it("a click in a hidden or unknown terminal changes nothing", () => {
    o.attach("a", "c", true);
    o.attach("b", "c", false);
    o.click("b");
    o.click("nope");
    expect(role("b").owner).toBe("a");
  });

  it("keeps chats apart and drops a window's terminals at once", () => {
    o.attach("1:a", "c", true);
    o.attach("2:b", "c", true);
    o.attach("1:x", "other", true);
    expect(o.dropWindow("1:").sort()).toEqual(["c", "other"]);
    expect(role("2:b").owner).toBeNull();
    expect(o.terminalsOf("c")).toEqual(["2:b"]);
    expect(o.terminalsOf("other")).toEqual([]);
  });

  it("an unknown terminal behaves as if alone", () => {
    expect(role("nope")).toEqual({ owner: null, size: null, answers: true });
  });
});
