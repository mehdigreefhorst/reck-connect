// What the orchestrator tab bar does on a right-click, a choice in its
// menu, or an in-place rename: talk to the home daemon, then have the
// view read the list again. DOM-free apart from what it is handed.

import type { OrchestratorInfo, OrchestratorList } from "@proto/proto";
import type { ContextMenuItem } from "../ui/context-menu";
import type { NamePromptOpts } from "../ui/name-prompt-dialog";
import type { OrchestrateController } from "./controller";
import { ORCHESTRATOR_NAME_MAX_CHARS, cleanOrchestratorName } from "./names";
import { orchestratorBarMenu, orchestratorTabMenu, type OrchMenuHandlers } from "./tab-menu";
import { orchestratorOfTab } from "./tree";

export interface OrchTabActionsApi {
  createOrchestrator(name: string): Promise<OrchestratorInfo>;
  renameOrchestrator(id: string, name: string): Promise<OrchestratorList>;
  closeOrchestrator(id: string): Promise<OrchestratorList>;
  reopenOrchestrator(id: string): Promise<OrchestratorList>;
}

export interface OrchTabActionsDeps {
  /** The home daemon. */
  api: () => OrchTabActionsApi;
  view: Pick<OrchestrateController, "entry" | "closedOrchestrators" | "refreshList">;
  promptName: (opts: NamePromptOpts) => Promise<string | null>;
  /** The orchestrator's settings pop-up; resolves once it is closed. */
  openSettings: (o: { id: string; name: string; first: boolean }) => Promise<void>;
  showMenu: (x: number, y: number, items: ContextMenuItem[]) => void;
  /** Tell the user something went wrong. */
  report: (message: string) => void;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export class OrchTabActions {
  private readonly handlers: OrchMenuHandlers = {
    settings: (id) => void this.settings(id),
    create: () => void this.create(),
    close: (id) => void this.close(id),
    open: (id) => void this.open(id),
  };

  constructor(private readonly deps: OrchTabActionsDeps) {}

  /** Right-click on orchestrator tab `tabId`, or on the empty bar (null). */
  onContextMenu(tabId: string | null, x: number, y: number): void {
    if (tabId === null) {
      this.deps.showMenu(x, y, orchestratorBarMenu(this.deps.view.closedOrchestrators(), this.handlers));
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
    const name = await this.deps.promptName({
      title: "New orchestrator",
      hint: "It gets its own conversation and its own chats, and starts at once.",
      placeholder: "Name, for example Research",
      confirmLabel: "Add",
      maxLength: ORCHESTRATOR_NAME_MAX_CHARS,
    });
    if (name === null) return;
    await this.run("Not added", () => this.deps.api().createOrchestrator(name));
  }

  async close(id: string): Promise<void> {
    await this.run("Not closed", () => this.deps.api().closeOrchestrator(id));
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
