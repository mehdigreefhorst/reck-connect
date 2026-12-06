import { describe, expect, it, vi } from "vitest";
import type { Chat, InboxInfo, InboxLogEntry, InboxSubscriber } from "@proto/proto";
import { defaultInbox, inboxTitle, pickableChats, readState } from "./inbox-format";
import { renderInboxList } from "./inbox-list";
import { renderSubscribers } from "./subscriber-table";
import { renderMessages } from "./message-list";
import { createMarkdownRenderer } from "../../viewer/MarkdownRenderer";

const md = () => createMarkdownRenderer({ imagesUnsupportedHost: true });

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

  it("opens on the first shared inbox, the top of the grouped list", () => {
    const personal = named({ name: "@station|web|s:a", personal: true });
    expect(defaultInbox([personal, named({ name: "builds" })])).toBe("builds");
    expect(defaultInbox([personal])).toBe("@station|web|s:a");
    expect(defaultInbox([])).toBe("");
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

  it("groups named inboxes before personal ones, each under a heading", () => {
    const personal = named({ name: "@station|web|s:a", personal: true });
    const el = renderInboxList([personal, named()], "git-hub", vi.fn());
    const headings = [...el.querySelectorAll(".inbox-group")].map((h) => h.textContent);
    expect(headings).toEqual(["Shared", "Personal"]);
    const names = [...el.querySelectorAll(".inbox-row-name")].map((n) => n.textContent);
    // Under the "Personal" heading a row needs only the chat's name.
    expect(names).toEqual(["git-hub", "Website / fix-login"]);
  });

  it("strips the Personal prefix only from personal inboxes", () => {
    const odd = named({ name: "Personal: notes" });
    const names = [...renderInboxList([odd], "", vi.fn()).querySelectorAll(".inbox-row-name")].map((n) => n.textContent);
    expect(names).toEqual(["Personal: notes"]);
  });

  it("labels each group for assistive tech and marks the selected row", () => {
    const personal = named({ name: "@station|web|s:a", personal: true });
    const el = renderInboxList([named(), personal], "git-hub", vi.fn());
    const groups = [...el.querySelectorAll('[role="group"]')].map((g) => g.getAttribute("aria-label"));
    expect(groups).toEqual(["Shared", "Personal"]);
    // Group labels are not headings: the dialog's h2 and the inbox's h3 keep the outline.
    expect(el.querySelector("h1,h2,h3,h4,h5,h6")).toBeNull();
    const rows = el.querySelectorAll("button.inbox-row");
    expect(rows[0].getAttribute("aria-current")).toBe("true");
    expect(rows[1].hasAttribute("aria-current")).toBe(false);
  });

  it("leaves out a group's heading when it has no inboxes", () => {
    const el = renderInboxList([named()], "git-hub", vi.fn());
    expect([...el.querySelectorAll(".inbox-group")].map((h) => h.textContent)).toEqual(["Shared"]);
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

  it("uses the app's own button and dropdown styles", () => {
    const el = renderSubscribers(named(), { onRemove: vi.fn(), onPermission: vi.fn() });
    const remove = el.querySelector("button.inbox-remove") as HTMLButtonElement;
    // A text button, not the 28px icon square that clipped "Remove".
    expect([...remove.classList]).toEqual(expect.arrayContaining(["btn", "btn-secondary"]));
    expect(remove.classList.contains("icon-btn")).toBe(false);
    expect(el.querySelector("select.inbox-permission")?.classList.contains("usage-project")).toBe(true);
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
    const el = renderMessages([entry], { "station|web|s:a": "Website / fix-login" }, { md: md() });
    expect(el.querySelector("img")).toBeNull();
    expect(el.querySelector("b")).toBeNull();
    expect(el.textContent).toContain('<img src=x onerror="alert(1)">');
    expect(el.textContent).toContain("unread: Website / fix-login");
  });

  it("says when there is nothing", () => {
    expect(renderMessages([], {}, { md: md() }).textContent).toContain("No messages yet");
  });
});
