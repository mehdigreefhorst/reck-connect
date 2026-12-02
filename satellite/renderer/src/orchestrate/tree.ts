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

/** Stable across rebuilds, so focus and the active tab survive them. */
export function orchTabId(host: HostRef, paneId: string): string {
  return `o_${host}_${paneId}`;
}

export interface OrchTreeInput {
  orchestratorPaneId: string;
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
    id: orchTabId(t.host, t.paneId),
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

export function buildOrchTree(input: OrchTreeInput): TreeNode {
  const orch: Tab = {
    id: orchTabId(input.home, input.orchestratorPaneId),
    paneId: input.orchestratorPaneId,
    title: ORCH_TAB_TITLE,
    kind: "claude",
    host: input.home,
    pinned: true,
  };
  const chats = input.tabs.map(chatTab);
  const wanted = chatsLeaf(input.previous)?.activeTabId;

  if (input.format === "single" || chats.length === 0) {
    const tabs = [orch, ...chats];
    return { kind: "leaf", id: ORCH_LEAF_LEFT, tabs, activeTabId: pick(tabs, wanted, orch.id) };
  }
  return {
    kind: "split",
    id: ORCH_SPLIT,
    dir: "vertical",
    ratio: input.previous?.kind === "split" ? input.previous.ratio : input.ratio,
    a: { kind: "leaf", id: ORCH_LEAF_LEFT, tabs: [orch], activeTabId: orch.id },
    b: { kind: "leaf", id: ORCH_LEAF_RIGHT, tabs: chats, activeTabId: pick(chats, wanted, chats[0].id) },
  };
}
