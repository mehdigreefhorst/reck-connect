// Which chats a project opens by itself, and the layout without the rest
// (#368).
//
// Every open tab costs a terminal, a socket and, when it sleeps, its
// transcript. A project keeps its tabs for weeks, so opening them all made a
// click on it slow. A sleeping chat that did nothing for a day is "older": it
// keeps its tab in the saved layout but is not drawn until the user opens it.

import type { Pane, SleepRecord } from "@proto/proto";
import type { LivePanesByHost } from "./reconcile";
import { allTabs, type LeafNode, type TreeNode } from "./split-tree";

const OLDER_AFTER_MS = 24 * 60 * 60 * 1000;

/**
 * When a sleeping chat last did something, in ms. After a daemon restart the
 * record has no idle time, so this can be too late, never too early.
 */
export function lastActive(sleep: SleepRecord): number {
  const idleSince = Date.parse(sleep.slept_at) - (sleep.idle_seconds ?? 0) * 1000;
  return sleep.woke_at ? Math.max(idleSince, Date.parse(sleep.woke_at)) : idleSince;
}

/**
 * A Claude chat that sleeps and was last active over a day ago. One without a
 * sleep record fell asleep before the daemon kept them, so it is older too. A
 * date that does not parse compares false: shown rather than hidden.
 */
export function isOlderChat(pane: Pane, now = Date.now()): boolean {
  if (pane.kind !== "claude" || pane.state !== "hibernated") return false;
  return !pane.last_sleep || now - lastActive(pane.last_sleep) > OLDER_AFTER_MS;
}

/** Ids of the tabs in `tree` whose chat is older. */
export function olderTabIds(tree: TreeNode | null, panes: LivePanesByHost, now = Date.now()): Set<string> {
  const older = new Set(
    Object.entries(panes).flatMap(([host, list]) =>
      (list ?? []).filter((p) => isOlderChat(p, now)).map((p) => `${host}|${p.id}`),
    ),
  );
  return new Set(
    allTabs(tree)
      .filter((t) => !t.ended && older.has(`${t.host}|${t.paneId}`))
      .map((t) => t.id),
  );
}

function settleLeaf(leaf: LeafNode, hidden: ReadonlySet<string>): LeafNode {
  if (!hidden.has(leaf.activeTabId)) return leaf;
  const shown = leaf.tabs.filter((t) => !hidden.has(t.id));
  return shown.length === 0 ? leaf : { ...leaf, activeTabId: shown[shown.length - 1].id };
}

/** `tree` with no box showing a hidden tab while it has another to show. */
export function settleActiveTabs(tree: TreeNode, hidden: ReadonlySet<string>): TreeNode {
  if (tree.kind === "leaf") return settleLeaf(tree, hidden);
  const a = settleActiveTabs(tree.a, hidden);
  const b = settleActiveTabs(tree.b, hidden);
  return a === tree.a && b === tree.b ? tree : { ...tree, a, b };
}

/**
 * `tree` without the hidden tabs: what is drawn. A box left empty collapses,
 * so its neighbour gets the room. Never save this one or edit it: the hidden
 * tabs would be lost.
 */
export function hideTabs(tree: TreeNode | null, hidden: ReadonlySet<string>): TreeNode | null {
  if (!tree) return null;
  if (tree.kind === "leaf") {
    const tabs = tree.tabs.filter((t) => !hidden.has(t.id));
    if (tabs.length === tree.tabs.length) return tree;
    return tabs.length === 0 ? null : { ...settleLeaf(tree, hidden), tabs };
  }
  const a = hideTabs(tree.a, hidden);
  const b = hideTabs(tree.b, hidden);
  if (!a || !b) return a ?? b;
  return a === tree.a && b === tree.b ? tree : { ...tree, a, b };
}
