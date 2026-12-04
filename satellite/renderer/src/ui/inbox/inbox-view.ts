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
import type { Chat, InboxInfo, InboxLogEntry, InboxPermission } from "@proto/proto";
import { iconClose } from "../icons";
import { renderChatPicker } from "./chat-picker";
import { el } from "./dom";
import { inboxTitle } from "./inbox-format";
import { renderInboxList } from "./inbox-list";
import { renderMessages } from "./message-list";
import { renderSubscribers } from "./subscriber-table";

const REFRESH_MS = 10_000;

export interface InboxOverlayOpts {
  api: ApiClient;
}

let openOverlay: HTMLElement | null = null;

interface State {
  inboxes: InboxInfo[];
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
  if (openOverlay) {
    (openOverlay.querySelector(".usage-card") as HTMLElement | null)?.focus();
    return;
  }
  const { api } = opts;
  const state: State = { inboxes: [], chats: [], entries: [], selected: "", status: "Loading…" };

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

  const names = (): Record<string, string> => {
    const out: Record<string, string> = {};
    for (const info of state.inboxes) for (const s of info.subscribers) if (s.name) out[s.chat_id] = s.name;
    return out;
  };

  function render(): void {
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
      main.append(el("h4", "inbox-section", "Chats that get it"));
      main.append(renderSubscribers(current, { onRemove: unsubscribe, onPermission: setPermission }));
      if (!current.personal) main.append(renderChatPicker(state.chats, current, subscribe));
      main.append(el("h4", "inbox-section", "Recent messages"));
      main.append(renderMessages(state.entries, names()));
    }
    body.replaceChildren(side, main);
    status.textContent = state.status;
  }

  async function refresh(): Promise<void> {
    try {
      const [{ inboxes }, { chats }] = await Promise.all([api.listInboxes(), api.listChats()]);
      state.inboxes = inboxes;
      state.chats = chats;
      if (!inboxes.some((i) => i.name === state.selected)) state.selected = inboxes[0]?.name ?? "";
      state.entries = state.selected ? (await api.inboxMessages(state.selected)).entries : [];
      state.status = "";
    } catch (err) {
      state.status = `Could not load the inboxes: ${errorText(err)}`;
    }
    if (openOverlay) render();
  }

  async function act(what: Promise<void>, failure: string): Promise<void> {
    try {
      await what;
    } catch (err) {
      state.status = `${failure}: ${errorText(err)}`;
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

  const prevFocus = document.activeElement as HTMLElement | null;
  const timer = window.setInterval(() => void refresh(), REFRESH_MS);
  const shut = () => {
    window.clearInterval(timer);
    window.removeEventListener("keydown", onKey, true);
    overlay.remove();
    openOverlay = null;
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
  render();
  card.focus();
  void refresh();
}
