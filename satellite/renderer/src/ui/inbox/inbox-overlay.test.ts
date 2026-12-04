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
