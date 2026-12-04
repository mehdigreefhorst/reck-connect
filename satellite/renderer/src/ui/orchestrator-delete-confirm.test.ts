// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { confirmDeleteOrchestrator } from "./orchestrator-delete-confirm";

const dialog = () => document.querySelector<HTMLElement>(".new-pane-dialog");
const btn = (a: string) => document.querySelector<HTMLButtonElement>(`.new-pane-dialog button[data-action="${a}"]`)!;

describe("confirmDeleteOrchestrator", () => {
  afterEach(() => document.querySelectorAll(".new-pane-dialog").forEach((e) => e.remove()));

  it("names the orchestrator and says what is lost and what is kept", () => {
    void confirmDeleteOrchestrator("Research");
    const text = dialog()!.textContent ?? "";
    expect(text).toContain("Research");
    expect(text).toMatch(/conversation/);
    expect(text).toMatch(/view/);
    expect(text).toMatch(/permissions/);
    expect(text).toMatch(/chats it started are kept/);
    expect(btn("confirm").textContent).toBe("Delete");
    btn("cancel").click();
  });

  it("is not confirmed by Enter: the cancel button has focus and Enter cancels", async () => {
    const p = confirmDeleteOrchestrator("Research");
    expect(document.activeElement).toBe(btn("cancel"));
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
    await expect(p).resolves.toBe(false);
  });

  it("is cancelled by Escape and confirmed only by the Delete button", async () => {
    let p = confirmDeleteOrchestrator("Research");
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    await expect(p).resolves.toBe(false);
    p = confirmDeleteOrchestrator("Research");
    btn("confirm").click();
    await expect(p).resolves.toBe(true);
  });
});
