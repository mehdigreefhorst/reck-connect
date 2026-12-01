// @vitest-environment jsdom
import { describe, expect, it, beforeEach } from "vitest";
import type { Project } from "@proto/proto";
import {
  describeExistingFolder,
  findRegisteredProject,
  promptImportExisting,
  remoteIdentity,
} from "./import-existing-folder";

const project = (over: Partial<Project>): Project =>
  ({ id: "x", name: "X", cwd: "/root/x", ...over }) as Project;

describe("remoteIdentity", () => {
  it("treats https, ssh and scp spellings of one repo as the same", () => {
    const id = remoteIdentity("https://github.com/Owner/Repo");
    expect(id).toBe("github.com/owner/repo");
    expect(remoteIdentity("https://github.com/owner/repo.git")).toBe(id);
    expect(remoteIdentity("git@github.com:owner/repo.git")).toBe(id);
    expect(remoteIdentity("ssh://git@github.com/owner/repo")).toBe(id);
    expect(remoteIdentity("https://***@github.com/owner/repo/")).toBe(id);
  });

  it("tells different repos apart", () => {
    expect(remoteIdentity("https://github.com/a/b")).not.toBe(
      remoteIdentity("https://gitlab.com/a/b"),
    );
  });

  it("returns null for something that is not a remote", () => {
    expect(remoteIdentity("")).toBeNull();
    expect(remoteIdentity("not a url")).toBeNull();
  });
});

describe("findRegisteredProject", () => {
  const projects = [
    project({ id: "demo", name: "Demo App", cwd: "/root/demo" }),
    project({ id: "other", name: "Renamed", cwd: "/root/agent-made/" }),
  ];

  it("matches on the project id", () => {
    expect(findRegisteredProject(projects, "demo", "/root/elsewhere")?.name).toBe("Demo App");
  });

  it("matches on the folder even when the id differs", () => {
    expect(findRegisteredProject(projects, "agent-made", "/root/agent-made")?.name).toBe(
      "Renamed",
    );
  });

  it("returns undefined when nothing is registered there", () => {
    expect(findRegisteredProject(projects, "fresh", "/root/fresh")).toBeUndefined();
  });
});

describe("describeExistingFolder", () => {
  const url = "https://github.com/a/demo";

  it("offers import by default when the origin matches the requested URL", () => {
    const d = describeExistingFolder(
      { ok: true, kind: "repo", origin: "git@github.com:a/demo.git" },
      url,
    );
    expect(d.canImport).toBe(true);
    expect(d.importIsDefault).toBe(true);
    expect(d.detail).toContain("matches");
  });

  it("allows but does not default to import when the origin differs", () => {
    const d = describeExistingFolder(
      { ok: true, kind: "repo", origin: "https://github.com/someone/else" },
      url,
    );
    expect(d.canImport).toBe(true);
    expect(d.importIsDefault).toBe(false);
    expect(d.detail).toContain("https://github.com/someone/else");
  });

  it("allows but does not default to import for a folder that is not a git repo", () => {
    const d = describeExistingFolder({ ok: true, kind: "plain", origin: null }, url);
    expect(d.canImport).toBe(true);
    expect(d.importIsDefault).toBe(false);
  });

  it("refuses to import something that is not a real directory", () => {
    const d = describeExistingFolder({ ok: true, kind: "not-a-directory", origin: null }, url);
    expect(d.canImport).toBe(false);
  });

  it("refuses to import blind when the folder could not be inspected", () => {
    const d = describeExistingFolder({ ok: false, error: "ssh timed out" }, url);
    expect(d.canImport).toBe(false);
    expect(d.importIsDefault).toBe(false);
    expect(d.detail).toContain("ssh timed out");
  });

  it("warns that the laptop folder is not copied when there is no URL", () => {
    const d = describeExistingFolder({ ok: true, kind: "plain", origin: null }, null);
    expect(d.importIsDefault).toBe(false);
    expect(d.detail).toContain("will not be copied");
  });
});

describe("promptImportExisting", () => {
  beforeEach(() => {
    document.body.innerHTML = "";
  });

  const open = (inspection: Parameters<typeof promptImportExisting>[0]["inspection"]) =>
    promptImportExisting({
      path: "/root/demo",
      inspection,
      wantedUrl: "https://github.com/a/demo",
    });
  const click = (sel: string) => (document.querySelector(sel) as HTMLElement).click();
  const match = { ok: true as const, kind: "repo" as const, origin: "https://github.com/a/demo" };

  it("shows the station path and resolves to import", async () => {
    const pending = open(match);
    expect(document.body.textContent).toContain("/root/demo");
    click("#ie-import");
    await expect(pending).resolves.toBe("import");
    expect(document.querySelector("#ie-import")).toBeNull();
  });

  it("resolves to rename", async () => {
    const pending = open(match);
    click("#ie-rename");
    await expect(pending).resolves.toBe("rename");
  });

  it("resolves to cancel on the button and on Escape", async () => {
    const a = open(match);
    click("#ie-cancel");
    await expect(a).resolves.toBe("cancel");

    const b = open(match);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    await expect(b).resolves.toBe("cancel");
  });

  it("imports on Enter only when import is the default", async () => {
    const a = open(match);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
    await expect(a).resolves.toBe("import");

    const b = open({ ok: true, kind: "plain", origin: null });
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
    await expect(b).resolves.toBe("rename");
  });

  it("Enter activates the focused button rather than the default", async () => {
    const pending = open(match);
    (document.querySelector("#ie-cancel") as HTMLElement).focus();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }));
    await expect(pending).resolves.toBe("cancel");
  });

  it("has no import button for something that is not a directory", async () => {
    const pending = open({ ok: true, kind: "not-a-directory", origin: null });
    expect(document.querySelector("#ie-import")).toBeNull();
    click("#ie-cancel");
    await pending;
  });

  it("renders the origin as text, never as markup", async () => {
    const pending = open({ ok: true, kind: "repo", origin: "<img src=x onerror=alert(1)>" });
    expect(document.querySelector("img")).toBeNull();
    click("#ie-cancel");
    await pending;
  });
});
