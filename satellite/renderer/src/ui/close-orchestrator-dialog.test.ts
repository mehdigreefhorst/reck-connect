// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import type { CloseRow } from "../orchestrate/close-chats";
import { askChatFates } from "./close-orchestrator-dialog";

const rows: CloseRow[] = [
  { chatId: "a", host: "station", projectId: "web", projectName: "Web", paneId: "p_a", title: "fix-escape", sleeping: false },
  { chatId: "b", host: "station", projectId: "web", projectName: "Web", paneId: "p_b", title: "old-work", sleeping: true },
];
const q = <T extends Element>(s: string) => document.querySelector<T>(s)!;
const chip = (chat: string, fate: string) => q<HTMLButtonElement>(`[data-chat="${chat}"] button[data-fate="${fate}"]`);
const btn = (a: string) => q<HTMLButtonElement>(`.close-orch button[data-action="${a}"]`);

describe("askChatFates", () => {
  afterEach(() => document.querySelectorAll(".new-pane-dialog").forEach((e) => e.remove()));

  it("lists each chat with close, sleep and leave open; leave open is the start", async () => {
    const p = askChatFates("Session 6 Dec", rows);
    expect(q(".close-orch").textContent).toContain("Session 6 Dec");
    expect(chip("a", "leave").getAttribute("aria-pressed")).toBe("true");
    expect(chip("b", "sleep").disabled).toBe(true); // asleep already
    chip("a", "close").click();
    expect(chip("a", "close").getAttribute("aria-pressed")).toBe("true");
    expect(chip("a", "leave").getAttribute("aria-pressed")).toBe("false");
    btn("confirm").click();
    const got = await p;
    expect(got && [...got]).toEqual([["a", "close"], ["b", "leave"]]);
  });

  it("close all, sleep all and leave all set every chat", async () => {
    const p = askChatFates("S", rows);
    btn("all-sleep").click();
    expect(chip("a", "sleep").getAttribute("aria-pressed")).toBe("true");
    expect(chip("b", "leave").getAttribute("aria-pressed")).toBe("true"); // cannot sleep again
    btn("all-close").click();
    expect(chip("b", "close").getAttribute("aria-pressed")).toBe("true");
    btn("all-leave").click();
    btn("confirm").click();
    const got = await p;
    expect(got && [...got.values()]).toEqual(["leave", "leave"]);
  });

  it("Cancel, Escape and Enter do not close the orchestrator", async () => {
    let p = askChatFates("S", rows);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
    expect(document.querySelector(".close-orch")).not.toBeNull();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    await expect(p).resolves.toBeNull();
    p = askChatFates("S", rows);
    btn("cancel").click();
    await expect(p).resolves.toBeNull();
  });
});
