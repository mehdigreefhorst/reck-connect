// The selected inbox's messages, newest first, with who has and has not
// read each. Bodies are Markdown, rendered by the app's own sanitising
// renderer (raw HTML stays text); a long one is collapsed to a few lines
// with a button to read the rest.

import type { InboxLogEntry } from "@proto/proto";
import type { MarkdownRenderer } from "../../viewer/MarkdownRenderer";
import { el } from "./dom";
import { ago, readableChatName } from "./inbox-format";

export interface MessageListOpts {
  md: MarkdownRenderer;
  /** Ids of messages the reader expanded; kept across re-renders. */
  expanded?: Set<string>;
}

export function renderMessages(entries: InboxLogEntry[], names: Record<string, string>, opts: MessageListOpts): HTMLElement {
  const list = el("div", "inbox-messages");
  if (entries.length === 0) {
    list.append(el("p", "inbox-empty", "No messages yet."));
    return list;
  }
  const who = (ids: string[]) => ids.map((id) => readableChatName(names[id] ?? "", id) || id).join(", ");
  for (const { message: m, read_by, unread_by } of entries) {
    const item = el("article", "inbox-msg");
    item.dataset.id = m.id;
    const head = el("header", "inbox-msg-head");
    const title = el("h5", "inbox-msg-title", plainTitle(m.title));
    title.title = m.title;
    const meta = el("div", "inbox-msg-meta", `${m.from} · ${ago(m.at)} · ${m.id}`);
    meta.title = m.at;
    head.append(title, meta);
    if (m.url) head.append(messageLink(m.url));
    item.append(head);
    if (m.body) {
      const body = el("div", "inbox-msg-body");
      opts.md.mount(body, opts.md.render(m.body));
      item.append(body);
    }
    const reads: string[] = [];
    if (read_by.length) reads.push(`read: ${who(read_by)}`);
    if (unread_by.length) reads.push(`unread: ${who(unread_by)}`);
    if (reads.length) item.append(el("footer", "inbox-msg-reads", reads.join(" · ")));
    list.append(item);
  }
  return list;
}

/** A title without Markdown's emphasis and code marks: a report's title is
 *  cut from its body, so it carries them, and a title is not rendered. */
function plainTitle(title: string): string {
  return title.replace(/(\*\*|__|`)/g, "");
}

/** An http(s) link opens in the browser; anything else stays text. */
function messageLink(url: string): HTMLElement {
  if (!/^https?:\/\//i.test(url)) return el("div", "inbox-msg-url", url);
  const a = el("a", "inbox-msg-url", url);
  a.href = url;
  a.rel = "noopener";
  a.title = "Open in the browser";
  a.addEventListener("click", (e) => {
    e.preventDefault();
    window.open(url, "_blank", "noopener");
  });
  return a;
}

/**
 * Collapse each body taller than its collapsed box, with a button to read
 * the rest. Call once the list is in the document: it measures. A message
 * in `expanded` opens expanded, and the button keeps the set current.
 */
export function fitLongBodies(list: HTMLElement, expanded: Set<string>): void {
  for (const item of list.querySelectorAll<HTMLElement>(".inbox-msg")) {
    const body = item.querySelector<HTMLElement>(".inbox-msg-body");
    if (!body) continue;
    item.classList.add("collapsed");
    const long = body.scrollHeight > body.clientHeight + 1;
    const id = item.dataset.id ?? "";
    const open = long && expanded.has(id);
    item.classList.toggle("collapsed", long && !open);
    if (!long) continue;
    const more = el("button", "btn btn-secondary inbox-msg-more");
    more.type = "button";
    const show = (isOpen: boolean) => {
      item.classList.toggle("collapsed", !isOpen);
      more.textContent = isOpen ? "Show less" : "Show the whole message";
      more.setAttribute("aria-expanded", String(isOpen));
    };
    show(open);
    more.addEventListener("click", () => {
      const next = item.classList.contains("collapsed");
      if (next) expanded.add(id);
      else expanded.delete(id);
      show(next);
    });
    body.after(more);
  }
}
