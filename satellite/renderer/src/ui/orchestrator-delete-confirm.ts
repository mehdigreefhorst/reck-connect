// The "are you sure" before an orchestrator is deleted. Deleting is meant
// to be hard: the confirm button is not the default, so Enter and Escape
// both cancel, and only a click on "Delete" deletes.

import { confirmDialog } from "./new-pane-dialog";

export function confirmDeleteOrchestrator(name: string): Promise<boolean> {
  return confirmDialog(document.body, {
    title: `Delete the orchestrator "${name}"?`,
    body:
      "Its conversation, its view and its permissions are lost. The chats it started are kept. " +
      "To only stop it for now, use Close orchestrator instead.",
    confirmLabel: "Delete",
    cancelLabel: "Keep",
    defaultCancel: true,
  });
}
