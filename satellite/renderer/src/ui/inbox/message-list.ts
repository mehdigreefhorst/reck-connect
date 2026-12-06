// The selected inbox's messages, newest first, with who has and has not
// read each. Bodies are Markdown, rendered by the app's own sanitising
// renderer (raw HTML stays text); a long one is collapsed to a few lines
// with a button to read the rest.
//
// Two steps: renderMessages builds the list, showMessages mounts the bodies
// once the list is in the document. The renderer drops the click handling
// of any container that is not in the document when it mounts the next
// one, so mounting a detached batch would leave only the last body's links
// handled.

import type { InboxLogEntry } from "@proto/proto";
import type { MarkdownRenderer } from "../../viewer/MarkdownRenderer";
import { el } from "./dom";
import { ago, readableChatName } from "./inbox-format";

export interface MessageListOpts {
  md: MarkdownRenderer;
  /** Ids of messages the reader expanded; kept across re-renders. */
  expanded?: Set<string>;
}

/** Rendered bodies waiting for showMessages. */
const pending = new WeakMap<HTMLElement, string>();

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
      body.id = `inbox-body-${m.id}`;
      pending.set(body, quietHtml(opts.md.render(m.body)));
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

/**
 * A message from outside loads nothing and claims no ids: images become
 * their alt text (a remote one would tell its sender when the inbox is
 * read), and heading anchors lose their ids (two messages with the same
 * heading would repeat an id). A <template> parses without loading.
 * Shared with the notice card's Sent and Reply (#281).
 */
export function quietHtml(html: string): string {
  const t = document.createElement("template");
  t.innerHTML = html;
  for (const img of t.content.querySelectorAll("img")) {
    const alt = img.getAttribute("alt") ?? "";
    img.replaceWith(alt ? document.createTextNode(`[image: ${alt}]`) : document.createTextNode(""));
  }
  for (const n of t.content.querySelectorAll("[id]")) n.removeAttribute("id");
  return t.innerHTML;
}

/** Mount the bodies of a list that is now in the document, then fit them. */
export function showMessages(list: HTMLElement, opts: MessageListOpts): void {
  for (const body of list.querySelectorAll<HTMLElement>(".inbox-msg-body")) {
    const html = pending.get(body);
    if (html === undefined) continue;
    pending.delete(body);
    opts.md.mount(body, html);
    unlinkLocal(body);
  }
  fitLongBodies(list, opts.expanded ?? new Set());
}

/**
 * File paths and [[notes]] become links that open only with ⌘ in a file
 * viewer; in a message they would promise a click that does nothing, so
 * only http(s) links stay links.
 */
export function unlinkLocal(body: HTMLElement): void {
  for (const a of body.querySelectorAll("a")) {
    if (!/^https?:\/\//i.test(a.getAttribute("href") ?? "")) a.replaceWith(...a.childNodes);
  }
}

/** A title without Markdown's emphasis and code marks: a report's title is
 *  cut from its body, so it carries them, and a title is not rendered. */
function plainTitle(title: string): string {
  // __ only around a phrase, so code names like __init__ and snake__case stay.
  return title.replace(/\*\*|`/g, "").replace(/(^|\s)__(\S[^_]*\s[^_]*\S)__(?=\s|$|[.,:;!?])/g, "$1$2");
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
    // Re-fitting (after a resize) starts over rather than adding a second
    // button, and a focused button hands its focus to the new one.
    const old = item.querySelector<HTMLElement>(".inbox-msg-more");
    const hadFocus = !!old && old === document.activeElement;
    old?.remove();
    item.classList.add("collapsed");
    const long = body.scrollHeight > body.clientHeight + 1;
    const id = item.dataset.id ?? "";
    const open = long && expanded.has(id);
    item.classList.toggle("collapsed", long && !open);
    if (!long) continue;
    const more = el("button", "btn btn-secondary inbox-msg-more");
    more.type = "button";
    more.setAttribute("aria-controls", body.id);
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
    if (hadFocus) more.focus();
  }
}

/** Where focus sits in a message: its id and which control. */
export interface FocusKey {
  id: string;
  selector: string;
  href: string;
}

/** The focused control in a message list, to put back after a re-render. */
export function focusKey(list: HTMLElement): FocusKey | null {
  const focus = document.activeElement;
  if (!(focus instanceof HTMLElement) || !list.contains(focus)) return null;
  const id = focus.closest<HTMLElement>(".inbox-msg")?.dataset.id;
  if (!id) return null;
  if (focus.matches("button.inbox-msg-more")) return { id, selector: "button.inbox-msg-more", href: "" };
  if (focus.matches("a.inbox-msg-url")) return { id, selector: "a.inbox-msg-url", href: "" };
  if (focus.matches(".inbox-msg-body a")) return { id, selector: ".inbox-msg-body a", href: focus.getAttribute("href") ?? "" };
  return null;
}

export function restoreFocus(list: HTMLElement, key: FocusKey | null): void {
  if (!key) return;
  const item = [...list.querySelectorAll<HTMLElement>(".inbox-msg")].find((m) => m.dataset.id === key.id);
  const target = [...(item?.querySelectorAll<HTMLElement>(key.selector) ?? [])].find(
    (n) => !key.href || n.getAttribute("href") === key.href,
  );
  target?.focus();
}
