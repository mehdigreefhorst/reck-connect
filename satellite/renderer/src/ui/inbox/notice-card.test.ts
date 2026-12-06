// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import type { InboxMessage } from "@proto/proto";
import { openNoticeCard, type TurnView } from "./notice-card";
import type { InboxedMessage } from "./notice-match";

const report: InboxMessage = {
  id: "inb-412",
  inbox: "report",
  from: "web / fix-login",
  title: "finished: tests pass",
  body: "**All** tests pass now.\n\n" + "More detail. ".repeat(40),
  sender_chat: "station|web|s:x",
  status: "finished",
  at: "2026-12-06T10:04:00Z",
  turn_at: "2026-12-06T10:00:00Z",
};
const direct: InboxMessage = { id: "inb-5", inbox: "direct", from: "decision-page", title: "Decision page done", body: "Answers are in.", at: "2026-12-06T09:00:00Z" };
const at = (m: InboxMessage, inbox = "@me"): InboxedMessage => ({ inbox, message: m });

const turn: TurnView = {
  sent: { text: "Fix the login timeout", at: "2026-12-06T10:00:01Z", byOrchestrator: true },
  reply: [
    { role: "assistant", text: "Fixed: see [the PR](https://git.example.com/pr/1). ![chart](https://tracker.example/c.png)", at: "2026-12-06T10:03:00Z" },
    { role: "assistant", text: "Looking at the session code.", at: "2026-12-06T10:00:03Z" },
  ],
};

const flush = async () => {
  for (let i = 0; i < 3; i++) await new Promise((r) => setTimeout(r, 0));
};

afterEach(() => {
  document.body.replaceChildren();
});

describe("openNoticeCard", () => {
  it("shows the whole message, rendered", async () => {
    const card = openNoticeCard({ found: [at(direct)] });
    await card.ready;
    const el = document.querySelector(".notice-card")!;
    expect(el.getAttribute("role")).toBe("dialog");
    expect(el.querySelector(".inbox-msg-title")?.textContent).toBe("Decision page done");
    expect(el.querySelector(".inbox-msg-body")?.textContent).toContain("Answers are in.");
    expect(el.querySelector(".notice-turn")).toBeNull();
    card.close();
    expect(document.querySelector(".notice-card")).toBeNull();
  });

  it("a report shows Sent (by the orchestrator) and Reply, last answer first", async () => {
    const loadTurn = vi.fn(async () => turn);
    const card = openNoticeCard({ found: [at(report)], loadTurn });
    await card.ready;
    await flush();
    expect(loadTurn).toHaveBeenCalledWith(report);
    const sec = document.querySelector(".notice-turn")!;
    const heads = [...sec.querySelectorAll(".notice-turn-head")].map((h) => h.textContent);
    expect(heads[0]).toBe("Sent · sent by the orchestrator");
    expect(heads[1]).toBe("Reply");
    const parts = [...sec.querySelectorAll(".notice-part .inbox-msg-body")].map((b) => b.textContent?.trim());
    expect(parts[0]).toBe("Fix the login timeout");
    expect(parts[1]).toMatch(/^Fixed: see the PR/);
    expect(parts[2]).toBe("Looking at the session code.");
    card.close();
  });

  it("loads no image in Sent or Reply, and a link opens in the browser", async () => {
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    const card = openNoticeCard({ found: [at(report)], loadTurn: async () => turn });
    await card.ready;
    await flush();
    const sec = document.querySelector(".notice-turn")!;
    expect(sec.querySelector("img")).toBeNull();
    expect(sec.textContent).toContain("[image: chart]");
    sec.querySelector<HTMLAnchorElement>("a")!.click();
    expect(open).toHaveBeenCalledWith("https://git.example.com/pr/1", "_blank", "noopener");
    open.mockRestore();
    card.close();
  });

  it("says when the turn cannot be shown", async () => {
    const card = openNoticeCard({ found: [at(report)], loadTurn: async () => { throw new Error("404 chat not found"); } });
    await card.ready;
    await flush();
    expect(document.querySelector(".notice-turn")?.textContent).toContain("Could not load the turn: 404 chat not found");
    card.close();
  });

  it("several messages, newest first as given; a best guess says so and lists the others", async () => {
    const other = { ...direct, id: "inb-3", title: "Decision page done (earlier)" };
    const card = openNoticeCard({ found: [at(direct)], guess: true, others: [at(other)] });
    await card.ready;
    const note = document.querySelector(".notice-guess")!;
    expect(note.textContent).toContain("best guess");
    expect(note.textContent).toContain("Decision page done (earlier)");
    expect(note.textContent).toContain("inb-3");
    card.close();
  });

  it("has an Open in Inbox button that closes the pop-up and opens the Inbox", async () => {
    const onOpenInInbox = vi.fn();
    const card = openNoticeCard({ found: [at(direct)], onOpenInInbox });
    await card.ready;
    const btn = [...document.querySelectorAll("button")].find((b) => b.textContent === "Open in Inbox")!;
    btn.click();
    expect(onOpenInInbox).toHaveBeenCalled();
    expect(document.querySelector(".notice-card")).toBeNull();
    void card;
  });

  it("Escape closes it, and only one is open at a time", async () => {
    const a = openNoticeCard({ found: [at(direct)] });
    await a.ready;
    const b = openNoticeCard({ found: [at(report)] });
    await b.ready;
    expect(document.querySelectorAll(".notice-card")).toHaveLength(1);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(document.querySelector(".notice-card")).toBeNull();
  });
});

describe("isReport", () => {
  it("is a chat's report or its request (#280), never a message without a chat", async () => {
    const { isReport } = await import("./notice-card");
    expect(isReport(report)).toBe(true);
    expect(isReport({ ...report, inbox: "request", status: "request" })).toBe(true);
    expect(isReport({ ...report, sender_chat: undefined })).toBe(false);
    expect(isReport(direct)).toBe(false);
  });
});
