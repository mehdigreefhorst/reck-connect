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
