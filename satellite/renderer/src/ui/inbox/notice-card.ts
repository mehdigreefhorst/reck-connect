// The pop-up a ⌘-clicked notice line opens (issue #281), also opened from a
// chat's Summaries panel: the message(s) as the Inbox view shows them and,
// for a report, the turn it reports: "Sent" (the prompt that started it)
// and "Reply" (the chat's answers, last first).
//
// Built from the Inbox view's parts: renderMessages/showMessages for the
// message, the same sanitising Markdown renderer and quietHtml for Sent and
// Reply (no remote image loads), the same collapsed long bodies. Bodies are
// mounted only once the card is in the document (see message-list.ts).

import type { ChatMessage, InboxMessage } from "@proto/proto";
import { createMarkdownRenderer, type MarkdownRenderer } from "../../viewer/MarkdownRenderer";
import { iconClose } from "../icons";
import { el } from "./dom";
import { ago } from "./inbox-format";
import { fitLongBodies, quietHtml, renderMessages, showMessages, unlinkLocal } from "./message-list";
import type { InboxedMessage } from "./notice-match";

export interface TurnView {
  sent: { text: string; at?: string; byOrchestrator: boolean } | null;
  /** Newest first. */
  reply: ChatMessage[];
}

export interface NoticeCardOpts {
  found: InboxedMessage[];
  /** The line had no id: these are a best guess. */
  guess?: boolean;
  /** Other messages the guess could have been. */
  others?: InboxedMessage[];
  /** The turn a report is about; called for each report. */
  loadTurn?: (m: InboxMessage) => Promise<TurnView | null>;
  /** Load a turn for every message, not only reports (a summary). */
  withTurn?: boolean;
  onOpenInInbox?: () => void;
  /** Where the click was (viewport px): the card opens next to it. */
  at?: { x: number; y: number };
}

export interface NoticeCard {
  close(): void;
  element: HTMLElement;
  /** Resolves once the messages are mounted. */
  ready: Promise<void>;
}

let current: NoticeCard | null = null;
const EDGE = 8;

export function isReport(m: InboxMessage): boolean {
  return (m.inbox === "report" || m.inbox === "request") && !!m.sender_chat;
}

export function openNoticeCard(opts: NoticeCardOpts): NoticeCard {
  current?.close();
  const md = createMarkdownRenderer({
    imagesUnsupportedHost: true,
    onExternalActivate: (href) => {
      window.open(href, "_blank", "noopener");
    },
  });
  const expanded = new Set<string>();
  const card = el("div", "usage-card notice-card");
  card.setAttribute("role", "dialog");
  card.setAttribute("aria-label", opts.found.length === 1 ? "Message" : "Messages");
  card.tabIndex = -1;

  const head = el("div", "usage-head notice-head");
  const title = el("h2", "usage-title", opts.found.length === 1 ? "Message" : `${opts.found.length} messages, newest first`);
  const actions = el("div", "notice-actions");
  if (opts.onOpenInInbox) {
    const inbox = el("button", "btn btn-secondary notice-open-inbox", "Open in Inbox");
    inbox.type = "button";
    inbox.addEventListener("click", () => {
      const go = opts.onOpenInInbox!;
      close();
      go();
    });
    actions.append(inbox);
  }
  const closeBtn = el("button", "icon-btn usage-close");
  closeBtn.type = "button";
  closeBtn.title = "Close (Esc)";
  closeBtn.innerHTML = iconClose; // a static icon, not data
  closeBtn.addEventListener("click", () => close());
  actions.append(closeBtn);
  head.append(title, actions);

  const body = el("div", "notice-body");
  if (opts.guess) body.append(guessNote(opts.others ?? []));
  const lists: HTMLElement[] = [];
  const turns: Array<{ section: HTMLElement; message: InboxMessage }> = [];
  for (const { message } of opts.found) {
    const item = el("div", "notice-item");
    const list = renderMessages([{ message, read_by: [], unread_by: [] }], {}, { md, expanded });
    item.append(list);
    lists.push(list);
    if (opts.loadTurn && (opts.withTurn || isReport(message))) {
      const section = el("section", "notice-turn");
      section.setAttribute("aria-label", "The turn this reports");
      section.append(el("p", "inbox-empty notice-turn-loading", "Loading the turn…"));
      item.append(section);
      turns.push({ section, message });
    }
    body.append(item);
  }
  card.append(head, body);

  let closed = false;
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    e.stopPropagation();
    close();
  };
  const onDown = (e: MouseEvent) => {
    if (e.target instanceof Node && !card.contains(e.target)) close();
  };
  function close(): void {
    if (closed) return;
    closed = true;
    window.removeEventListener("keydown", onKey, true);
    document.removeEventListener("mousedown", onDown, true);
    md.dispose();
    card.remove();
    if (current === handle) current = null;
  }

  document.body.append(card);
  for (const list of lists) showMessages(list, { md, expanded });
  place(card, opts.at);
  window.addEventListener("keydown", onKey, true);
  document.addEventListener("mousedown", onDown, true);
  card.focus();

  for (const { section, message } of turns) {
    void opts.loadTurn!(message).then(
      (view) => {
        if (!closed) fillTurn(section, view, md, expanded, message.id);
      },
      (err: unknown) => {
        if (closed) return;
        const why = err instanceof Error ? err.message : String(err);
        section.replaceChildren(el("p", "inbox-empty", `Could not load the turn: ${why}`));
      },
    );
  }

  const handle: NoticeCard = { close, element: card, ready: Promise.resolve() };
  current = handle;
  return handle;
}

function guessNote(others: InboxedMessage[]): HTMLElement {
  const note = el("div", "notice-guess");
  note.append(
    el("p", "", "This is a best guess: the line has no message id (its daemon is older), so the newest message that starts the same way is shown."),
  );
  if (others.length) {
    note.append(el("p", "", "It could also be:"));
    const ul = el("ul", "");
    for (const { message: m } of others) ul.append(el("li", "", `${m.title} (${m.from} · ${ago(m.at)} · ${m.id})`));
    note.append(ul);
  }
  return note;
}

function fillTurn(section: HTMLElement, view: TurnView | null, md: MarkdownRenderer, expanded: Set<string>, id: string): void {
  section.replaceChildren();
  const pending: Array<{ body: HTMLElement; text: string }> = [];
  const part = (key: string, text: string, when?: string) => {
    const box = el("div", "inbox-msg notice-part");
    box.dataset.id = `${id}-${key}`;
    if (when) {
      const meta = el("div", "inbox-msg-meta notice-part-time", ago(when));
      meta.title = when;
      box.append(meta);
    }
    const body = el("div", "inbox-msg-body");
    body.id = `notice-${id}-${key}`;
    box.append(body);
    pending.push({ body, text });
    return box;
  };
  const sent = view?.sent ?? null;
  section.append(el("h4", "inbox-section notice-turn-head", sent?.byOrchestrator ? "Sent · sent by the orchestrator" : "Sent"));
  section.append(sent ? part("sent", sent.text, sent.at) : el("p", "inbox-empty", "No prompt found before this report."));
  section.append(el("h4", "inbox-section notice-turn-head", "Reply"));
  const reply = view?.reply ?? [];
  if (reply.length === 0) section.append(el("p", "inbox-empty", "No answer in this turn."));
  reply.forEach((m, i) => section.append(part(`reply-${i}`, m.text, m.at)));
  // In the document now: mount, then fold the long parts.
  for (const { body, text } of pending) {
    md.mount(body, quietHtml(md.render(text)));
    unlinkLocal(body);
  }
  fitLongBodies(section, expanded);
}

/** Next to the click, inside the window; centred without one. */
function place(card: HTMLElement, at?: { x: number; y: number }): void {
  const w = card.offsetWidth;
  const h = card.offsetHeight;
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  if (!at) {
    card.style.left = `${Math.max(EDGE, (vw - w) / 2)}px`;
    card.style.top = `${Math.max(EDGE, (vh - h) / 3)}px`;
    return;
  }
  const left = Math.min(Math.max(EDGE, at.x - 24), Math.max(EDGE, vw - w - EDGE));
  const below = at.y + 16;
  const top = below + h <= vh - EDGE ? below : Math.max(EDGE, at.y - h - 16);
  card.style.left = `${left}px`;
  card.style.top = `${top}px`;
}
