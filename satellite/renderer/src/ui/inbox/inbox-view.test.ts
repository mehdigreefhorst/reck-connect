import { describe, expect, it, vi } from "vitest";
import type { Chat, InboxInfo, InboxLogEntry, InboxSubscriber } from "@proto/proto";
import { inboxTitle, pickableChats, readState } from "./inbox-format";
import { renderInboxList } from "./inbox-list";
import { renderSubscribers } from "./subscriber-table";
import { renderMessages } from "./message-list";

const sub = (over: Partial<InboxSubscriber> = {}): InboxSubscriber => ({
  chat_id: "station|web|s:a",
  name: "Website / fix-login",
  read_up_to: "inb-3",
  unread: 2,
  permission: "ask",
  ...over,
});

const named = (over: Partial<InboxInfo> = {}): InboxInfo => ({
  name: "git-hub",
  personal: false,
  paused: false,
  owner: "",
  subscribers: [sub()],
  messages: 5,
  ...over,
});

describe("inbox-format", () => {
  it("titles a personal inbox by its chat", () => {
    expect(inboxTitle(named())).toBe("git-hub");
    const p = named({ name: "@station|web|s:a", personal: true });
    expect(inboxTitle(p)).toBe("Personal: Website / fix-login");
    expect(inboxTitle({ ...p, subscribers: [sub({ name: "" })] })).toBe("Personal: station|web|s:a");
  });

  it("says how far a subscriber has read", () => {
    expect(readState(sub())).toBe("2 unread");
    expect(readState(sub({ unread: 0 }))).toBe("all read");
  });

  it("offers only chats not yet subscribed", () => {
    const chats = [
      { id: "station|web|s:a", name: "fix-login", project_name: "Website" },
      { id: "station|web|s:b", name: "docs", project_name: "Website" },
    ] as Chat[];
    expect(pickableChats(chats, named()).map((c) => c.id)).toEqual(["station|web|s:b"]);
  });
});

describe("inbox list", () => {
  it("shows each inbox with its state and selects one", () => {
    const onSelect = vi.fn();
    const el = renderInboxList([named({ paused: true }), named({ name: "builds", subscribers: [] })], "builds", onSelect);
    const rows = el.querySelectorAll("button.inbox-row");
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain("paused");
    expect(rows[1].classList.contains("active")).toBe(true);
    (rows[0] as HTMLButtonElement).click();
    expect(onSelect).toHaveBeenCalledWith("git-hub");
  });
});

describe("subscriber table", () => {
  it("removes a chat and flips its permission", () => {
    const onRemove = vi.fn();
    const onPermission = vi.fn();
    const el = renderSubscribers(named(), { onRemove, onPermission });
    expect(el.textContent).toContain("Website / fix-login");
    expect(el.textContent).toContain("2 unread");
    (el.querySelector("button.inbox-remove") as HTMLButtonElement).click();
    expect(onRemove).toHaveBeenCalledWith("station|web|s:a");
    const toggle = el.querySelector("select.inbox-permission") as HTMLSelectElement;
    toggle.value = "act";
    toggle.dispatchEvent(new Event("change"));
    expect(onPermission).toHaveBeenCalledWith("station|web|s:a", "act");
  });

  it("has no remove button for a personal inbox's own chat", () => {
    const el = renderSubscribers(named({ personal: true }), { onRemove: vi.fn(), onPermission: vi.fn() });
    expect(el.querySelector("button.inbox-remove")).toBeNull();
  });
});

describe("message list", () => {
  it("shows sender text as text, never as markup", () => {
    const entry: InboxLogEntry = {
      message: { id: "inb-4", inbox: "git-hub", from: "hub", title: '<img src=x onerror="alert(1)">', body: "<b>hi</b>", at: "2026-12-04T12:00:00Z" },
      read_by: [],
      unread_by: ["station|web|s:a"],
    };
    const el = renderMessages([entry], { "station|web|s:a": "Website / fix-login" });
    expect(el.querySelector("img")).toBeNull();
    expect(el.querySelector("b")).toBeNull();
    expect(el.textContent).toContain('<img src=x onerror="alert(1)">');
    expect(el.textContent).toContain("unread: Website / fix-login");
  });

  it("says when there is nothing", () => {
    expect(renderMessages([], {}).textContent).toContain("No messages yet");
  });
});
