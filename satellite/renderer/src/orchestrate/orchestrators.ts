// The orchestrators the Orchestrate view switches between, as the daemon
// reports them. Pure helpers; the controller holds the state.

import type { OrchestratorInfo, OrchShow, OrchViewMessage, Stoplight } from "@proto/proto";
import { FIRST_ORCHESTRATOR_ID, ORCH_TAB_TITLE, type OrchPinned } from "./tree";

export interface OrchEntry {
  id: string;
  name: string;
  first: boolean;
  /** Closed by the user: no tab, not started until opened again. */
  closed: boolean;
  /** Hidden by the user: no tab, but it keeps running (#283). */
  hidden: boolean;
  /** Its pane; null until one is known. */
  paneId: string | null;
  stoplight: Stoplight;
  /** Chat ids it placed in its view. */
  placed: string[];
  show?: OrchShow;
  /** Its side panel shows only `placed`, not every awake chat (#283). */
  ownChatsOnly: boolean;
}

/** What a daemon with one orchestrator (or before the list is known) has. */
export function firstOnly(paneId: string | null = null): OrchEntry[] {
  return [{ id: FIRST_ORCHESTRATOR_ID, name: ORCH_TAB_TITLE, first: true, closed: false, hidden: false, paneId, stoplight: "gray", placed: [], ownChatsOnly: false }];
}

/**
 * The orchestrators in a view message. A daemon from before there could
 * be more than one sends only the top-level fields, which are the first's.
 */
export function entriesFromView(v: OrchViewMessage): OrchEntry[] {
  if (v.orchestrators && v.orchestrators.length > 0) {
    return v.orchestrators.map((o) => ({
      id: o.id,
      name: o.name,
      first: o.first,
      closed: o.closed === true,
      hidden: o.hidden === true,
      paneId: o.pane_id ?? null,
      stoplight: o.stoplight,
      placed: o.placed ?? [],
      show: o.show,
      ownChatsOnly: o.own_chats_only === true,
    }));
  }
  return [{ ...firstOnly(v.pane_id ?? null)[0], stoplight: v.stoplight, placed: v.placed ?? [], show: v.show }];
}

/** The list from GET /orchestrator/list, keeping what is already known of each. */
export function entriesFromList(list: OrchestratorInfo[], known: OrchEntry[]): OrchEntry[] {
  if (list.length === 0) return known;
  return list.map((o) => {
    const was = known.find((k) => k.id === o.id);
    return {
      id: o.id,
      name: o.name,
      first: o.first,
      closed: o.closed === true,
      hidden: o.hidden === true,
      // A closed one has no pane, whatever was known before.
      paneId: o.closed ? null : (o.pane_id ?? was?.paneId ?? null),
      stoplight: o.stoplight,
      placed: was?.placed ?? [],
      show: was?.show,
      // Until its first view message: the daemon's default.
      ownChatsOnly: was?.ownChatsOnly ?? !o.first,
    };
  });
}

/**
 * Merge a view message into what is known: a pane the message does not
 * name keeps the one last known (the view starts it again).
 */
export function mergeView(known: OrchEntry[], next: OrchEntry[]): OrchEntry[] {
  return next.map((n) => {
    const was = known.find((k) => k.id === n.id);
    return n.paneId === null && was && !n.closed ? { ...n, paneId: was.paneId } : n;
  });
}

const STOPLIGHT_RANK: Record<Stoplight, number> = { gray: 0, green: 1, orange: 2, red: 3 };

/** The sidebar's one light for all orchestrators: the most urgent. */
export function combinedStoplight(entries: OrchEntry[]): Stoplight {
  return entries.reduce<Stoplight>(
    (worst, e) => (STOPLIGHT_RANK[e.stoplight] > STOPLIGHT_RANK[worst] ? e.stoplight : worst),
    "gray",
  );
}

/** The switcher's tabs: every open, visible orchestrator with a pane. */
export function pinnedOf(entries: OrchEntry[]): OrchPinned[] {
  return entries.flatMap((e) => (e.paneId && !e.closed && !e.hidden ? [{ id: e.id, paneId: e.paneId, title: e.name }] : []));
}
