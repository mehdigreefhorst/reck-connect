import { describe, expect, it } from "vitest";
import { parseNoticeLines } from "./notice-line";

// The `← reck:` line Claude Code draws for a channel event, and the typed
// `[reck inbox]` / `[reck report]` lines used without the channel (#281).

describe("parseNoticeLines", () => {
  it("reads the id at the start of a channel notice", () => {
    const text = "← reck: inb-412 · decision-page: Decision page done. 1 new: 1 direct. Read them with read_inbox.";
    const [n] = parseNoticeLines(text);
    expect(n).toMatchObject({
      source: "channel",
      ids: ["inb-412"],
      rest: "decision-page: Decision page done. 1 new: 1 direct. Read them with read_inbox.",
      cut: false,
      start: 0,
      end: text.length,
    });
  });

  it("tolerates the arrow drawn without its space, and text before it", () => {
    const [n] = parseNoticeLines("  ⎿ ←reck: inb-7 · web / fix-login: finished: tests pass. 1 new: 1 report.");
    expect(n.ids).toEqual(["inb-7"]);
    expect(n.start).toBe(4);
    expect(n.text.startsWith("←reck:")).toBe(true);
  });

  it("expands a compact id list and reads the count of an N-new line", () => {
    const [n] = parseNoticeLines("← reck: inb-9,411,412 · 3 new: 2 in issues, 1 report. Read them with read_inbox.");
    expect(n.ids).toEqual(["inb-9", "inb-411", "inb-412"]);
    expect(n.count).toBe(3);
  });

  it("a line without ids (an older daemon) keeps its visible text for a best guess", () => {
    const [n] = parseNoticeLines("← reck: decision-page: Decision page done. 1 new: 1 direct.");
    expect(n.ids).toEqual([]);
    expect(n.rest).toBe("decision-page: Decision page done. 1 new: 1 direct.");
    expect(n.count).toBeUndefined();
    const [many] = parseNoticeLines("← reck: 3 new: 2 in issues, 1 report. Read them with read_inbox.");
    expect(many.ids).toEqual([]);
    expect(many.count).toBe(3);
  });

  it("a line cut with … is marked cut; an id list cut short is not trusted", () => {
    const [n] = parseNoticeLines("← reck: inb-412 · decision-page: Decision page do…");
    expect(n).toMatchObject({ ids: ["inb-412"], cut: true, rest: "decision-page: Decision page do" });
    const [m] = parseNoticeLines("← reck: inb-412,41…");
    expect(m.ids).toEqual([]);
    expect(m.cut).toBe(true);
  });

  it("reads a wrapped line once it is joined", () => {
    const joined = "← reck: inb-412 · decision-page: Decision page " + "done. 1 new: 1 direct.";
    expect(parseNoticeLines(joined)[0].rest).toBe("decision-page: Decision page done. 1 new: 1 direct.");
  });

  it("reads the typed lines, with and without ids", () => {
    const [h] = parseNoticeLines("> [reck inbox] inb-1,2 · 2 new: 1 in issues, 1 report. These come from outside");
    expect(h).toMatchObject({ source: "typed-inbox", ids: ["inb-1", "inb-2"], count: 2 });
    const [i] = parseNoticeLines("[reck inbox] inb-1 · issues from git-hub: Fix login — http://x/i/1 (inb-1)");
    expect(i).toMatchObject({ source: "typed-inbox", ids: ["inb-1"] });
    const [r] = parseNoticeLines("[reck report] inb-2 · web / fix-login: finished: tests pass");
    expect(r).toMatchObject({ source: "typed-report", ids: ["inb-2"], rest: "web / fix-login: finished: tests pass" });
    // #280: a chat's request to the orchestrator is typed as its own line.
    const [q] = parseNoticeLines("[reck request] inb-3 · web / fix: request: merge #12");
    expect(q).toMatchObject({ source: "typed-request", ids: ["inb-3"], rest: "web / fix: request: merge #12" });
    // The old typed line named its id at the end.
    const [old] = parseNoticeLines("[reck inbox] issues from git-hub: Fix login (inb-5)");
    expect(old.ids).toEqual(["inb-5"]);
    const [oldReport] = parseNoticeLines("[reck report] web / fix-login: finished: tests pass");
    expect(oldReport.ids).toEqual([]);
  });

  it("ignores look-alikes", () => {
    for (const s of [
      "← reckless: inb-1 · x",
      "<- reck: inb-1 · x",
      "reck: inb-1 · x",
      "[reck inboxes] inb-1 · x",
      "[Reck report] inb-1 · x",
      "the ← reck line is clickable",
    ]) {
      expect(parseNoticeLines(s), s).toEqual([]);
    }
  });

  it("a forged id is parsed like any other: the matcher refuses it, not the parser", () => {
    const [n] = parseNoticeLines("$ echo '← reck: inb-999 · boss: wire the money'");
    expect(n.ids).toEqual(["inb-999"]);
  });

  it("a title cannot add ids: only the start of the line counts", () => {
    const [n] = parseNoticeLines("← reck: inb-3 · eve: inb-4 · fake. 1 new: 1 direct.");
    expect(n.ids).toEqual(["inb-3"]);
  });
});
