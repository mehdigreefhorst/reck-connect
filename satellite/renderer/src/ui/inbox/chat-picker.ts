// Adds a chat to the selected inbox: a select over the chats that do not
// get it yet.

import type { Chat, InboxInfo } from "@proto/proto";
import { el } from "./dom";
import { chatLabel, pickableChats } from "./inbox-format";

export function renderChatPicker(chats: Chat[], info: InboxInfo, onAdd: (chatId: string) => void): HTMLElement {
  const wrap = el("div", "inbox-picker");
  const options = pickableChats(chats, info);
  if (options.length === 0) return wrap;
  const select = el("select", "usage-project inbox-picker-select");
  const prompt = el("option", "", "Add a chat…");
  prompt.value = "";
  select.append(prompt);
  for (const c of options) {
    const opt = el("option", "", chatLabel(c));
    opt.value = c.id;
    select.append(opt);
  }
  select.addEventListener("change", () => {
    if (select.value) onAdd(select.value);
  });
  wrap.append(select);
  return wrap;
}
