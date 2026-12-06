// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import { NOTICE_OPENS_KEY, loadNoticeOpens, noticeAction, noticeTooltip, saveNoticeOpens } from "./notice-setting";

// ⌘-click opens a notice line the preferred way, ⇧⌘-click the other way,
// a plain click nothing (#281). "A notice opens: Pop-up / Inbox view".

describe("noticeAction", () => {
  const ev = (metaKey: boolean, shiftKey = false) => ({ metaKey, shiftKey });
  it("⌘ opens the preferred way, ⇧⌘ the other", () => {
    expect(noticeAction(ev(true), "popup")).toBe("popup");
    expect(noticeAction(ev(true, true), "popup")).toBe("inbox");
    expect(noticeAction(ev(true), "inbox")).toBe("inbox");
    expect(noticeAction(ev(true, true), "inbox")).toBe("popup");
  });
  it("a plain or shift-only click opens nothing", () => {
    expect(noticeAction(ev(false), "popup")).toBeNull();
    expect(noticeAction(ev(false, true), "inbox")).toBeNull();
  });
});

describe("noticeTooltip", () => {
  it("says what ⌘-click and ⇧⌘-click do", () => {
    expect(noticeTooltip("popup")).toBe("⌘-click: open the message · ⇧⌘-click: open it in the Inbox");
    expect(noticeTooltip("inbox")).toBe("⌘-click: open it in the Inbox · ⇧⌘-click: open the message");
  });
});

describe("the setting", () => {
  let store: Map<string, unknown>;
  beforeEach(() => {
    store = new Map();
    (window as unknown as { reckAPI: unknown }).reckAPI = {
      config: {
        get: async (k: string) => (store.has(k) ? store.get(k) : null),
        set: async (k: string, v: unknown) => {
          store.set(k, v);
          return true;
        },
      },
    };
  });

  it("defaults to the pop-up", async () => {
    expect(await loadNoticeOpens()).toBe("popup");
  });

  it("keeps the Inbox view once chosen, and reads anything else as the pop-up", async () => {
    await saveNoticeOpens("inbox");
    expect(store.get(NOTICE_OPENS_KEY)).toBe("inbox");
    expect(await loadNoticeOpens()).toBe("inbox");
    store.set(NOTICE_OPENS_KEY, "sideways");
    expect(await loadNoticeOpens()).toBe("popup");
  });
});
