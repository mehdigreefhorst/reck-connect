import { afterEach, describe, expect, it } from "vitest";
import type { ApiClient } from "@client-core/api/client";
import type { InboxInfo, InboxMessagesResponse } from "@proto/proto";
import { openInboxOverlay } from "./inbox-view";

const info = (name: string): InboxInfo => ({ name, personal: false, paused: false, owner: "", subscribers: [], messages: 1 });
const log = (title: string): InboxMessagesResponse => ({
  entries: [{ message: { id: "inb-1", inbox: "x", from: "s", title, at: "2026-12-04T12:00:00Z" }, read_by: [], unread_by: [] }],
});
const flush = () => new Promise((r) => setTimeout(r, 0));

afterEach(() => document.body.replaceChildren());

describe("inbox overlay", () => {
  it("drops a slow refresh that a newer one overtook", async () => {
    let releaseA: (v: InboxMessagesResponse) => void = () => {};
    let callsForA = 0;
    const api = {
      listInboxes: async () => ({ inboxes: [info("a"), info("b")] }),
      listChats: async () => ({ chats: [] }),
      inboxMessages: (name: string) => {
        if (name === "a" && ++callsForA === 2) return new Promise<InboxMessagesResponse>((r) => (releaseA = r));
        return Promise.resolve(log(`message in ${name}`));
      },
    } as unknown as ApiClient;
    openInboxOverlay({ api });
    await flush();
    const rows = () => [...document.querySelectorAll<HTMLButtonElement>("button.inbox-row")];
    rows()[0].click(); // a again: this refresh hangs
    await flush();
    rows()[1].click(); // b: finishes first
    await flush();
    releaseA(log("message in a"));
    await flush();
    const text = document.querySelector(".inbox-messages")?.textContent ?? "";
    expect(text).toContain("message in b");
    expect(text).not.toContain("message in a");
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
});

describe("inbox overlay opened at a message (#281)", () => {
  it("selects the message's inbox, highlights the message and scrolls to it", async () => {
    const calls: Array<[string, number | undefined]> = [];
    const entries = (name: string): InboxMessagesResponse => ({
      entries: ["inb-3", "inb-2", "inb-1"].map((id) => ({
        message: { id, inbox: name, from: "s", title: `${id} in ${name}`, at: "2026-12-04T12:00:00Z" },
        read_by: [],
        unread_by: [],
      })),
    });
    const api = {
      listInboxes: async () => ({ inboxes: [info("a"), { ...info("@me"), personal: true }] }),
      listChats: async () => ({ chats: [] }),
      inboxMessages: async (name: string, limit?: number) => {
        calls.push([name, limit]);
        return entries(name);
      },
    } as unknown as ApiClient;
    const scrolled: string[] = [];
    const orig = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = function (this: HTMLElement) {
      scrolled.push(this.dataset.id ?? "");
    };
    openInboxOverlay({ api, focus: { inbox: "@me", ids: ["inb-2"] } });
    await flush();
    await flush();
    expect(calls[0]).toEqual(["@me", 200]);
    expect(document.querySelector(".inbox-title")?.textContent).toBe("Personal: me");
    const hit = document.querySelector<HTMLElement>(".inbox-msg-focus");
    expect(hit?.dataset.id).toBe("inb-2");
    expect(document.querySelectorAll(".inbox-msg-focus")).toHaveLength(1);
    expect(scrolled).toEqual(["inb-2"]);
    HTMLElement.prototype.scrollIntoView = orig;
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });

  it("opening at a message while the view is open shows that message", async () => {
    const api = {
      listInboxes: async () => ({ inboxes: [info("a"), info("b")] }),
      listChats: async () => ({ chats: [] }),
      inboxMessages: async (name: string) => log(`message in ${name}`),
    } as unknown as ApiClient;
    HTMLElement.prototype.scrollIntoView = () => {};
    openInboxOverlay({ api });
    await flush();
    openInboxOverlay({ api, focus: { inbox: "b", ids: ["inb-1"] } });
    await flush();
    await flush();
    expect(document.querySelectorAll(".usage-overlay")).toHaveLength(1);
    expect(document.querySelector(".inbox-messages")?.textContent).toContain("message in b");
    expect(document.querySelector(".inbox-msg-focus")).not.toBeNull();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
});
