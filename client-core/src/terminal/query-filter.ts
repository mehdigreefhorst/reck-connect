// A program asks its terminal things (where is the cursor, what colour is
// the background) and reads the answer as input. With a chat live in two
// windows both terminals would answer, and the second answer lands as typed
// text. Answers can't be told from keys on the way out (a cursor report and
// Shift+F3 are the same bytes), so a terminal that must not answer swallows
// the question instead.

interface Disposable {
  dispose(): void;
}

export interface QueryParser {
  registerCsiHandler(
    id: { prefix?: string; intermediates?: string; final: string },
    cb: () => boolean,
  ): Disposable;
  registerDcsHandler(id: { intermediates?: string; final: string }, cb: () => boolean): Disposable;
  registerOscHandler(ident: number, cb: (data: string) => boolean): Disposable;
}

const CSI_QUERIES: ReadonlyArray<{ prefix?: string; intermediates?: string; final: string }> = [
  { final: "c" }, // device attributes
  { prefix: ">", final: "c" },
  { final: "n" }, // status and cursor position
  { prefix: "?", final: "n" },
  { intermediates: "$", final: "p" }, // is this mode on
  { prefix: "?", intermediates: "$", final: "p" },
];

/** Palette, foreground, background and cursor colour. */
const COLOUR_OSCS = [4, 10, 11, 12] as const;

/** Swallow queries while `swallow()` is true; let everything else through. */
export function installQueryFilter(parser: QueryParser, swallow: () => boolean): void {
  for (const id of CSI_QUERIES) parser.registerCsiHandler(id, swallow);
  parser.registerDcsHandler({ intermediates: "$", final: "q" }, swallow);
  for (const n of COLOUR_OSCS) {
    parser.registerOscHandler(n, (data) => swallow() && data.split(";").includes("?"));
  }
}
