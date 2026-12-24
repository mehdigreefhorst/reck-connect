// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { confirmRemoveTab, type RemovableChat } from "./confirm-remove";

const CHAT = { chatId: "station|web|s:a", title: "fix login", orchestratorId: "main", orchestratorName: "Orchestrator" };
const dialogs = () => document.querySelectorAll<HTMLElement>(".new-pane-dialog");
const btn = (a: string) => document.querySelector<HTMLButtonElement>(`.new-pane-dialog button[data-action="${a}"]`)!;
const press = (key: string) => window.dispatchEvent(new KeyboardEvent("keydown", { key }));

describe("confirmRemoveTab (#351)", () => {
  const setup = () => ({
    removable: vi.fn((_tabId: string): RemovableChat | null => CHAT),
    removeChat: vi.fn((_chat: RemovableChat) => {}),
  });
  let view = setup();
  beforeEach(() => {
    view = setup();
  });
  afterEach(() => document.body.replaceChildren());

  it("names the chat and the orchestrator, and says the chat keeps running", async () => {
    const p = confirmRemoveTab(view, "t");
    const text = dialogs()[0].textContent ?? "";
    expect(text).toContain("fix login");
    expect(text).toContain("Orchestrator");
    expect(text).toMatch(/not closed/);
    expect(text).toMatch(/keeps running/);
    expect(view.removeChat).not.toHaveBeenCalled();
    btn("cancel").click();
    await p;
  });

  it("removes the chat only on Yes", async () => {
    const p = confirmRemoveTab(view, "t");
    btn("confirm").click();
    await p;
    expect(view.removeChat).toHaveBeenCalledWith(CHAT);
  });

  it.each(["Enter", "Escape"])("keeps the chat on %s and gives the focus back", async (key) => {
    const terminal = document.body.appendChild(document.createElement("textarea"));
    terminal.focus();
    const p = confirmRemoveTab(view, "t");
    press(key);
    await p;
    expect(view.removeChat).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(terminal);
  });

  it("gives the focus back after Yes too: the × on another tab leaves you typing where you were", async () => {
    const terminal = document.body.appendChild(document.createElement("textarea"));
    terminal.focus();
    const p = confirmRemoveTab(view, "t");
    btn("confirm").click();
    await p;
    expect(view.removeChat).toHaveBeenCalledWith(CHAT);
    expect(document.activeElement).toBe(terminal);
  });

  it("does not stack a second pop-up, and asks again after the first is answered", async () => {
    const p = confirmRemoveTab(view, "t");
    await confirmRemoveTab(view, "t");
    expect(dialogs()).toHaveLength(1);
    btn("cancel").click();
    await p;
    const again = confirmRemoveTab(view, "t");
    expect(dialogs()).toHaveLength(1);
    btn("cancel").click();
    await again;
  });

  it("does not ask for a tab that can't be removed", async () => {
    view.removable.mockReturnValue(null);
    await confirmRemoveTab(view, "t");
    expect(dialogs()).toHaveLength(0);
  });
});
