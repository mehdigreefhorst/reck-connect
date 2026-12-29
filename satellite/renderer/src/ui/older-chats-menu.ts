// The older chats a project did not open (#368): a small button in the tab
// bar that lists them, and the same list in the pane area when there is
// nothing else to show.

import { lastActive } from "../layout/older-chats";
import type { PaneSleepInfo } from "../layout/pane-sleep";
import type { Tab } from "../layout/split-tree";
import { showContextMenu } from "./context-menu";
import { ago } from "./inbox/inbox-format";

export interface OlderChatsDeps {
  tabs: Tab[];
  sleepOf(paneId: string): PaneSleepInfo | undefined;
  onOpen(tabId: string): void;
}

interface Row {
  tabId: string;
  label: string;
}

/** Newest first; those with no known time last. */
function rows({ tabs, sleepOf }: OlderChatsDeps): Row[] {
  return tabs
    .map((t) => {
      const sleep = sleepOf(t.paneId)?.lastSleep;
      return { tab: t, at: sleep ? lastActive(sleep) : 0 };
    })
    .sort((x, y) => y.at - x.at)
    .map(({ tab, at }) => ({
      tabId: tab.id,
      label: at > 0 ? `${tab.title} · ${ago(new Date(at).toISOString())}` : tab.title,
    }));
}

export function olderChatsButton(deps: OlderChatsDeps): HTMLElement {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "tab-older";
  btn.textContent = `${deps.tabs.length} older ▾`;
  btn.title = "Chats that did nothing in the last 24 hours. Click to open one.";
  btn.setAttribute("aria-haspopup", "menu");
  btn.addEventListener("mousedown", (e) => e.stopPropagation());
  btn.addEventListener("click", () => {
    const { left, bottom } = btn.getBoundingClientRect();
    showContextMenu(
      left,
      bottom,
      rows(deps).map(({ tabId, label }) => ({ id: tabId, label, onSelect: () => deps.onOpen(tabId) })),
    );
  });
  return btn;
}

export function olderChatsList(deps: OlderChatsDeps): HTMLElement {
  const list = document.createElement("div");
  list.className = "older-chats";
  for (const { tabId, label } of rows(deps)) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.textContent = label;
    btn.addEventListener("click", () => deps.onOpen(tabId));
    list.appendChild(btn);
  }
  return list;
}
