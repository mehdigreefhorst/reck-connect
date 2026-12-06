import { describe, expect, it } from "vitest";
import { focusKey, restoreFocus } from "./message-list";

describe("focus across a re-render", () => {
  function list(id: string) {
    const root = document.createElement("div");
    root.className = "inbox-messages";
    root.innerHTML = `<article class="inbox-msg" data-id="${id}"><a class="inbox-msg-url" href="https://x.example/1">x</a>` +
      `<div class="inbox-msg-body"><a href="https://y.example/2">y</a></div><button class="inbox-msg-more">more</button></article>`;
    return root;
  }
  it("puts focus back on the same message's button or link", () => {
    for (const sel of ["button.inbox-msg-more", "a.inbox-msg-url", ".inbox-msg-body a"]) {
      const before = list("inb-9");
      document.body.replaceChildren(before);
      (before.querySelector(sel) as HTMLElement).focus();
      const key = focusKey(before);
      const after = list("inb-9");
      document.body.replaceChildren(after);
      restoreFocus(after, key);
      expect(document.activeElement, sel).toBe(after.querySelector(sel));
    }
  });
  it("does nothing when focus was elsewhere or the message is gone", () => {
    const before = list("inb-9");
    document.body.replaceChildren(before);
    expect(focusKey(before)).toBeNull();
    (before.querySelector("button") as HTMLElement).focus();
    const key = focusKey(before);
    const after = list("inb-1");
    document.body.replaceChildren(after);
    restoreFocus(after, key);
    expect(document.activeElement).toBe(document.body);
  });
});
