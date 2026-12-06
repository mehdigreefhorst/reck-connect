import { describe, expect, it, vi } from "vitest";
import type { InboxLogEntry } from "@proto/proto";
import { createMarkdownRenderer } from "../../viewer/MarkdownRenderer";
import { readableChatName } from "./inbox-format";
import { renderMessages, showMessages } from "./message-list";

const entry = (over: Partial<InboxLogEntry["message"]> = {}): InboxLogEntry => ({
  message: { id: "inb-1", inbox: "git-hub", from: "forge", title: "Issue opened", body: "", at: "2026-12-05T12:00:00Z", ...over },
  read_by: [],
  unread_by: [],
});

describe("readable chat names", () => {
  const orch = "station|__reck_orchestrator__|s:baccda15-410b-4bd4-aaf8-485f75cf73eb";
  const cs = "station|cyborgstudio|s:5aa8dca4-ba38-4281-8e7e-df5cf032d46a";
  it("names the orchestrator as the app does, never by its seed", () => {
    expect(readableChatName("Orchestrator / __reck_orchestrator__/baccda15", orch)).toBe("Orchestrator");
    expect(readableChatName("Orchestrator / Report test", orch)).toBe("Orchestrator / Report test");
  });
  it("calls a chat with only its seed name an unnamed chat of its project", () => {
    expect(readableChatName("CyborgStudio / cyborgstudio/5aa8dca4", cs)).toBe("CyborgStudio / unnamed chat");
  });
  it("leaves named chats and unknown shapes alone", () => {
    expect(readableChatName("CyborgStudio / self-hosted-git-hub", cs)).toBe("CyborgStudio / self-hosted-git-hub");
    expect(readableChatName("", cs)).toBe("");
    expect(readableChatName("odd", "not-an-id")).toBe("odd");
  });
});

/** Render, put in the document, and mount the bodies, as the view does. */
function shown(entries: InboxLogEntry[], names: Record<string, string> = {}, expanded = new Set<string>(), onExternal?: (href: string) => void) {
  const md = createMarkdownRenderer({ imagesUnsupportedHost: true, onExternalActivate: onExternal });
  const list = renderMessages(entries, names, { md, expanded });
  document.body.replaceChildren(list);
  showMessages(list, { md, expanded });
  return list;
}

describe("message bodies", () => {
  const md = () => createMarkdownRenderer({ imagesUnsupportedHost: true });

  it("renders Markdown through the app's sanitising renderer", () => {
    const el = shown([entry({ body: "**bold** and `code`\n\n- one\n- two\n\n---\n_via forge_" })]);
    const body = el.querySelector(".inbox-msg-body")!;
    expect(body.querySelector("strong")?.textContent).toBe("bold");
    expect(body.querySelector("code")?.textContent).toBe("code");
    expect(body.querySelectorAll("li")).toHaveLength(2);
    expect(body.querySelector("hr")).not.toBeNull();
    expect(body.textContent).not.toContain("**");
  });

  it("never turns raw HTML in a body into elements", () => {
    const el = shown([entry({ body: '<img src=x onerror="alert(1)"><script>x()</script>' })]);
    expect(el.querySelector(".inbox-msg-body img, .inbox-msg-body script")).toBeNull();
    expect(el.querySelector(".inbox-msg-body")?.textContent).toContain("<img");
  });

  it("every body's links open in the browser, not just the last body's", () => {
    const opened: string[] = [];
    const el = shown(
      [entry({ id: "inb-2", body: "[first](https://a.example/1)" }), entry({ id: "inb-1", body: "[second](https://b.example/2)" })],
      {}, new Set(), (href) => opened.push(href),
    );
    const first = el.querySelector(".inbox-msg-body a") as HTMLAnchorElement;
    const click = new MouseEvent("click", { bubbles: true, cancelable: true });
    first.dispatchEvent(click);
    expect(click.defaultPrevented).toBe(true);
    expect(opened).toEqual(["https://a.example/1"]);
  });

  it("never links a javascript: or data: target, loads no image, and gives headings no ids", () => {
    const el = shown([entry({ body: "[x](javascript:alert(1)) [y](data:text/html,hi)\n\n![t](https://tracker.example/p.png)\n\n# Done" })]);
    const body = el.querySelector(".inbox-msg-body")!;
    for (const a of body.querySelectorAll("a")) expect(a.getAttribute("href") ?? "").not.toMatch(/^(javascript|data):/i);
    expect(body.querySelector("img")).toBeNull();
    expect(body.textContent).toContain("t");
    expect(body.querySelector("[id]")).toBeNull();
  });

  it("shows a file path as text, not a link that does nothing here", () => {
    const el = shown([entry({ body: "See ~/reck-work/notes.md and [[Some Note]]" })]);
    expect(el.querySelector(".inbox-msg-body a.reck-internal-link")).toBeNull();
    expect(el.querySelector(".inbox-msg-body")?.textContent).toContain("notes.md");
  });

  it("makes an http(s) message link a link that opens in the browser", () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const el = renderMessages([entry({ url: "https://git.example.com/i/2" })], {}, { md: md() });
    const a = el.querySelector("a.inbox-msg-url") as HTMLAnchorElement;
    expect(a.getAttribute("href")).toBe("https://git.example.com/i/2");
    a.click();
    expect(open).toHaveBeenCalledWith("https://git.example.com/i/2", "_blank", "noopener");
    open.mockRestore();
  });

  it("shows any other scheme as plain text, not a link", () => {
    const el = renderMessages([entry({ url: "javascript:alert(1)" })], {}, { md: md() });
    expect(el.querySelector("a.inbox-msg-url")).toBeNull();
    expect(el.querySelector(".inbox-msg-url")?.textContent).toBe("javascript:alert(1)");
  });

  it("names readers readably and leaves out an empty body", () => {
    const orch = "station|__reck_orchestrator__|s:baccda15-410b";
    const el = shown([{ ...entry(), read_by: [orch] }], { [orch]: "Orchestrator / __reck_orchestrator__/baccda15" });
    expect(el.querySelector(".inbox-msg-reads")?.textContent).toBe("read: Orchestrator");
    expect(el.querySelector(".inbox-msg-body")).toBeNull();
  });

  it("shows a title without Markdown marks: report titles are cut from the body", () => {
    const el = renderMessages([entry({ title: "finished: **What's blocking:** - `x` __y z__" })], {}, { md: md() });
    expect(el.querySelector(".inbox-msg-title")?.textContent).toBe("finished: What's blocking: - x y z");
    const py = renderMessages([entry({ title: "fix __init__ in snake__case" })], {}, { md: md() });
    expect(py.querySelector(".inbox-msg-title")?.textContent).toBe("fix __init__ in snake__case");
  });

  it("keeps the full title for hover when the title is clamped", () => {
    const el = renderMessages([entry({ title: "finished: a very long report title" })], {}, { md: md() });
    expect(el.querySelector(".inbox-msg-title")?.getAttribute("title")).toBe("finished: a very long report title");
  });
});

describe("long bodies", () => {
  function tall(list: HTMLElement, scroll: number, client: number) {
    for (const body of list.querySelectorAll<HTMLElement>(".inbox-msg-body")) {
      Object.defineProperty(body, "scrollHeight", { value: scroll, configurable: true });
      Object.defineProperty(body, "clientHeight", { value: client, configurable: true });
    }
  }
  const md = () => createMarkdownRenderer({});

  it("collapses a body taller than its box and expands it on request", () => {
    const expanded = new Set<string>();
    const list = renderMessages([entry({ body: "long" })], {}, { md: md(), expanded });
    document.body.replaceChildren(list);
    tall(list, 900, 300);
    showMessages(list, { md: md(), expanded });
    const msg = list.querySelector(".inbox-msg")!;
    const more = msg.querySelector("button.inbox-msg-more") as HTMLButtonElement;
    expect(msg.classList.contains("collapsed")).toBe(true);
    expect(more.textContent).toBe("Show the whole message");
    expect(more.getAttribute("aria-expanded")).toBe("false");
    expect(more.getAttribute("aria-controls")).toBe(msg.querySelector(".inbox-msg-body")!.id);
    more.click();
    expect(msg.classList.contains("collapsed")).toBe(false);
    expect(more.textContent).toBe("Show less");
    expect(more.getAttribute("aria-expanded")).toBe("true");
    // Remembered across the poll's re-render.
    expect(expanded.has("inb-1")).toBe(true);
    const again = renderMessages([entry({ body: "long" })], {}, { md: md(), expanded });
    document.body.replaceChildren(again);
    // Measured collapsed, so it still knows the body is long.
    tall(again, 900, 300);
    showMessages(again, { md: md(), expanded });
    expect(again.querySelector(".inbox-msg")!.classList.contains("collapsed")).toBe(false);
    expect(again.querySelector("button.inbox-msg-more")?.getAttribute("aria-expanded")).toBe("true");
  });

  it("re-measures without doubling the button, and drops it when a body fits", async () => {
    const { fitLongBodies } = await import("./message-list");
    const expanded = new Set<string>();
    const list = renderMessages([entry({ body: "long" })], {}, { md: md(), expanded });
    document.body.replaceChildren(list);
    tall(list, 900, 300);
    showMessages(list, { md: md(), expanded });
    fitLongBodies(list, expanded);
    expect(list.querySelectorAll("button.inbox-msg-more")).toHaveLength(1);
    tall(list, 300, 300);
    fitLongBodies(list, expanded);
    expect(list.querySelector("button.inbox-msg-more")).toBeNull();
    expect(list.querySelector(".inbox-msg.collapsed")).toBeNull();
  });

  it("keeps focus on the button when it re-fits", async () => {
    const { fitLongBodies } = await import("./message-list");
    const expanded = new Set<string>();
    const list = renderMessages([entry({ body: "long" })], {}, { md: md(), expanded });
    document.body.replaceChildren(list);
    tall(list, 900, 300);
    showMessages(list, { md: md(), expanded });
    (list.querySelector("button.inbox-msg-more") as HTMLButtonElement).focus();
    fitLongBodies(list, expanded);
    expect(document.activeElement).toBe(list.querySelector("button.inbox-msg-more"));
  });

  it("gives a short body no toggle", () => {
    const list = renderMessages([entry({ body: "short" })], {}, { md: md() });
    document.body.replaceChildren(list);
    tall(list, 120, 120);
    showMessages(list, { md: md(), expanded: new Set() });
    expect(list.querySelector("button.inbox-msg-more")).toBeNull();
    expect(list.querySelector(".inbox-msg.collapsed")).toBeNull();
  });
});

describe("quietHtml (shared with the notice card, #281)", () => {
  it("is exported: images become text, ids go", async () => {
    const { quietHtml } = await import("./message-list");
    const out = quietHtml('<h2 id="x">T</h2><p><img src="https://tracker.example/p.png" alt="pic"></p>');
    expect(out).not.toContain("<img");
    expect(out).toContain("[image: pic]");
    expect(out).not.toContain('id="x"');
  });
});
