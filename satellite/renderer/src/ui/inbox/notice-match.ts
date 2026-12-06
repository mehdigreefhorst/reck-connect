// Which messages a notice line names (issue #281), among the messages of
// the inboxes the clicking chat gets.
//
// With ids on the line, exactly those, and only if every one is in this
// chat's inboxes: a line any program printed cannot open another chat's
// message. Without ids (a daemon from before #281), a best guess: the
// newest message whose sender and title start the visible text, with the
// other candidates, or for "N new" the newest N.

import type { InboxInfo, InboxMessage } from "@proto/proto";
import type { HostRef } from "../../host";
import type { NoticeLine } from "./notice-line";

/** A message and the inbox it was read from (its wire `inbox` says only
 *  "direct" or "report" for a personal inbox). */
export interface InboxedMessage {
  inbox: string;
  message: InboxMessage;
}

export type NoticeMatch =
  | { kind: "found"; messages: InboxedMessage[]; guess: boolean; others: InboxedMessage[] }
  | { kind: "refused"; missing: string[] }
  | { kind: "none" };

/**
 * The ids the clicking chat may have: one per session it was seen with
 * (after /clear the old and the new), and its pane's own id (a chat with
 * no session yet). Same shape as the daemon's chats.MakeID.
 */
export function chatIdCandidates(machine: string, projectId: string, paneId: string, sessionIds: string[]): string[] {
  const out: string[] = [];
  for (const sid of sessionIds) {
    const id = `${machine}|${projectId}|s:${sid}`;
    if (sid && !out.includes(id)) out.push(id);
  }
  if (paneId) out.push(`${machine}|${projectId}|p:${paneId}`);
  return out;
}

/** The inboxes a chat gets: its personal inbox, under any of its ids,
 *  and every inbox it subscribes to. */
export function inboxesForChat(inboxes: InboxInfo[], chatIds: string[]): string[] {
  const ids = new Set(chatIds);
  return inboxes
    .filter((i) =>
      i.personal ? ids.has(i.name.replace(/^@/, "")) : i.subscribers.some((s) => ids.has(s.chat_id)),
    )
    .map((i) => i.name);
}

const seq = (id: string) => Number(id.replace(/^inb-/, "")) || 0;

/** Newest first: by time, then by id. */
export function newestFirst(a: InboxedMessage, b: InboxedMessage): number {
  const t = Date.parse(b.message.at) - Date.parse(a.message.at);
  return t !== 0 && Number.isFinite(t) ? t : seq(b.message.id) - seq(a.message.id);
}

/** Text compared without any whitespace: a wrap adds or drops spaces. */
const squash = (s: string) => s.replace(/[\s ]+/g, "");

/** How a message shows on a line without ids, after the marker. */
function shownAs(line: NoticeLine, m: InboxMessage): string {
  if (line.source === "typed-inbox") return `${m.inbox} from ${m.from}: ${m.title}`;
  return `${m.from}: ${m.title}`;
}

function fits(line: NoticeLine, m: InboxMessage): boolean {
  if (line.source === "typed-report" && m.inbox !== "report") return false;
  if (line.source === "typed-request" && m.inbox !== "request") return false;
  if (line.source === "typed-inbox" && (m.inbox === "report" || m.inbox === "request")) return false;
  const visible = squash(line.rest);
  const full = squash(shownAs(line, m));
  if (visible === "" || full === "") return false;
  // The whole sender and title show (the line goes on after them), or the
  // line was cut inside them.
  return visible.startsWith(full) || full.startsWith(visible);
}

export function matchNotice(line: NoticeLine, mine: InboxedMessage[]): NoticeMatch {
  const byId = new Map<string, InboxedMessage>();
  for (const m of mine) if (!byId.has(m.message.id)) byId.set(m.message.id, m);
  const all = [...byId.values()].sort(newestFirst);

  if (line.ids.length > 0) {
    const missing = line.ids.filter((id) => !byId.has(id));
    if (missing.length > 0) return { kind: "refused", missing };
    const messages = line.ids.map((id) => byId.get(id)!).sort(newestFirst);
    return { kind: "found", messages, guess: false, others: [] };
  }
  if (line.count !== undefined) {
    const messages = all.slice(0, line.count);
    return messages.length ? { kind: "found", messages, guess: true, others: [] } : { kind: "none" };
  }
  const candidates = all.filter((m) => fits(line, m.message));
  if (candidates.length === 0) return { kind: "none" };
  return { kind: "found", messages: [candidates[0]], guess: true, others: candidates.slice(1) };
}

/** The host whose daemon runs a chat: the one whose machine its id names,
 *  else `home`. `machines` holds each host's machine name, null unknown. */
export function pickHostForChat(chatId: string, machines: Partial<Record<HostRef, string | null>>, home: HostRef): HostRef {
  const machine = chatId.split("|")[0];
  for (const [host, name] of Object.entries(machines) as Array<[HostRef, string | null]>) {
    if (name && name === machine) return host;
  }
  return home;
}

/** Whether a chat runs on a machine none of these hosts is: every host's
 *  machine is known and none is the one its id names. */
export function chatIsElsewhere(chatId: string, machines: Partial<Record<HostRef, string | null>>): boolean {
  const names = Object.values(machines);
  if (names.length === 0 || names.some((n) => !n)) return false;
  return !names.includes(chatId.split("|")[0]);
}
