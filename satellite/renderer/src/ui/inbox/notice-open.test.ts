// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import type { InboxInfo, InboxMessagesResponse } from "@proto/proto";
import { openNotice, type NoticeOpenDeps } from "./notice-open";
import { parseNoticeLines } from "./notice-line";

const ME = "station|web|s:me";
const OTHER = "station|web|s:other";
const sub = (chat_id: string) => ({ chat_id, name: "", read_up_to: "", unread: 0, permission: "ask" as const });
const inboxes: InboxInfo[] = [
  { name: `@${ME}`, personal: true, paused: false, owner: "", subscribers: [sub(ME)], messages: 1 },
  { name: `@${OTHER}`, personal: true, paused: false, owner: "", subscribers: [sub(OTHER)], messages: 1 },
  { name: "issues", personal: false, paused: false, owner: "", subscribers: [sub(ME)], messages: 1 },
];
const logs: Record<string, InboxMessagesResponse> = {
  [`@${ME}`]: { entries: [{ message: { id: "inb-2", inbox: "report", from: "web / x", title: "finished: ok", at: "2026-12-06T10:00:00Z", sender_chat: OTHER }, read_by: [], unread_by: [] }] },
  [`@${OTHER}`]: { entries: [{ message: { id: "inb-9", inbox: "direct", from: "boss", title: "secret", at: "2026-12-06T10:00:00Z" }, read_by: [], unread_by: [] }] },
  issues: { entries: [{ message: { id: "inb-1", inbox: "issues", from: "git-hub", title: "Fix login", at: "2026-12-06T09:00:00Z" }, read_by: [], unread_by: [] }] },
};

function deps(over: Partial<NoticeOpenDeps> = {}) {
  const inboxMessages = vi.fn(async (name: string) => logs[name] ?? { entries: [] });
  const d: NoticeOpenDeps = {
    api: { listInboxes: async () => ({ inboxes }), inboxMessages },
    chatIds: async () => [ME],
    loadTurn: vi.fn(async () => null),
    showPopup: vi.fn(),
    showInbox: vi.fn(),
    notify: vi.fn(),
    ...over,
  };
  return { d, inboxMessages };
}
const line = (s: string) => parseNoticeLines(s)[0];

describe("openNotice", () => {
  it("a pop-up with the message, after checking it is this chat's", async () => {
    const { d, inboxMessages } = deps();
    await openNotice(line("← reck: inb-2 · web / x: finished: ok. 1 new: 1 report."), "popup", d, { x: 5, y: 6 });
    expect(inboxMessages.mock.calls.map((c) => c[0]).sort()).toEqual([`@${ME}`, "issues"]);
    expect(d.showPopup).toHaveBeenCalledTimes(1);
    const opts = vi.mocked(d.showPopup).mock.calls[0][0];
    expect(opts.found.map((f) => f.message.id)).toEqual(["inb-2"]);
    expect(opts.at).toEqual({ x: 5, y: 6 });
    expect(d.showInbox).not.toHaveBeenCalled();
    opts.onOpenInInbox?.();
    expect(d.showInbox).toHaveBeenCalledWith({ inbox: `@${ME}`, ids: ["inb-2"] });
  });

  it("the Inbox view at the message", async () => {
    const { d } = deps();
    await openNotice(line("[reck inbox] inb-1 · issues from git-hub: Fix login (inb-1)"), "inbox", d);
    expect(d.showInbox).toHaveBeenCalledWith({ inbox: "issues", ids: ["inb-1"] });
    expect(d.showPopup).not.toHaveBeenCalled();
  });

  it("a forged id, or another chat's message, opens nothing", async () => {
    for (const s of ["← reck: inb-9 · boss: secret. 1 new: 1 direct.", "← reck: inb-777 · x: y. 1 new: 1 direct."]) {
      const { d } = deps();
      await openNotice(line(s), "popup", d);
      await openNotice(line(s), "inbox", d);
      expect(d.showPopup).not.toHaveBeenCalled();
      expect(d.showInbox).not.toHaveBeenCalled();
      expect(d.notify).toHaveBeenCalledWith(expect.stringMatching(/not in this chat's inboxes/));
    }
  });

  it("after /clear the old chat id still finds the messages", async () => {
    const { d } = deps({ chatIds: async () => ["station|web|s:new", ME] });
    await openNotice(line("← reck: inb-2 · web / x: finished: ok. 1 new: 1 report."), "popup", d);
    expect(d.showPopup).toHaveBeenCalled();
  });

  it("an unreadable daemon is said, not thrown", async () => {
    const { d } = deps({ api: { listInboxes: async () => { throw new Error("offline"); }, inboxMessages: async () => ({ entries: [] }) } });
    await openNotice(line("← reck: inb-2 · a: b. 1 new: 1 report."), "popup", d);
    expect(d.notify).toHaveBeenCalledWith("Could not open the message: offline");
  });
});
