// The tab bar learns which panes are asleep from the per-project poll.
// The Orchestrate view shows panes of many projects, so it feeds the
// same store from the chat lists it already fetches.

import type { Chat, Pane } from "@proto/proto";

export function chatsToPanes(chats: Chat[], extra: Pane[] = []): Pane[] {
  // The orchestrator's chat is listed too (#222); its pane comes in
  // `extra` with fuller state, so that copy wins.
  const own = new Set(extra.map((p) => p.id));
  const panes: Pane[] = [];
  for (const c of chats) {
    if (!c.pane_id || own.has(c.pane_id)) continue;
    panes.push({
      id: c.pane_id,
      kind: c.kind,
      state: c.state === "asleep" ? "hibernated" : "running",
      stoplight: "gray",
      keep_awake: c.keep_awake === true,
      // Chat omits the flag when it is off.
      report_back: c.report_back === true,
    });
  }
  return [...panes, ...extra];
}
