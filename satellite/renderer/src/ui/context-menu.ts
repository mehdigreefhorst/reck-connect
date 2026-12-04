// The app's one right-click menu: a small list of actions at the pointer.
// The rail, the orchestrator tab bar and anything else with a context
// menu use this (see reuse-shared-components). One menu at a time; it
// closes on Escape, a click outside, or a choice, and keeps inside the
// window.

export interface ContextMenuAction {
  /** Names the item; also its `data-action`. */
  id: string;
  label: string;
  onSelect: () => void;
  /** Destructive: shown in the warning colour. */
  danger?: boolean;
  /** Shown greyed and cannot be chosen. */
  disabled?: boolean;
  /** Shown as the button's tooltip, e.g. why it is disabled. */
  title?: string;
}

export interface ContextMenuSeparator {
  separator: true;
}

export type ContextMenuItem = ContextMenuAction | ContextMenuSeparator;

/** The class every context menu carries (focus gates look for it). */
export const CONTEXT_MENU_CLASS = "context-menu";

/** Space kept between the menu and the window's edge. */
const EDGE_PX = 4;

let closeOpen: (() => void) | null = null;

/** Close the open context menu, if there is one. */
export function closeContextMenu(): void {
  closeOpen?.();
}

function isSeparator(item: ContextMenuItem): item is ContextMenuSeparator {
  return (item as ContextMenuSeparator).separator === true;
}

function itemElement(item: ContextMenuItem): HTMLElement {
  if (isSeparator(item)) {
    const sep = document.createElement("div");
    sep.className = "context-menu-separator";
    sep.setAttribute("role", "separator");
    return sep;
  }
  const btn = document.createElement("button");
  btn.type = "button";
  btn.dataset.action = item.id;
  btn.setAttribute("role", "menuitem");
  btn.textContent = item.label;
  if (item.danger) btn.classList.add("danger");
  if (item.disabled) btn.disabled = true;
  if (item.title) btn.title = item.title;
  return btn;
}

/** Move the menu back inside the window when it would stick out. */
function keepInViewport(menu: HTMLElement, x: number, y: number): void {
  const { width, height } = menu.getBoundingClientRect();
  const maxX = window.innerWidth - width - EDGE_PX;
  const maxY = window.innerHeight - height - EDGE_PX;
  menu.style.left = `${Math.max(EDGE_PX, Math.min(x, maxX))}px`;
  menu.style.top = `${Math.max(EDGE_PX, Math.min(y, maxY))}px`;
}

/**
 * Show a context menu at (x, y) in window coordinates. Replaces any menu
 * already open. Returns a function that closes it.
 */
export function showContextMenu(x: number, y: number, items: ContextMenuItem[]): () => void {
  closeContextMenu();
  const menu = document.createElement("div");
  menu.className = CONTEXT_MENU_CLASS;
  menu.setAttribute("role", "menu");
  menu.style.left = `${x}px`;
  menu.style.top = `${y}px`;
  const actions = new Map<string, ContextMenuAction>();
  for (const item of items) {
    if (!isSeparator(item)) actions.set(item.id, item);
    menu.appendChild(itemElement(item));
  }

  let armed: ReturnType<typeof setTimeout> | null = null;
  const close = (): void => {
    if (armed !== null) clearTimeout(armed);
    menu.remove();
    window.removeEventListener("click", onAnyClick, true);
    window.removeEventListener("keydown", onKey, true);
    if (closeOpen === close) closeOpen = null;
  };
  const onAnyClick = (e: MouseEvent): void => {
    if (!menu.contains(e.target as Node)) close();
  };
  const onKey = (e: KeyboardEvent): void => {
    if (e.key !== "Escape") return;
    // Taken off the page by something else: tidy up, and let Escape
    // reach whatever is underneath.
    if (!menu.isConnected) {
      close();
      return;
    }
    // It closes the menu, so the pane or dialog below must not act on it too.
    e.stopPropagation();
    close();
  };
  // Any click in the menu closes it, as the rail's menu always did
  // (padding and separators too); a disabled item does nothing.
  menu.addEventListener("click", (e) => {
    const btn = (e.target as HTMLElement).closest<HTMLButtonElement>("button[data-action]");
    const action = btn ? actions.get(btn.dataset.action ?? "") : undefined;
    if (action?.disabled) return;
    close();
    action?.onSelect();
  });
  // A right-click inside the menu must not open the browser's own.
  menu.addEventListener("contextmenu", (e) => e.preventDefault());

  document.body.appendChild(menu);
  keepInViewport(menu, x, y);
  closeOpen = close;
  // Armed on the next tick, so the click that opened it does not close it.
  armed = setTimeout(() => {
    armed = null;
    window.addEventListener("click", onAnyClick, true);
    window.addEventListener("keydown", onKey, true);
  }, 0);
  return close;
}
