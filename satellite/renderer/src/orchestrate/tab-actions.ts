// What the orchestrator tab bar does on a right-click, a choice in its
// menu, or an in-place rename: talk to the home daemon, then have the
// view read the list again. DOM-free apart from what it is handed.

import type { OrchestratorInfo, OrchestratorList } from "@proto/proto";
import type { ContextMenuItem } from "../ui/context-menu";
import type { NameAndNotes, NameAndNotesOpts } from "../ui/name-prompt-dialog";
import type { OrchestrateController } from "./controller";
import { ORCHESTRATOR_NAME_MAX_CHARS, ORCHESTRATOR_NOTES_MAX_CHARS, cleanOrchestratorName, sessionName } from "./names";
import { orchestratorBarMenu, orchestratorTabMenu, type OrchMenuHandlers } from "./tab-menu";
import { orchestratorOfTab } from "./tree";
import type { ChatFate, CloseRow } from "./close-chats";

export interface OrchTabActionsApi {
  createOrchestrator(name: string, notes?: string): Promise<OrchestratorInfo>;
  renameOrchestrator(id: string, name: string): Promise<OrchestratorList>;
  closeOrchestrator(id: string): Promise<OrchestratorList>;
  reopenOrchestrator(id: string): Promise<OrchestratorList>;
  hideOrchestrator(id: string): Promise<OrchestratorList>;
  showOrchestrator(id: string): Promise<OrchestratorList>;
}

export interface OrchTabActionsDeps {
  /** The home daemon. */
  api: () => OrchTabActionsApi;
  view: Pick<OrchestrateController, "entry" | "closedOrchestrators" | "hiddenOrchestrators" | "refreshList" | "chatsToSettle" | "applyChatFates">;
  /** Asks what happens to each of a closing orchestrator's chats; null: cancelled. */
  askChatFates: (orchestratorName: string, rows: CloseRow[]) => Promise<Map<string, ChatFate> | null>;
  /** Asks for a new orchestrator's name and its own notes. */
  promptNew: (opts: NameAndNotesOpts) => Promise<NameAndNotes | null>;
  /** Today, for the session name; the clock by default. */
  now?: () => Date;
  /** The orchestrator's settings pop-up; resolves once it is closed. */
  openSettings: (o: { id: string; name: string; first: boolean }) => Promise<void>;
  showMenu: (x: number, y: number, items: ContextMenuItem[]) => void;
  /** Show orchestrator `id` in a window of its own. */
  openInNewWindow?: (id: string) => void;
  /** Tell the user something went wrong. */
  report: (message: string) => void;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export class OrchTabActions {
  private readonly handlers: OrchMenuHandlers = {
    settings: (id) => void this.settings(id),
    newWindow: (id) => this.deps.openInNewWindow?.(id),
    create: () => void this.create(),
    close: (id) => void this.close(id),
    open: (id) => void this.open(id),
    hide: (id) => void this.hide(id),
    show: (id) => void this.show(id),
  };

  constructor(private readonly deps: OrchTabActionsDeps) {}

  /** Right-click on orchestrator tab `tabId`, or on the empty bar (null). */
  onContextMenu(tabId: string | null, x: number, y: number): void {
    if (tabId === null) {
      this.deps.showMenu(x, y, orchestratorBarMenu(this.deps.view.closedOrchestrators(), this.handlers, this.deps.view.hiddenOrchestrators()));
      return;
    }
    const id = orchestratorOfTab(tabId);
    const entry = id === null ? null : this.deps.view.entry(id);
    if (!entry) return;
    this.deps.showMenu(x, y, orchestratorTabMenu(entry, this.handlers));
  }

  /** The name of orchestrator tab `tabId` was edited in place. */
  async rename(tabId: string, raw: string): Promise<void> {
    const id = orchestratorOfTab(tabId);
    const name = cleanOrchestratorName(raw);
    if (id === null || name === null) return;
    await this.run("Not renamed", () => this.deps.api().renameOrchestrator(id, name));
  }

  async settings(id: string): Promise<void> {
    const e = this.deps.view.entry(id);
    if (!e) return;
    await this.deps.openSettings({ id: e.id, name: e.name, first: e.first });
    await this.refresh();
  }

  async create(): Promise<void> {
    const got = await this.deps.promptNew({
      title: "New orchestrator",
      hint: "It gets its own conversation and its own chats, and starts at once.",
      placeholder: "Name, for example Research",
      initial: sessionName(this.deps.now?.() ?? new Date()),
      confirmLabel: "Add",
      maxLength: ORCHESTRATOR_NAME_MAX_CHARS,
      notesLabel: "Its own notes (optional): what this session is for. CLAUDE.md stays shared.",
      notesMaxLength: ORCHESTRATOR_NOTES_MAX_CHARS,
    });
    if (got === null) return;
    await this.run("Not added", () => this.deps.api().createOrchestrator(got.name, got.notes));
  }

  /**
   * Close orchestrator `id`. When it has chats open or asleep, the user
   * first picks for each: close, sleep or leave open (#283). Cancelling
   * that closes nothing.
   */
  async close(id: string): Promise<void> {
    if (!(await this.settleChats(id))) return;
    await this.run("Not closed", () => this.deps.api().closeOrchestrator(id));
  }

  /** Hide orchestrator `id` (#283): the same question about its chats first. */
  async hide(id: string): Promise<void> {
    if (!(await this.settleChats(id))) return;
    await this.run("Not hidden", () => this.deps.api().hideOrchestrator(id));
  }

  async show(id: string): Promise<void> {
    await this.run("Not shown", () => this.deps.api().showOrchestrator(id));
  }

  /** Ask what happens to orchestrator `id`'s chats and do it; false: cancelled. */
  private async settleChats(id: string): Promise<boolean> {
    const rows = this.deps.view.chatsToSettle(id);
    if (rows.length === 0) return true;
    const fates = await this.deps.askChatFates(this.deps.view.entry(id)?.name ?? "this orchestrator", rows);
    if (fates === null) return false;
    const failed = await this.deps.view.applyChatFates(rows, fates);
    if (failed.length > 0) this.deps.report(`Some chats were left as they were: ${failed.join("; ")}`);
    return true;
  }

  async open(id: string): Promise<void> {
    await this.run("Not opened", () => this.deps.api().reopenOrchestrator(id));
  }

  /** Do `act`, report a failure, and read the list again either way. */
  private async run(what: string, act: () => Promise<unknown>): Promise<void> {
    try {
      await act();
    } catch (e) {
      this.deps.report(`${what}: ${message(e)}`);
    }
    await this.refresh();
  }

  private async refresh(): Promise<void> {
    try {
      await this.deps.view.refreshList();
    } catch (e) {
      console.warn("[orchestrate] could not read the orchestrator list", e);
    }
  }
}
