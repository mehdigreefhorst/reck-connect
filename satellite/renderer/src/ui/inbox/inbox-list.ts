// The column of inboxes: named ones, then personal ones, each group under
// a small heading (left out when the group is empty).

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
  const groups: [string, InboxInfo[]][] = [
    ["Shared", inboxes.filter((i) => !i.personal)],
    ["Personal", inboxes.filter((i) => i.personal)],
  ];
  for (const [heading, members] of groups) {
    if (members.length === 0) continue;
    list.append(el("h4", "inbox-group", heading));
    for (const info of members) list.append(renderRow(info, info.name === selected, onSelect));
  }
  return list;
}

/** Under the "Personal" heading a personal inbox needs only its chat's name. */
function rowName(info: InboxInfo): string {
  return inboxTitle(info).replace(/^Personal: /, "");
}

function renderRow(info: InboxInfo, active: boolean, onSelect: (name: string) => void): HTMLButtonElement {
  const row = el("button", "inbox-row");
  row.type = "button";
  row.classList.toggle("active", active);
  row.title = inboxTitle(info);
  row.append(el("span", "inbox-row-name", rowName(info)));
  const facts = [`${info.subscribers.length} chat${info.subscribers.length === 1 ? "" : "s"}`, `${info.messages} messages`];
  if (info.paused) facts.push("paused");
  if (info.last) facts.push(`last ${ago(info.last.at)}`);
  row.append(el("span", "inbox-row-facts", facts.join(" · ")));
  row.addEventListener("click", () => onSelect(info.name));
  return row;
}
