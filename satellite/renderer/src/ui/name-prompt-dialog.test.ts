// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { promptForName } from "./name-prompt-dialog";

const input = () => document.querySelector<HTMLInputElement>(".name-prompt input")!;
const btn = (a: string) => document.querySelector<HTMLButtonElement>(`.name-prompt button[data-action="${a}"]`)!;

describe("promptForName", () => {
  afterEach(() => document.querySelectorAll(".new-pane-dialog").forEach((e) => e.remove()));

  it("resolves the trimmed name on Enter and on the confirm button", async () => {
    let p = promptForName({ title: "New orchestrator", confirmLabel: "Add", maxLength: 40 });
    expect(input().maxLength).toBe(40);
    input().value = "  Research ";
    input().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await expect(p).resolves.toBe("Research");
    expect(document.querySelector(".name-prompt")).toBeNull();

    p = promptForName({ title: "New orchestrator", confirmLabel: "Add" });
    input().value = "Ops";
    btn("confirm").click();
    await expect(p).resolves.toBe("Ops");
  });

  it("does not accept an empty name", async () => {
    const p = promptForName({ title: "New orchestrator", confirmLabel: "Add" });
    input().value = "   ";
    btn("confirm").click();
    expect(document.querySelector(".name-prompt")).not.toBeNull();
    expect(document.querySelector(".name-prompt-error")!.textContent).toMatch(/name/i);
    btn("cancel").click();
    await expect(p).resolves.toBeNull();
  });

  it("resolves null on Escape and on a click outside", async () => {
    let p = promptForName({ title: "x", confirmLabel: "Add" });
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    await expect(p).resolves.toBeNull();
    p = promptForName({ title: "x", confirmLabel: "Add" });
    document.querySelector<HTMLElement>(".new-pane-dialog")!.click();
    await expect(p).resolves.toBeNull();
  });
});
