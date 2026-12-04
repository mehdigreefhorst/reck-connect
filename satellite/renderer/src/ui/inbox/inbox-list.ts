// The column of inboxes: named ones, then personal ones.

import type { InboxInfo } from "@proto/proto";
import { el } from "./dom";
import { ago, inboxTitle } from "./inbox-format";

export function renderInboxList(
  inboxes: InboxInfo[],
  selected: string,
  onSelect: (name: string) => void,
): HTMLElement {
  const list = el("div", "inbox-list");
  if (inboxes.length === 0) {
    list.append(el("p", "inbox-empty", "No inboxes yet. Ask the orchestrator to create one (create_inbox)."));
    return list;
  }
  for (const info of inboxes) {
    const row = el("button", "inbox-row");
    row.type = "button";
    row.classList.toggle("active", info.name === selected);
    row.append(el("span", "inbox-row-name", inboxTitle(info)));
    const facts = [`${info.subscribers.length} chat${info.subscribers.length === 1 ? "" : "s"}`, `${info.messages} messages`];
    if (info.paused) facts.push("paused");
    if (info.last) facts.push(`last ${ago(info.last.at)}`);
    row.append(el("span", "inbox-row-facts", facts.join(" · ")));
    row.addEventListener("click", () => onSelect(info.name));
    list.append(row);
  }
  return list;
}
