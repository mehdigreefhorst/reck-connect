// "A notice opens: Pop-up / Inbox view" (issue #281). ⌘-click on a notice
// line opens it the preferred way, ⇧⌘-click the other way; a plain click
// is the terminal's. Stored as a top-level config key, like hoverToFocus.

export type NoticeOpens = "popup" | "inbox";

export const NOTICE_OPENS_KEY = "noticeOpens";
export const DEFAULT_NOTICE_OPENS: NoticeOpens = "popup";

export async function loadNoticeOpens(): Promise<NoticeOpens> {
  const raw = await window.reckAPI.config.get<string>(NOTICE_OPENS_KEY);
  return raw === "inbox" ? "inbox" : DEFAULT_NOTICE_OPENS;
}

export async function saveNoticeOpens(v: NoticeOpens): Promise<void> {
  await window.reckAPI.config.set(NOTICE_OPENS_KEY, v === "inbox" ? "inbox" : "popup");
}

const other = (v: NoticeOpens): NoticeOpens => (v === "popup" ? "inbox" : "popup");

/** What a click on a notice line does: null for a click without ⌘. */
export function noticeAction(ev: { metaKey: boolean; shiftKey: boolean }, preferred: NoticeOpens): NoticeOpens | null {
  if (!ev.metaKey) return null;
  return ev.shiftKey ? other(preferred) : preferred;
}

const SAYS: Record<NoticeOpens, string> = { popup: "open the message", inbox: "open it in the Inbox" };

export function noticeTooltip(preferred: NoticeOpens): string {
  return `⌘-click: ${SAYS[preferred]} · ⇧⌘-click: ${SAYS[other(preferred)]}`;
}
