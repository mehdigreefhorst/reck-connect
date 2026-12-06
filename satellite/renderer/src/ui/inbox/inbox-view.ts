// The Inbox view (issue #242): an overlay listing this daemon's inboxes,
// the chats that get each, their recent messages with who has read them,
// and each chat's permission (ask first / act). Creating inboxes and
// sender keys is left to the orchestrator's tools: a key is shown once,
// which belongs in a chat, not a list.
//
// It refreshes every 10 s while open, and after each change.
// ponytail: polling a local daemon; a websocket event if it ever matters.

import type { ApiClient } from "@client-core/api/client";
import { HttpError } from "@client-core/api/client";
import type { Chat, InboxInfo, InboxLogEntry, InboxPermission, InboxSenderInfo } from "@proto/proto";
import { iconClose } from "../icons";
import { renderChatPicker } from "./chat-picker";
import { el } from "./dom";
import { defaultInbox, inboxTitle } from "./inbox-format";
import { renderInboxList } from "./inbox-list";
import { createMarkdownRenderer } from "../../viewer/MarkdownRenderer";
import { fitLongBodies, focusKey, renderMessages, restoreFocus, showMessages } from "./message-list";
import { renderSubscribers } from "./subscriber-table";
import { renderSenderWaits, waitSelect } from "./wait-select";

const REFRESH_MS = 10_000;

export interface InboxOverlayOpts {
  api: ApiClient;
  /** Open at these messages of this inbox: selected, lit and scrolled to
   *  (a ⌘-clicked notice line, #281). */
  focus?: { inbox: string; ids: string[] };
}

/** How far back the view reads an inbox it was opened at a message of. */
const FOCUS_LOG_LIMIT = 200;

let openOverlay: HTMLElement | null = null;
let closeOverlay: (() => void) | null = null;

interface State {
  inboxes: InboxInfo[];
  senders: InboxSenderInfo[];
  defaultWait: number;
  chats: Chat[];
  entries: InboxLogEntry[];
  selected: string;
  status: string;
}

function errorText(err: unknown): string {
  if (err instanceof HttpError) return err.body.trim() || `${err.status} ${err.statusText}`;
  return err instanceof Error ? err.message : String(err);
}

export function openInboxOverlay(opts: InboxOverlayOpts): void {
  if (openOverlay && opts.focus) closeOverlay?.();
  if (openOverlay) {
    (openOverlay.querySelector(".usage-card") as HTMLElement | null)?.focus();
    return;
  }
  const { api, focus } = opts;
  const state: State = {
    inboxes: [], senders: [], defaultWait: 10, chats: [], entries: [], selected: focus?.inbox ?? "", status: "Loading…",
  };
  // The messages to light while their inbox is shown; scrolled to once.
  const lit = new Set(focus?.ids ?? []);
  let scrollTo = focus?.ids[0] ?? "";

  const overlay = el("div", "usage-overlay");
  const card = el("div", "usage-card inbox-card");
  card.setAttribute("role", "dialog");
  card.setAttribute("aria-label", "Inboxes");
  card.tabIndex = -1;
  const head = el("div", "usage-head");
  const close = el("button", "icon-btn usage-close");
  close.type = "button";
  close.title = "Close (Esc)";
  close.innerHTML = iconClose; // a static icon, not data
  head.append(el("h2", "usage-title", "Inboxes"), close);
  const body = el("div", "inbox-body");
  const status = el("div", "inbox-status");
  card.append(head, body, status);
  overlay.append(card);

  // Message bodies are Markdown; links in them open in the browser.
  const md = createMarkdownRenderer({
    imagesUnsupportedHost: true,
    onExternalActivate: (href) => {
      window.open(href, "_blank", "noopener");
    },
  });
  const expanded = new Set<string>(lit);

  const names = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const info of state.inboxes) for (const s of info.subscribers) if (s.name) out[s.chat_id] = s.name;
    return out;
  };

  function render(): void {
    const before = body.querySelector<HTMLElement>(".inbox-messages");
    const focused = before ? focusKey(before) : null;
    const current = state.inboxes.find((i) => i.name === state.selected);
    const side = renderInboxList(state.inboxes, state.selected, (name) => {
      state.selected = name;
      void refresh();
    });
    const main = el("div", "inbox-main");
    if (current) {
      const title = el("h3", "inbox-title", inboxTitle(current));
      const facts = [current.paused ? "paused: posts are refused" : "", current.owner ? `owned by orchestrator ${current.owner}` : ""]
        .filter(Boolean)
        .join(" · ");
      main.append(title);
      if (facts) main.append(el("p", "inbox-facts", facts));
      if (!current.personal) {
        const wait = el("p", "inbox-facts", "Wait before telling a chat ");
        wait.append(waitSelect(current.wait_seconds, state.defaultWait, setInboxWait));
        main.append(wait);
      }
      main.append(el("h4", "inbox-section", "Chats that get it"));
      main.append(renderSubscribers(current, { onRemove: unsubscribe, onPermission: setPermission }));
      if (!current.personal) main.append(renderChatPicker(state.chats, current, subscribe));
      main.append(el("h4", "inbox-section", "Recent messages"));
      main.append(renderMessages(state.entries, names(), { md, expanded }));
    }
    main.append(el("h4", "inbox-section", "Sender keys: wait for what each posts to a chat's own inbox"));
    main.append(renderSenderWaits(state.senders, state.defaultWait, setSenderWait));
    body.replaceChildren(side, main);
    const messages = main.querySelector<HTMLElement>(".inbox-messages");
    if (messages) {
      showMessages(messages, { md, expanded });
      restoreFocus(messages, focused);
      if (focus && state.selected === focus.inbox) light(messages);
    }
    status.textContent = state.status;
  }

  function light(messages: HTMLElement): void {
    for (const item of messages.querySelectorAll<HTMLElement>(".inbox-msg")) {
      const on = lit.has(item.dataset.id ?? "");
      item.classList.toggle("inbox-msg-focus", on);
      if (on && item.dataset.id === scrollTo) {
        scrollTo = "";
        item.scrollIntoView({ block: "start" });
      }
    }
  }

  // Each refresh has a number; a slower, older one that finishes after a
  // newer one is dropped, so a late poll cannot show another inbox's
  // messages under the one selected.
  let latest = 0;
  let shown = "";
  async function refresh(): Promise<void> {
    const mine = ++latest;
    const selected = state.selected;
    let next: Pick<State, "inboxes" | "senders" | "defaultWait" | "chats" | "entries" | "selected" | "status">;
    try {
      const [list, { chats }] = await Promise.all([api.listInboxes(), api.listChats()]);
      const { inboxes } = list;
      const senders = list.senders ?? [];
      const defaultWait = list.default_wait_seconds ?? 10;
      const pick = inboxes.some((i) => i.name === selected) ? selected : defaultInbox(inboxes);
      const limit = focus && pick === focus.inbox ? FOCUS_LOG_LIMIT : undefined;
      const entries = pick ? (await api.inboxMessages(pick, limit)).entries : [];
      next = { inboxes, senders, defaultWait, chats, entries, selected: pick, status: "" };
    } catch (err) {
      next = { ...state, status: `Could not load the inboxes: ${errorText(err)}` };
    }
    if (mine !== latest || overlay !== openOverlay) return;
    Object.assign(state, next);
    // Re-render only on a change, so a poll does not reset scrolling.
    const snapshot = JSON.stringify(next);
    if (snapshot === shown) return;
    shown = snapshot;
    render();
  }

  // A poll waits while a dropdown has focus: re-rendering would close it.
  // Focus in a message is put back by render() instead.
  const poll = () => {
    const focus = document.activeElement;
    if (focus instanceof HTMLSelectElement && card.contains(focus)) return;
    void refresh();
  };

  async function act(what: Promise<void>, failure: string): Promise<void> {
    try {
      await what;
    } catch (err) {
      if (overlay !== openOverlay) return; // closed while the request ran
      state.status = `${failure}: ${errorText(err)}`;
      shown = ""; // the next refresh clears the message
      render();
      return;
    }
    await refresh();
  }

  const subscribe = (chatId: string) =>
    void act(api.setInboxSubscription(state.selected, chatId, true), "Could not add that chat");
  const unsubscribe = (chatId: string) =>
    void act(api.setInboxSubscription(state.selected, chatId, false), "Could not remove that chat");
  const setPermission = (chatId: string, mode: InboxPermission) =>
    void act(api.setInboxPermission(chatId, mode), "Could not change that setting");
  const setInboxWait = (secs: number) =>
    void act(api.setInboxWait({ inbox: state.selected }, secs), "Could not change the wait");
  const setSenderWait = (sender: string, secs: number) =>
    void act(api.setInboxWait({ sender }, secs), "Could not change the wait");

  // A wider or narrower window wraps bodies differently: fit them again.
  let refit = 0;
  const onResize = () => {
    cancelAnimationFrame(refit);
    refit = requestAnimationFrame(() => {
      const messages = body.querySelector<HTMLElement>(".inbox-messages");
      if (messages) fitLongBodies(messages, expanded);
    });
  };
  window.addEventListener("resize", onResize);

  const prevFocus = document.activeElement as HTMLElement | null;
  const timer = window.setInterval(poll, REFRESH_MS);
  const shut = () => {
    window.clearInterval(timer);
    window.removeEventListener("resize", onResize);
    cancelAnimationFrame(refit);
    md.dispose();
    window.removeEventListener("keydown", onKey, true);
    overlay.remove();
    openOverlay = null;
    closeOverlay = null;
    prevFocus?.focus?.();
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") {
      e.stopPropagation();
      shut();
    }
  };
  close.addEventListener("click", shut);
  overlay.addEventListener("mousedown", (e) => {
    if (e.target === overlay) shut();
  });
  window.addEventListener("keydown", onKey, true);

  document.body.appendChild(overlay);
  openOverlay = overlay;
  closeOverlay = shut;
  render();
  card.focus();
  void refresh();
}
