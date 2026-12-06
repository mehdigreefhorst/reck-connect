// The chats that get the selected inbox, each with how far it has read
// and what it may do with inbox messages.

import type { InboxInfo, InboxPermission } from "@proto/proto";
import { el } from "./dom";
import { readableChatName, readState } from "./inbox-format";

export interface SubscriberActions {
  onRemove: (chatId: string) => void;
  onPermission: (chatId: string, mode: InboxPermission) => void;
}

export function renderSubscribers(info: InboxInfo, actions: SubscriberActions): HTMLElement {
  const table = el("div", "inbox-subscribers");
  if (info.subscribers.length === 0) {
    table.append(el("p", "inbox-empty", "No chat gets this inbox yet."));
    return table;
  }
  for (const sub of info.subscribers) {
    const row = el("div", "inbox-sub-row");
    const who = el("span", "inbox-sub-name", readableChatName(sub.name, sub.chat_id) || `${sub.chat_id} (gone)`);
    who.title = sub.chat_id;
    row.append(who, el("span", "inbox-sub-read", readState(sub)));
    row.append(permissionToggle(sub.chat_id, sub.permission, actions.onPermission));
    if (!info.personal) {
      const remove = el("button", "btn btn-secondary inbox-remove", "Remove");
      remove.type = "button";
      remove.title = "Stop this chat getting the inbox";
      remove.addEventListener("click", () => actions.onRemove(sub.chat_id));
      row.append(remove);
    }
    table.append(row);
  }
  return table;
}

function permissionToggle(
  chatId: string,
  mode: InboxPermission,
  onChange: (chatId: string, mode: InboxPermission) => void,
): HTMLSelectElement {
  const select = el("select", "usage-project inbox-permission");
  select.title = "What this chat does with inbox messages";
  for (const [value, label] of [
    ["ask", "Ask me first"],
    ["act", "Act on them"],
  ] as const) {
    const opt = el("option", "", label);
    opt.value = value;
    opt.selected = value === mode;
    select.append(opt);
  }
  select.addEventListener("change", () => onChange(chatId, select.value as InboxPermission));
  return select;
}
