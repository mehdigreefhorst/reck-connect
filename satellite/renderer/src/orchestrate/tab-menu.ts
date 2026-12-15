// The right-click menus of the orchestrator tab bar, as items for the
// shared context menu. Pure: the caller says what each choice does.

import type { ContextMenuItem } from "../ui/context-menu";

export interface OrchMenuHandlers {
  /** Open the orchestrator's settings pop-up. */
  settings: (id: string) => void;
  /** Show the orchestrator in a window of its own. */
  newWindow: (id: string) => void;
  /** Ask for a name and add an orchestrator. */
  create: () => void;
  /** Stop the orchestrator and hide its tab; it is kept. */
  close: (id: string) => void;
  /** Start a closed orchestrator again. */
  open: (id: string) => void;
  /** Hide its tab; it keeps running (#283). */
  hide: (id: string) => void;
  /** Give a hidden orchestrator its tab back. */
  show: (id: string) => void;
}

/** Right-click on an orchestrator's tab. The first cannot be closed. */
export function orchestratorTabMenu(o: { id: string; first: boolean }, h: OrchMenuHandlers): ContextMenuItem[] {
  return [
    { id: "settings", label: "Settings…", onSelect: () => h.settings(o.id) },
    { id: "new-window", label: "Open in new window", onSelect: () => h.newWindow(o.id) },
    { id: "new", label: "New orchestrator…", onSelect: () => h.create() },
    { id: "hide", label: "Hide orchestrator", title: "Hides its tab; it keeps running and its notices go to the visible ones", onSelect: () => h.hide(o.id) },
    {
      id: "close",
      label: "Close orchestrator",
      disabled: o.first,
      title: o.first ? "The first orchestrator is always open" : "Stops it and hides its tab; it keeps its conversation",
      onSelect: () => h.close(o.id),
    },
  ];
}

/** Right-click on the empty part of the bar: add one, show a hidden one, or open a closed one. */
export function orchestratorBarMenu(
  closed: { id: string; name: string }[],
  h: OrchMenuHandlers,
  hidden: { id: string; name: string }[] = [],
): ContextMenuItem[] {
  const items: ContextMenuItem[] = [{ id: "new", label: "New orchestrator…", onSelect: () => h.create() }];
  if (hidden.length > 0) {
    items.push({ separator: true });
    for (const o of hidden) items.push({ id: `show:${o.id}`, label: `Show ${o.name}`, onSelect: () => h.show(o.id) });
  }
  if (closed.length === 0) return items;
  items.push({ separator: true });
  for (const o of closed) {
    items.push({ id: `open:${o.id}`, label: `Open ${o.name}`, onSelect: () => h.open(o.id) });
  }
  return items;
}
