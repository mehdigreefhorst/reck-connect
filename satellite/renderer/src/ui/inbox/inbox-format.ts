// Pure helpers for the Inbox view.

import type { Chat, InboxInfo, InboxSubscriber } from "@proto/proto";

/** A named inbox by name; a personal one by the chat it belongs to. */
export function inboxTitle(info: InboxInfo): string {
  if (!info.personal) return info.name;
  const owner = info.subscribers[0];
  return `Personal: ${owner?.name || owner?.chat_id || info.name.slice(1)}`;
}

/** How far a subscriber has read, in a few words. */
export function readState(sub: InboxSubscriber): string {
  return sub.unread > 0 ? `${sub.unread} unread` : "all read";
}

/** A chat as the picker and lists show it. */
export function chatLabel(chat: Pick<Chat, "project_name" | "name">): string {
  return `${chat.project_name} / ${chat.name}`;
}

/** The chats that could still be subscribed to info. */
export function pickableChats(chats: Chat[], info: InboxInfo): Chat[] {
  const taken = new Set(info.subscribers.map((s) => s.chat_id));
  return chats.filter((c) => !taken.has(c.id));
}

/** "3 min ago" style age of an RFC3339 time. */
export function ago(at: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - Date.parse(at)) / 1000));
  if (Number.isNaN(s)) return "";
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} d ago`;
}

/** The inbox the view opens on: the first shared one, the top of the grouped list. */
export function defaultInbox(inboxes: InboxInfo[]): string {
  return (inboxes.find((i) => !i.personal) ?? inboxes[0])?.name ?? "";
}
