// The wait before a chat is told about inbox messages (#279): a dropdown
// per named inbox, and one per sender key for what it posts to chats' own
// inboxes (a decision page's "I'm done", for example).

import type { InboxSenderInfo } from "@proto/proto";
import { el } from "./dom";

const CHOICES = [1, 2, 5, 10, 30, 60, 120, 300];

function label(secs: number): string {
  return secs >= 60 && secs % 60 === 0 ? `${secs / 60} min` : `${secs} s`;
}

/** A dropdown of waits; onChange gets the seconds, 0 for the default. */
export function waitSelect(
  current: number | undefined,
  defaultSecs: number,
  onChange: (secs: number) => void,
): HTMLSelectElement {
  const select = el("select", "usage-project inbox-wait");
  select.title = "How long a chat waits for more after a message before it is told";
  const choices = current && !CHOICES.includes(current) ? [...CHOICES, current].sort((a, b) => a - b) : CHOICES;
  const add = (value: number, text: string) => {
    const opt = el("option", "", text);
    opt.value = String(value);
    opt.selected = value === (current ?? 0);
    select.append(opt);
  };
  add(0, `Default (${label(defaultSecs)})`);
  for (const secs of choices) add(secs, label(secs));
  select.addEventListener("change", () => onChange(Number(select.value)));
  return select;
}

/** Each sender key with its wait. */
export function renderSenderWaits(
  senders: InboxSenderInfo[],
  defaultSecs: number,
  onChange: (senderId: string, secs: number) => void,
): HTMLElement {
  const list = el("div", "inbox-senders");
  if (senders.length === 0) {
    list.append(el("p", "inbox-empty", "No sender keys yet."));
    return list;
  }
  for (const snd of senders) {
    const row = el("div", "inbox-sub-row");
    const who = el("span", "inbox-sub-name", snd.label || snd.id);
    who.title = `${snd.id}: may post to ${snd.scopes.join(", ")}`;
    row.append(who, waitSelect(snd.wait_seconds, defaultSecs, (secs) => onChange(snd.id, secs)));
    list.append(row);
  }
  return list;
}
