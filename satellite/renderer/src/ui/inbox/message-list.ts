// The selected inbox's messages, newest first, with who has and has not
// read each.

import type { InboxLogEntry } from "@proto/proto";
import { el } from "./dom";
import { ago } from "./inbox-format";

export function renderMessages(entries: InboxLogEntry[], names: Record<string, string>): HTMLElement {
  const list = el("div", "inbox-messages");
  if (entries.length === 0) {
    list.append(el("p", "inbox-empty", "No messages yet."));
    return list;
  }
  const who = (ids: string[]) => ids.map((id) => names[id] || id).join(", ");
  for (const { message: m, read_by, unread_by } of entries) {
    const item = el("div", "inbox-msg");
    const head = el("div", "inbox-msg-head");
    head.append(el("span", "inbox-msg-title", m.title), el("span", "inbox-msg-meta", `${m.from} · ${ago(m.at)} · ${m.id}`));
    head.title = m.at;
    item.append(head);
    if (m.url) item.append(el("div", "inbox-msg-url", m.url));
    if (m.body) item.append(el("pre", "inbox-msg-body", m.body));
    const reads: string[] = [];
    if (read_by.length) reads.push(`read: ${who(read_by)}`);
    if (unread_by.length) reads.push(`unread: ${who(unread_by)}`);
    if (reads.length) item.append(el("div", "inbox-msg-reads", reads.join(" · ")));
    list.append(item);
  }
  return list;
}
