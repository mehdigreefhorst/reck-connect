// The "are you sure" before a chat is taken out of an orchestrator's view
// (#351), for the × on its tab and for ⌘W / Ctrl+W. The chat itself keeps
// running, and the pop-up says so.

import { confirmDialog } from "../ui/new-pane-dialog";

/** A chat in an orchestrator's view. */
export interface RemovableChat {
  chatId: string;
  title: string;
  orchestratorId: string;
  orchestratorName: string;
}

interface RemoveView {
  removable(tabId: string): RemovableChat | null;
  removeChat(chat: RemovableChat): void;
}

let asking = false;

/**
 * Ask, then take the tab's chat out of the view. Enter counts as No, so one
 * meant for the terminal changes nothing. While the pop-up is open a second
 * call (the shortcut pressed again) does nothing.
 */
export async function confirmRemoveTab(view: RemoveView, tabId: string): Promise<void> {
  if (asking) return;
  const chat = view.removable(tabId);
  if (!chat) return;
  const before = document.activeElement;
  asking = true;
  try {
    const yes = await confirmDialog(document.body, {
      title: `Remove "${chat.title}" from ${chat.orchestratorName}?`,
      body: "The chat is not closed. It keeps running under its project and only leaves this orchestrator's view.",
      confirmLabel: "Yes, remove",
      cancelLabel: "No, keep",
      defaultCancel: true,
    });
    if (yes) view.removeChat(chat);
    // Skipped when the removed tab held the focus: its terminal is gone.
    if (before instanceof HTMLElement && before.isConnected) before.focus();
  } finally {
    asking = false;
  }
}
