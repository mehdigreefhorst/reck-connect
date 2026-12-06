// Wiring for notice lines and summary entries (issue #281), shared by the
// main window and a detached pane window: which daemon to ask, which chat
// ids the clicking pane has, and the two ways to show a message.

import type { ApiClient, ChatRef } from "@client-core/api/client";
import type { ChatSummary, InboxMessage } from "@proto/proto";
import type { HostRef } from "../../host";
import { openInboxOverlay } from "./inbox-view";
import { openNoticeCard, type TurnView } from "./notice-card";
import type { NoticeLine } from "./notice-line";
import { chatIdCandidates, chatIsElsewhere, pickHostForChat } from "./notice-match";
import { loadTurn, openNotice } from "./notice-open";
import { DEFAULT_NOTICE_OPENS, loadNoticeOpens, type NoticeOpens } from "./notice-setting";

export interface NoticeEnv {
  api(host: HostRef): ApiClient;
  /** The hosts to look for a chat's machine on, and the fallback. */
  hosts(): HostRef[];
  home: HostRef;
  notify(message: string): void;
}

export interface NoticePane {
  paneId: string;
  host: HostRef;
  projectId: string | null;
  /** The session the app last saw for the pane, if any. */
  sessionId?: string;
}

/** The setting, kept current: read when a link is hovered, used on click. */
export function noticePreference(): { get(): NoticeOpens } {
  let value: NoticeOpens = DEFAULT_NOTICE_OPENS;
  let readAt = 0;
  const refresh = () => {
    // Hovering asks often; the settings file is read at most every few seconds.
    if (Date.now() - readAt < 3_000) return;
    readAt = Date.now();
    void loadNoticeOpens().then(
      (v) => (value = v),
      () => {},
    );
  };
  refresh();
  return {
    get() {
      refresh();
      return value;
    },
  };
}

/** Each host's machine name, asked once. */
function machineNames(env: NoticeEnv): () => Promise<Partial<Record<HostRef, string | null>>> {
  const known = new Map<HostRef, string | null>();
  return async () => {
    await Promise.all(
      env.hosts().map(async (h) => {
        if (known.get(h)) return;
        try {
          known.set(h, (await env.api(h).health()).machine ?? null);
        } catch {
          known.set(h, null);
        }
      }),
    );
    return Object.fromEntries(known);
  };
}

/** How a summary came to be, as the Summaries panel says it. */
const SUMMARY_LABEL: Record<string, string> = {
  finished: "finished",
  failed: "failed",
  report: "reported",
  settle: "settled",
  now: "asked for",
};

export interface NoticeOpener {
  open(pane: NoticePane, line: NoticeLine, mode: NoticeOpens, ev?: MouseEvent): void;
  openSummary(pane: NoticePane, chatName: string, s: ChatSummary): void;
}

export function createNoticeOpener(env: NoticeEnv): NoticeOpener {
  const machines = machineNames(env);

  async function chatIds(pane: NoticePane): Promise<string[]> {
    const api = env.api(pane.host);
    const machine = (await machines())[pane.host] ?? (await api.health()).machine ?? "";
    const sessions = [pane.sessionId ?? ""];
    if (pane.projectId) {
      // The pane's session now: after /clear it is a new one.
      try {
        const detail = await api.getProject(pane.projectId, { autoSpawn: false });
        sessions.push(detail.panes.find((p) => p.id === pane.paneId)?.session_id ?? "");
      } catch {
        // The last one seen still names it.
      }
    }
    return pane.projectId ? chatIdCandidates(machine, pane.projectId, pane.paneId, sessions) : [];
  }

  /** A report's turn: chat X on its own machine; the clicking pane is the
   *  orchestrator whose send may have started it. */
  async function reportTurn(pane: NoticePane, m: InboxMessage): Promise<TurnView | null> {
    const x = m.sender_chat;
    if (!x) return null;
    const known = await machines();
    if (chatIsElsewhere(x, known)) {
      throw new Error("that chat runs on another machine, which this window can't reach. Open the notice from the main window.");
    }
    const host = pickHostForChat(x, known, env.home);
    const own: ChatRef = pane.sessionId ? { session: pane.sessionId } : { pane: pane.paneId };
    return loadTurn(m, { api: env.api(host), chat: x, ids: [x] }, { api: env.api(pane.host), chat: own });
  }

  const showInbox = (pane: NoticePane) => (focus: { inbox: string; ids: string[] }) =>
    openInboxOverlay({ api: env.api(pane.host), focus });

  return {
    open(pane, line, mode, ev) {
      void openNotice(
        line,
        mode,
        {
          api: env.api(pane.host),
          chatIds: () => chatIds(pane),
          loadTurn: (m) => reportTurn(pane, m),
          showPopup: (opts) => openNoticeCard(opts),
          showInbox: showInbox(pane),
          notify: env.notify,
        },
        ev ? { x: ev.clientX, y: ev.clientY } : undefined,
      );
    },

    // A summary opens the same card: the summary as the message, and the
    // turn before it from the pane's own chat.
    openSummary(pane, chatName, s) {
      const chat: ChatRef = pane.sessionId ? { session: pane.sessionId } : { pane: pane.paneId };
      const message: InboxMessage = {
        id: "summary",
        inbox: "report",
        from: chatName,
        title: `Summary, ${SUMMARY_LABEL[s.outcome || s.trigger] ?? s.trigger}`,
        body: s.text,
        at: s.at,
      };
      openNoticeCard({
        found: [{ inbox: "", message }],
        withTurn: true,
        loadTurn: (m) => loadTurn(m, { api: env.api(pane.host), chat, ids: [] }, null),
      });
    },
  };
}
