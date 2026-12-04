import { describe, expect, it } from "vitest";
import type { ChatStartSettings } from "@proto/proto";
import { mountChatStartGroup } from "./orchestrator-chat-start-settings";

const projects = [
  { id: "web", name: "Website" },
  { id: "api", name: "API" },
];
const cfg = (): ChatStartSettings => ({
  default: { model: "opus", remote_control: "on" },
  projects: { web: { effort: "high" } },
});

function mount() {
  const root = document.createElement("div");
  const group = mountChatStartGroup(root);
  return { root, group };
}

describe("chat start group", () => {
  it("is hidden and reads nothing when the daemon has no start configuration", () => {
    const { root, group } = mount();
    group.show(undefined, projects);
    expect(root.querySelector("fieldset")?.hidden).toBe(true);
    expect(group.read()).toBeUndefined();
    expect(group.isDirty()).toBe(false);
  });

  it("shows the default and each project's row, and reads them back unchanged", () => {
    const { root, group } = mount();
    group.show(cfg(), projects);
    const rows = root.querySelectorAll("[data-start-row]");
    expect([...rows].map((r) => r.querySelector(".chat-start-name")?.textContent)).toEqual(["Every project", "Website"]);
    expect(group.read()).toEqual(cfg());
    expect(group.isDirty()).toBe(false);
  });

  it("edits, adds and removes project rows", () => {
    const { root, group } = mount();
    group.show(cfg(), projects);
    const model = root.querySelector<HTMLInputElement>('[data-start-row="*"] input')!;
    model.value = " sonnet ";
    const add = root.querySelector<HTMLSelectElement>(".chat-start-add")!;
    expect([...add.options].map((o) => o.value)).toEqual(["", "api"]);
    add.value = "api";
    add.dispatchEvent(new Event("change"));
    root.querySelector<HTMLSelectElement>('[data-start-row="api"] select[data-field="remote_control"]')!.value = "off";
    root.querySelector<HTMLButtonElement>('[data-start-row="web"] button')!.click();
    expect(group.read()).toEqual({ default: { model: "sonnet", remote_control: "on" }, projects: { api: { remote_control: "off" } } });
    expect(group.isDirty()).toBe(true);
  });

  it("refuses a model name with spaces", () => {
    const { root, group } = mount();
    group.show(cfg(), projects);
    root.querySelector<HTMLInputElement>('[data-start-row="*"] input')!.value = "opus 4";
    expect(group.read()).toMatch(/model/i);
  });

  it("shows a project it does not know by its id", () => {
    const { root, group } = mount();
    group.show({ default: {}, projects: { gone: { model: "haiku" } } }, projects);
    expect(root.querySelector('[data-start-row="gone"] .chat-start-name')?.textContent).toBe("gone");
  });
});
