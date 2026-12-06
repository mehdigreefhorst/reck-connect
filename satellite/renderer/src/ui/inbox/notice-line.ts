// Reading a notice line in a pane's terminal (issue #281): the `← reck:`
// line Claude Code draws for a Reck channel event, and the `[reck inbox]` /
// `[reck report]` / `[reck request]` lines typed in when the channel is off.
//
// A current daemon starts the text with the message ids:
//   ← reck: inb-412 · decision-page: Decision page done. 1 new: 1 direct. …
//   ← reck: inb-9,411,412 · 3 new: 2 in issues, 1 report. …
//   [reck report] inb-2 · web / fix-login: finished: tests pass
// An older one does not; then `rest` (the visible text) is all the matcher
// has. Only ids right after the marker count, so a sender's title cannot
// add any. Any program can print such a line: the matcher checks the ids.

export type NoticeSource = "channel" | "typed-inbox" | "typed-report" | "typed-request";

export interface NoticeLine {
  source: NoticeSource;
  /** "inb-412", …; empty when the line shows none (or they are cut). */
  ids: string[];
  /** The N of an "N new: …" line. */
  count?: number;
  /** The visible text after the marker and the ids, without a final "…". */
  rest: string;
  /** The line was cut short with "…". */
  cut: boolean;
  /** Where the link runs in the scanned text: the marker to the end. */
  start: number;
  end: number;
  text: string;
}

// "←" then optional space then "reck:" at a word start; or a typed marker.
const MARKER = /(←\s*reck:)|(\[reck (inbox|report|request)\])/g;
const IDS = /^\s*inb-(\d+(?:,\d+)*)\s+·\s+/;
const COUNT = /^(\d+) new:/;
const TRAILING_ID = /\(inb-(\d+)\)\s*$/;
const CUT = /…\s*$/;

function sourceOf(m: RegExpExecArray): NoticeSource {
  if (m[1]) return "channel";
  return m[3] === "report" ? "typed-report" : m[3] === "request" ? "typed-request" : "typed-inbox";
}

/** The notice lines in `text`, each running from its marker to the end of
 *  the text or the next marker. */
export function parseNoticeLines(text: string): NoticeLine[] {
  if (typeof text !== "string" || text === "") return [];
  const marks: RegExpExecArray[] = [];
  MARKER.lastIndex = 0;
  for (let m = MARKER.exec(text); m; m = MARKER.exec(text)) {
    // "← reck:" must not be the tail of a longer word ("←reckless:" is
    // ruled out by the colon right after reck).
    marks.push(m);
  }
  const out: NoticeLine[] = [];
  marks.forEach((m, i) => {
    const start = m.index;
    const end = i + 1 < marks.length ? marks[i + 1].index : text.length;
    const lineText = text.slice(start, end).replace(/\s+$/, "");
    let body = text.slice(start + m[0].length, start + lineText.length);
    const cut = CUT.test(body);
    if (cut) body = body.replace(CUT, "");
    let ids: string[] = [];
    const idm = IDS.exec(body);
    if (idm) {
      ids = [...new Set(idm[1].split(","))].map((n) => `inb-${n}`);
      body = body.slice(idm[0].length);
    } else {
      body = body.replace(/^\s+/, "");
      // The old typed line named its id at its end.
      const tail = sourceOf(m) === "typed-inbox" && !cut ? TRAILING_ID.exec(body) : null;
      if (tail) ids = [`inb-${tail[1]}`];
    }
    const cm = COUNT.exec(body);
    out.push({
      source: sourceOf(m),
      ids,
      ...(cm ? { count: Number(cm[1]) } : {}),
      rest: body.replace(/\s+$/, ""),
      cut,
      start,
      end: start + lineText.length,
      text: lineText,
    });
  });
  return out;
}
