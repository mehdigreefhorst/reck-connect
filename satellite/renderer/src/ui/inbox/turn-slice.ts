// The turn a report is about (issue #281), cut from chat X's transcript by
// time, never by matching text: Reck normalises what it sends, and queued
// sends can merge.
//
// Sent: the user entry at or just after the turn's start (turn_at), or,
// without one, the last real user entry before the report. Reply: every
// assistant text from that entry up to the report, last answer first.

import type { ChatMessage, ChatSendCall } from "@proto/proto";

/** The transcript may stamp the prompt a moment before the turn's start. */
const TURN_SLACK_MS = 5_000;
/** How far before turn_at the window is asked from. */
const WINDOW_BEFORE_MS = 60_000;
/** Without turn_at: how far back the last prompt is looked for. */
const WINDOW_BACK_MS = 24 * 60 * 60_000;
/** A send_message call this long before the entry may have waited for the
 *  chat's next pause; this long after is clock skew. */
const SEND_BEFORE_MS = 10 * 60_000;
const SEND_AFTER_MS = 30_000;

export interface TurnSlice {
  sent: ChatMessage | null;
  /** Newest first. */
  reply: ChatMessage[];
}

const time = (s: string | undefined) => (s ? Date.parse(s) : NaN);

/** Lines Claude Code or Reck put in as "user" that no one typed as a prompt. */
const NOT_A_PROMPT = /^\s*(<(command-|local-command-|channel|system-reminder|bash-|task-notification)|\[Request interrupted|\[reck (inbox|report)\]|Caveat:)/;

export function isRealPrompt(m: ChatMessage): boolean {
  return m.role === "user" && m.text.trim() !== "" && !NOT_A_PROMPT.test(m.text);
}

export function sliceTurn(messages: ChatMessage[], opts: { turnAt?: string; at: string }): TurnSlice {
  const end = time(opts.at);
  const start = time(opts.turnAt);
  const timed = messages.filter((m) => Number.isFinite(time(m.at)) && time(m.at) <= end);
  let sentIdx = -1;
  if (Number.isFinite(start)) {
    sentIdx = timed.findIndex((m) => isRealPrompt(m) && time(m.at) >= start - TURN_SLACK_MS);
  }
  if (sentIdx < 0) {
    for (let i = timed.length - 1; i >= 0; i--) {
      if (isRealPrompt(timed[i])) {
        sentIdx = i;
        break;
      }
    }
  }
  if (sentIdx < 0) return { sent: null, reply: [] };
  const reply = timed.slice(sentIdx + 1).filter((m) => m.role === "assistant").reverse();
  return { sent: timed[sentIdx], reply };
}

const iso = (ms: number) => new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");

/** The window of X's transcript to ask the daemon for. */
export function turnWindow(opts: { turnAt?: string; at: string }): { since: string; until: string } {
  const end = time(opts.at);
  const start = time(opts.turnAt);
  const since = Number.isFinite(start) ? start - WINDOW_BEFORE_MS : end - WINDOW_BACK_MS;
  return { since: iso(since), until: iso(end) };
}

/** The window of the orchestrator's transcript where its send would be. */
export function sendWindow(sentAt: string): { since: string; until: string } {
  const t = time(sentAt);
  return { since: iso(t - SEND_BEFORE_MS), until: iso(t + SEND_AFTER_MS) };
}

/** Whether the orchestrator's send_message put that entry in: a call to
 *  the chat at about that time. Only a label: the text is not compared. */
export function sentByOrchestrator(sends: ChatSendCall[], chatIds: string[], sentAt: string): boolean {
  const t = time(sentAt);
  if (!Number.isFinite(t)) return false;
  return sends.some((s) => {
    const st = time(s.at);
    return chatIds.includes(s.chat) && st >= t - SEND_BEFORE_MS && st <= t + SEND_AFTER_MS;
  });
}
