// The Orchestrate view as a layout tree, so the normal pane layout
// renders it: the orchestrator pinned on the left, the chats beside it.

import type { HostRef } from "../host";
import type { LeafNode, Tab, TreeNode } from "../layout/split-tree";
import type { OrchTab } from "./view-model";

/** "split": orchestrator left, chats right. "single": one tab strip. */
export type OrchFormat = "split" | "single";

export const ORCH_LEAF_LEFT = "l_orch";
export const ORCH_LEAF_RIGHT = "l_orch_chats";
export const ORCH_SPLIT = "s_orch";
export const ORCH_TAB_TITLE = "Orchestrator";
export const ORCH_DEFAULT_RATIO = 0.42;

/** The first orchestrator's id, as the daemon names it. */
export const FIRST_ORCHESTRATOR_ID = "main";

/** The first orchestrator's own tab. */
export const ORCH_TAB_ID = "o_orchestrator";

const ORCH_TAB_PREFIX = "o_orchestrator:";

/** The pinned tab of orchestrator `id`; the first keeps the tab id it always had. */
export function orchestratorTabId(id: string): string {
  return id === FIRST_ORCHESTRATOR_ID ? ORCH_TAB_ID : ORCH_TAB_PREFIX + id;
}

/** The orchestrator a pinned tab belongs to, or null for any other tab. */
export function orchestratorOfTab(tabId: string): string | null {
  if (tabId === ORCH_TAB_ID) return FIRST_ORCHESTRATOR_ID;
  return tabId.startsWith(ORCH_TAB_PREFIX) ? tabId.slice(ORCH_TAB_PREFIX.length) : null;
}

/** An orchestrator with a running pane, as its pinned tab shows it. */
export interface OrchPinned {
  id: string;
  paneId: string;
  title: string;
}

/**
 * A chat's tab id. It follows the chat, not the pane: a chat that is
 * resumed gets a new pane but keeps its tab, focus and active state.
 */
export function orchTabId(chatId: string): string {
  return `o_${chatId}`;
}

export interface OrchTreeInput {
  /** Every orchestrator with a pane, the first one first: the switcher. */
  orchestrators: OrchPinned[];
  /** The orchestrator whose chats are shown. */
  selected: string;
  /** The host the orchestrator runs on. */
  home: HostRef;
  tabs: OrchTab[];
  format: OrchFormat;
  /** The tree currently shown, for the active tab and split position. */
  previous: TreeNode | null;
  /** Split position when there is no previous split to take it from. */
  ratio: number;
}

function chatTab(t: OrchTab): Tab {
  return {
    id: orchTabId(t.chatId),
    paneId: t.paneId,
    title: t.title,
    kind: t.kind,
    host: t.host,
    sessionId: t.sessionId,
    projectId: t.projectId,
    projectTag: t.projectTag,
    tooltip: `${t.projectName} / ${t.title}`,
  };
}

/** The leaf whose active tab is "the chat the user is looking at". */
function chatsLeaf(previous: TreeNode | null): LeafNode | null {
  if (!previous) return null;
  if (previous.kind === "leaf") return previous;
  return previous.b.kind === "leaf" ? previous.b : null;
}

function pick(tabs: Tab[], wanted: string | undefined, fallback: string): string {
  return wanted && tabs.some((t) => t.id === wanted) ? wanted : fallback;
}

/**
 * The view as a tree. Each orchestrator has a pinned tab; together they
 * are the switcher. The selected one's tab is active beside its chats.
 */
export function buildOrchTree(input: OrchTreeInput): TreeNode {
  const pinned: Tab[] = input.orchestrators.map((o) => ({
    id: orchestratorTabId(o.id),
    paneId: o.paneId,
    title: o.title || ORCH_TAB_TITLE,
    kind: "claude",
    host: input.home,
    pinned: true,
  }));
  const orch = pinned.find((t) => t.id === orchestratorTabId(input.selected)) ?? pinned[0];
  const chats = input.tabs.map(chatTab);
  const wanted = chatsLeaf(input.previous)?.activeTabId;

  if (input.format === "single" || chats.length === 0) {
    const tabs = [...pinned, ...chats];
    // Another orchestrator's tab left active would show the wrong one.
    const active = wanted && orchestratorOfTab(wanted) !== null ? orch.id : wanted;
    return { kind: "leaf", id: ORCH_LEAF_LEFT, tabs, activeTabId: pick(tabs, active, orch.id) };
  }
  return {
    kind: "split",
    id: ORCH_SPLIT,
    dir: "vertical",
    ratio: input.previous?.kind === "split" ? input.previous.ratio : input.ratio,
    a: { kind: "leaf", id: ORCH_LEAF_LEFT, tabs: pinned, activeTabId: orch.id },
    b: { kind: "leaf", id: ORCH_LEAF_RIGHT, tabs: chats, activeTabId: pick(chats, wanted, chats[0].id) },
  };
}
