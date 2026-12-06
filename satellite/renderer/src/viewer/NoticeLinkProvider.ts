// Registers an xterm link provider for Reck's notice lines (issue #281):
// the `← reck:` line Claude Code draws for a channel event, and the typed
// `[reck inbox]` / `[reck report]` lines. ⌘-click opens the message the
// preferred way (pop-up or Inbox view), ⇧⌘-click the other way; a plain
// click stays the terminal's.
//
// A sibling of ImageMarkerLinkProvider. The line may be soft-wrapped by
// xterm (collectWrapRun joins those rows) or wrapped by Claude Code itself
// into indented rows below it, which this provider joins too, from
// whichever row is hovered. The match carries everything the handler
// needs, so links are emitted synchronously (xterm drops late ones).

import {
  collectWrapRun,
  projectMatchOntoLines,
  type WrapRun,
  type XtermLinkProvider,
  type XtermLinkProviderTerminal,
} from "./PathLinkProvider";
import { showLinkTooltip, hideLinkTooltip } from "./linkTooltip";
import { parseNoticeLines, type NoticeLine } from "../ui/inbox/notice-line";
import { noticeAction, noticeTooltip, type NoticeOpens } from "../ui/inbox/notice-setting";

export interface NoticeLinkProviderDeps {
  /** The setting, read when the link is hovered and clicked. */
  preferred(): NoticeOpens;
  /** A ⌘-click: open `line` as `mode`. */
  onActivate(line: NoticeLine, mode: NoticeOpens, event: MouseEvent): void;
}

/** Rows Claude Code may wrap one notice into. */
const MAX_ROWS = 12;
const MARKER = /←\s*reck:|\[reck (inbox|report|request)\]/;
/** A row that starts another element: a tool's output, a reply, a box. */
const NEW_ELEMENT = /^\s*[⎿⏺●│╭╰>✻*-]/;

type Row = { text: string; length: number; xtermColOffset: number };
interface Run {
  startLine0: number;
  rows: Row[];
}

function softRun(term: XtermLinkProviderTerminal, line0: number): WrapRun | null {
  const r = collectWrapRun(term, line0);
  return r && r.lines.length > 0 ? r : null;
}

function joined(run: { rows: Row[] }): string {
  return run.rows.map((r) => r.text).join("");
}

/** A row Claude Code indented under a notice: it continues the line.
 *  One space of the indent is kept so the joined words stay apart. */
function continuation(run: WrapRun): Row[] | null {
  const first = run.lines[0];
  const raw = first.text;
  if (!/^\s+\S/.test(raw) || NEW_ELEMENT.test(raw) || MARKER.test(run.joinedText)) return null;
  const indent = raw.length - raw.replace(/^\s+/, "").length;
  return [
    { text: raw.slice(indent - 1), length: raw.length - indent + 1, xtermColOffset: indent - 1 },
    ...run.lines.slice(1).map((l) => ({ text: l.text, length: l.length, xtermColOffset: l.xtermColOffset ?? 0 })),
  ];
}

/** The rows of the notice that `hovered0` is part of, or null. */
export function collectNoticeRun(term: XtermLinkProviderTerminal, hovered0: number): Run | null {
  let head = softRun(term, hovered0);
  if (!head) return null;
  // Walk up over indented continuation rows to the row with the marker.
  let steps = 0;
  while (!MARKER.test(head.joinedText)) {
    if (!continuation(head) || head.startLine0 === 0 || ++steps > MAX_ROWS) return null;
    const above = softRun(term, head.startLine0 - 1);
    if (!above) return null;
    head = above;
  }
  const run: Run = {
    startLine0: head.startLine0,
    rows: head.lines.map((l) => ({ text: l.text, length: l.length, xtermColOffset: l.xtermColOffset ?? 0 })),
  };
  // A cut line ("…") has nothing after it; otherwise take the indented rows.
  let next = head.startLine0 + head.lines.length;
  while (!/…\s*$/.test(joined(run)) && run.rows.length < MAX_ROWS) {
    const below = softRun(term, next);
    const rows = below && below.startLine0 === next ? continuation(below) : null;
    if (!below || !rows) break;
    run.rows.push(...rows);
    next += below.lines.length;
  }
  return run;
}

export function installNoticeLinkProvider(
  term: XtermLinkProviderTerminal,
  deps: NoticeLinkProviderDeps,
): { dispose: () => void } {
  const provider: XtermLinkProvider = {
    provideLinks(bufferLineNumber, callback) {
      const run = collectNoticeRun(term, bufferLineNumber - 1);
      const notices = run ? parseNoticeLines(joined(run)) : [];
      if (!run || notices.length === 0) {
        callback(undefined);
        return;
      }
      const startLine1 = run.startLine0 + 1;
      const links: Array<{
        text: string;
        range: ReturnType<typeof projectMatchOntoLines>[number];
        activate: (event: MouseEvent, text: string) => void;
        hover: (event: MouseEvent, text: string) => void;
        leave: () => void;
      }> = [];
      for (const notice of notices) {
        for (const range of projectMatchOntoLines(notice, run.rows, startLine1)) {
          links.push({
            text: notice.text,
            range,
            activate(ev) {
              const mode = noticeAction(ev, deps.preferred());
              if (!mode) return;
              // The card opens where the tooltip is: take it away.
              hideLinkTooltip();
              deps.onActivate(notice, mode, ev);
            },
            hover(ev) {
              showLinkTooltip(noticeTooltip(deps.preferred()), ev);
            },
            leave() {
              hideLinkTooltip();
            },
          });
        }
      }
      callback(links.length > 0 ? links : undefined);
    },
  };
  const disposable = term.registerLinkProvider(provider);
  return {
    dispose() {
      disposable.dispose();
    },
  };
}
