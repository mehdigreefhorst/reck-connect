// Which chats the Orchestrate view shows next to the orchestrator, and in
// what order. Pure: the controller feeds it what the daemons report.

import type { Chat, PaneKind } from "@proto/proto";
import type { HostRef } from "../host";
import { defaultTabTitle } from "../layout/split-tree";
import { projectInitials } from "../ui/rail-collapse";

/** The orchestrator's own project; never listed among the chats. */
export const ORCHESTRATOR_PROJECT_ID = "__reck_orchestrator__";

export interface OrchTab {
  chatId: string;
  host: HostRef;
  projectId: string;
  projectName: string;
  /** The project's initials, as the mini rail shows them. */
  projectTag: string;
  paneId: string;
  sessionId?: string;
  title: string;
  kind: PaneKind;
  /** The pane has no process right now; shown because it was placed. */
  sleeping: boolean;
  /** Milliseconds since the epoch. */
  lastActiveAt: number;
  /** The orchestrator put it here, so it stays when it falls asleep. */
  placed: boolean;
}

export interface OrchTabsInput {
  /** Every chat each daemon reports, by the host that reported it. */
  chats: Record<HostRef, Chat[]>;
  /** Chat ids the orchestrator placed in the view. */
  placed: string[];
  /** Chats the user closed here (#343). */
  hidden: ReadonlySet<string>;
  /** Chats another open orchestrator placed: they are that one's (#343). */
  placedElsewhere?: ReadonlySet<string>;
  /** A better project name than the chat carries, when one is known. */
  projectName?: (host: HostRef, projectId: string) => string | undefined;
  /** Show only the placed chats, not every awake one (#283). */
  ownChatsOnly?: boolean;
}

const HOSTS: HostRef[] = ["station", "local"];

/**
 * The view's chat tabs: every awake Claude or Codex chat on either
 * machine, plus every chat the orchestrator placed (asleep included),
 * newest activity first; with ownChatsOnly, the placed chats alone. An
 * awake chat another orchestrator placed is left to that one. A chat the
 * user closed here stays out; the controller decides when it may return.
 */
export function buildOrchTabs(input: OrchTabsInput): OrchTab[] {
  const placed = new Set(input.placed);
  const out: OrchTab[] = [];
  const seen = new Set<string>();
  for (const host of HOSTS) {
    for (const c of input.chats[host] ?? []) {
      if (seen.has(c.id)) continue;
      if (c.kind === "shell" || c.state === "closed" || !c.pane_id) continue;
      if (c.project_id === ORCHESTRATOR_PROJECT_ID) continue;
      const isPlaced = placed.has(c.id);
      if (!isPlaced && (input.ownChatsOnly || !c.awake || input.placedElsewhere?.has(c.id))) continue;
      if (input.hidden.has(c.id)) continue;
      const lastActiveAt = Date.parse(c.last_active_at) || 0;
      seen.add(c.id);
      const projectName = input.projectName?.(host, c.project_id) ?? c.project_name;
      out.push({
        chatId: c.id,
        host,
        projectId: c.project_id,
        projectName,
        projectTag: projectInitials(projectName),
        paneId: c.pane_id,
        sessionId: c.session_id,
        title: c.name || defaultTabTitle(c.kind),
        kind: c.kind,
        sleeping: c.state === "asleep",
        lastActiveAt,
        placed: isPlaced,
      });
    }
  }
  return out.sort((a, b) => b.lastActiveAt - a.lastActiveAt);
}

/**
 * While the pointer is over the tab strip the order must not shift under
 * it: keep the previous order, add newcomers at the end, drop leavers.
 */
export function applyFrozenOrder(next: OrchTab[], previousOrder: string[], frozen: boolean): OrchTab[] {
  if (!frozen) return next;
  const byId = new Map(next.map((t) => [t.chatId, t]));
  const kept = previousOrder.flatMap((id) => {
    const t = byId.get(id);
    byId.delete(id);
    return t ? [t] : [];
  });
  return [...kept, ...byId.values()];
}
