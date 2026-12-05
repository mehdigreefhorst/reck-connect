// Inbox data for the Inbox view e2e: shaped like a real station's —
// two named inboxes (git-hub, decision-pages) and personal ones — with
// enough messages that the lists have to scroll.

import type { Chat, InboxInfo, InboxLogEntry } from "../../proto/proto";
import { mockChat } from "./mock-daemons";

const M = "station";
const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString().replace(/\.\d{3}Z$/, "Z");

export const inboxChats: Chat[] = [
  mockChat(M, "cyborgstudio", "hub", { project_name: "CyborgStudio", name: "git hub watcher" }),
  mockChat(M, "cyborgstudio", "pages", { project_name: "CyborgStudio", name: "decision pages" }),
  mockChat(M, "reck-connect", "rc", { project_name: "reck-connect", name: "inbox polish" }),
  mockChat(M, "myskills", "ms", { project_name: "MySkills", name: "skill audit" }),
  mockChat(M, "obsidian-brain", "ob", { project_name: "Obsidian-Brain", name: "weekly notes" }),
];
const [hub, pages, rc, ms] = inboxChats;
const sub = (c: Chat, unread: number, permission: "ask" | "act" = "ask") => ({
  chat_id: c.id,
  name: `${c.project_name} / ${c.name}`,
  read_up_to: unread ? "" : "m1",
  unread,
  permission,
});

function messages(inbox: string, n: number, readers: Chat[], unreaders: Chat[]): InboxLogEntry[] {
  return Array.from({ length: n }, (_, i) => ({
    message: {
      id: `${inbox}-${n - i}`,
      inbox,
      from: i % 3 === 0 ? "github" : i % 3 === 1 ? "orchestrator" : "decision-pages",
      title: i % 2 === 0
        ? `PR #${270 - i} opened: fix the inbox view's contrast and spacing`
        : `Decision needed: ship the station update tonight or wait for review (${i})`,
      body: i % 2 === 0
        ? `A pull request was opened in mehdigreefhorst/reck-connect.\n\nChecks: 3 passed, 1 pending.\nReviewers requested: none yet.`
        : `Two options are on the decision page. Option A ships now and restarts the station daemon; option B waits for the review.`,
      url: i % 2 === 0 ? `https://github.com/mehdigreefhorst/reck-connect/pull/${270 - i}` : undefined,
      at: minutesAgo(i * 37 + 2),
    },
    read_by: i < 2 ? [] : readers.map((c) => c.id),
    unread_by: i < 2 ? unreaders.map((c) => c.id) : [],
  }));
}

export const inboxes: InboxInfo[] = [
  { name: "git-hub", personal: false, paused: false, owner: "main", subscribers: [sub(hub, 2, "act"), sub(rc, 0)], messages: 14 },
  { name: "decision-pages", personal: false, paused: false, owner: "main", subscribers: [sub(pages, 0)], messages: 9 },
  { name: "nightly-builds", personal: false, paused: true, owner: "", subscribers: [], messages: 0 },
  ...inboxChats.map((c, i): InboxInfo => ({
    name: `@${c.id}`, personal: true, paused: false, owner: "", subscribers: [sub(c, i % 2)], messages: i,
  })),
];
inboxes[0].last = messages("git-hub", 1, [], [])[0].message;
inboxes[1].last = messages("decision-pages", 1, [], [])[0].message;

export const inboxMessages: Record<string, InboxLogEntry[]> = {
  "git-hub": messages("git-hub", 14, [rc], [hub]),
  "decision-pages": messages("decision-pages", 9, [pages], [pages]),
  [`@${ms.id}`]: messages("direct", 3, [ms], []),
};

// --- Shaped like the live station (5 Dec): the orchestrator and an unnamed
// chat carry the daemon's "<project id>/<8 hex>" seed name, bodies are
// Markdown (forge and decision-page senders), one message is long, and one
// inbox is empty. Used by inbox-real-data.spec.ts.

const orch = mockChat(M, "__reck_orchestrator__", "baccda15", {
  project_name: "Orchestrator",
  name: "__reck_orchestrator__/baccda15",
});
const unnamed = mockChat(M, "cyborgstudio", "5aa8dca4", { project_name: "CyborgStudio", name: "cyborgstudio/5aa8dca4" });
export const realChats: Chat[] = [orch, unnamed, ...inboxChats];

const forgeBody = (what: string) =>
  `Actor: agent claude-code\n\n${what} See [the board](https://git.example.com/mehdi/hub-test/projects/1).\n\n---\n_via forge, agent: claude-code_`;
const decisionBody =
  "**\"I'm done\" was pressed** on the decision page. 0 questions are still open.\n\n" +
  "- Option A: ship tonight, restart the station daemon\n- Option B: wait for the review\n\n" +
  "Read the answers with `read_inbox` and act on them. Details: [the decision page](https://claude.ai/artifact/example).";
const longBody = Array.from({ length: 6 }, (_, i) =>
  `Paragraph ${i + 1}. The nightly build on the station finished with warnings in the satellite package; ` +
  `the renderer bundle grew by 4 kB and two e2e specs were retried once before passing. Nothing needs doing ` +
  `tonight, but the retries are worth a look when someone has time.`,
).join("\n\n");

const entry = (id: string, inbox: string, from: string, title: string, body: string, url: string | undefined, min: number, readers: Chat[]): InboxLogEntry => ({
  message: { id, inbox, from, title, body, url, at: minutesAgo(min) },
  read_by: readers.map((c) => c.id),
  unread_by: [],
});

export const realInboxes: InboxInfo[] = [
  {
    name: "git-hub", personal: false, paused: false, owner: "main", messages: 3,
    subscribers: [sub(orch, 0, "ask"), sub(unnamed, 1, "ask")],
  },
  {
    name: "decision-pages", personal: false, paused: false, owner: "main", messages: 2,
    subscribers: [sub(orch, 0, "ask")],
  },
  { name: "nightly-builds", personal: false, paused: false, owner: "", messages: 0, subscribers: [] },
  { name: `@${orch.id}`, personal: true, paused: false, owner: "", messages: 1, subscribers: [sub(orch, 0)] },
  { name: `@${unnamed.id}`, personal: true, paused: false, owner: "", messages: 0, subscribers: [sub(unnamed, 0)] },
];
export const realMessages: Record<string, InboxLogEntry[]> = {
  "git-hub": [
    entry("inb-99", "git-hub", "forge", "mehdi/hub-test#2 issue opened: Drag test 2: left in Orchestrator", forgeBody("Test issue, nothing to pick up."), "https://git.example.com/mehdi/hub-test/issues/2", 28, [orch]),
    entry("inb-98", "git-hub", "forge", "mehdi/hub-test#2 moved to Orchestrator on the board", forgeBody("The issue is now in the Orchestrator lane: read it and pick it up."), "https://git.example.com/mehdi/hub-test/issues/2", 61, [orch]),
    entry("inb-97", "git-hub", "nightly", "Nightly build: satellite passed with warnings", longBody, undefined, 300, [orch]),
  ],
  "decision-pages": [
    entry("inb-63", "decision-pages", "decision-page", "Decision page done: ship the station update tonight?", decisionBody, "https://claude.ai/artifact/example", 120, [orch]),
    entry("inb-44", "decision-pages", "decision-page", "Decision page done: no body", "", undefined, 240, [orch]),
  ],
};

/** A chat's full report as the orchestrator gets it: Markdown, ~1500
 *  characters (the daemon's cap), several paragraphs and a list. */
export const longReport =
  "**Done: the Inbox view fix is installed and running on the Mac.** The new build replaced the app at 23:34; " +
  "the local daemon came back five seconds later and the station connection is up (24 open connections).\n\n" +
  "What changed for the user:\n\n" +
  "- secondary text is readable in both themes (at least 6:1 against the card)\n" +
  "- both columns scroll inside the card instead of spilling past it\n" +
  "- the dropdowns and the Remove button look like the rest of the app\n\n" +
  "Still open: three things the live data shows that the mock did not. The orchestrator appears under its " +
  "internal seed name, message bodies show their Markdown as plain text, and the links under each message " +
  "cannot be clicked. None of them blocks the fix, but each makes a long report harder to read than it needs " +
  "to be, and the reports are the longest messages anyone reads here.\n\n" +
  "Next step is a follow-up PR on top of #270 (`feat/inbox-view-polish`) that renders the Markdown with the " +
  "app's own renderer, opens links in the browser, and names the orchestrator as the rest of the app does. " +
  "Nothing on the station changes; the app needs one more restart to pick it up, and that waits for a go.";

realInboxes[3].messages = 2;
realMessages[`@${orch.id}`] = [
  {
    message: { id: "inb-95", inbox: "report", from: "reck-connect / mac-app-update", title: "Report from reck-connect / mac-app-update", body: longReport, at: minutesAgo(9) },
    read_by: [orch.id],
    unread_by: [],
  },
  entry("inb-94", "direct", "orchestrator", "Short note", "Seen, thanks.", undefined, 40, [orch]),
];
