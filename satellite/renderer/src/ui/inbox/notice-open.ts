// Opening a ⌘-clicked notice line (issue #281): find its messages in the
// inboxes the clicking chat gets, then show them in the pop-up or in the
// Inbox view at the message. A line naming a message this chat did not get
// opens nothing.
//
// Also the turn loader both the pop-up and the Summaries panel use: chat X's
// transcript window from X's own daemon, sliced by time, and whether the
// orchestrator's send_message put the prompt in.

import type { ApiClient, ChatRef } from "@client-core/api/client";
import type { InboxMessage } from "@proto/proto";
import type { NoticeLine } from "./notice-line";
import { inboxesForChat, matchNotice, newestFirst, type InboxedMessage } from "./notice-match";
import type { NoticeCardOpts, TurnView } from "./notice-card";
import type { NoticeOpens } from "./notice-setting";
import { sendWindow, sentByOrchestrator, sliceTurn, turnWindow } from "./turn-slice";

/** The most messages one inbox is read back for a match (the daemon's cap). */
export const NOTICE_LOG_LIMIT = 200;

export interface NoticeOpenDeps {
  /** The clicking chat's daemon. */
  api: Pick<ApiClient, "listInboxes" | "inboxMessages">;
  /** The ids the clicking chat may have (old and new session). */
  chatIds(): Promise<string[]>;
  loadTurn(m: InboxMessage): Promise<TurnView | null>;
  showPopup(opts: NoticeCardOpts): void;
  showInbox(focus: { inbox: string; ids: string[] }): void;
  notify(message: string): void;
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** The messages of the inboxes this chat gets. */
async function chatMessages(deps: NoticeOpenDeps): Promise<InboxedMessage[]> {
  const [{ inboxes }, ids] = await Promise.all([deps.api.listInboxes(), deps.chatIds()]);
  const names = inboxesForChat(inboxes, ids);
  const logs = await Promise.all(names.map((n) => deps.api.inboxMessages(n, NOTICE_LOG_LIMIT)));
  return logs.flatMap((log, i) => log.entries.map((e) => ({ inbox: names[i], message: e.message })));
}

/** The Inbox view at the newest of the messages, with those of its inbox lit. */
function inboxFocus(found: InboxedMessage[]): { inbox: string; ids: string[] } {
  const inbox = found[0].inbox;
  return { inbox, ids: found.filter((f) => f.inbox === inbox).map((f) => f.message.id) };
}

export async function openNotice(
  line: NoticeLine,
  mode: NoticeOpens,
  deps: NoticeOpenDeps,
  at?: { x: number; y: number },
): Promise<void> {
  let mine: InboxedMessage[];
  try {
    mine = await chatMessages(deps);
  } catch (err) {
    deps.notify(`Could not open the message: ${errorText(err)}`);
    return;
  }
  const match = matchNotice(line, mine);
  if (match.kind === "refused") {
    deps.notify(`${match.missing.join(", ")} is not in this chat's inboxes (or is too old to show), so it is not opened.`);
    return;
  }
  if (match.kind === "none") {
    deps.notify("No message in this chat's inboxes matches that line.");
    return;
  }
  const found = [...match.messages].sort(newestFirst);
  if (mode === "inbox") {
    deps.showInbox(inboxFocus(found));
    return;
  }
  deps.showPopup({
    found,
    guess: match.guess,
    others: match.others,
    loadTurn: (m) => deps.loadTurn(m),
    onOpenInInbox: () => deps.showInbox(inboxFocus(found)),
    at,
  });
}

/** Where a chat's transcript is read: a daemon and the chat on it. */
export interface TranscriptTarget {
  api: Pick<ApiClient, "chatWindow">;
  chat: ChatRef;
  /** The ids a send_message call to this chat would name. */
  ids: string[];
}

/**
 * The turn a report (or a summary) is about. `x` is chat X's own daemon;
 * `orchestrator`, when known, is the transcript that may hold the
 * send_message call that started the turn.
 */
export async function loadTurn(
  m: Pick<InboxMessage, "at" | "turn_at">,
  x: TranscriptTarget,
  orchestrator?: Pick<TranscriptTarget, "api" | "chat"> | null,
): Promise<TurnView> {
  const win = await x.api.chatWindow(x.chat, turnWindow({ turnAt: m.turn_at, at: m.at }));
  const slice = sliceTurn(win.messages, { turnAt: m.turn_at, at: m.at });
  let byOrchestrator = false;
  if (slice.sent?.at && orchestrator) {
    try {
      const own = await orchestrator.api.chatWindow(orchestrator.chat, sendWindow(slice.sent.at));
      byOrchestrator = sentByOrchestrator(own.sends, x.ids, slice.sent.at);
    } catch {
      // Only a label: without it the prompt still shows.
    }
  }
  return {
    sent: slice.sent ? { text: slice.sent.text, at: slice.sent.at, byOrchestrator } : null,
    reply: slice.reply,
  };
}
