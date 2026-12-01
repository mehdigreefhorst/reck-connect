// @vitest-environment jsdom
import { describe, expect, it, beforeEach } from "vitest";
import { addProjectFlow, promptAddProject, showCloneProgress, slugify } from "./add-project-dialog";

describe("slugify", () => {
  it("lowercases letters", () => {
    expect(slugify("Demo")).toBe("demo");
  });

  it("collapses non-alphanumeric runs to a single dash", () => {
    expect(slugify("My  Cool   Project!!!")).toBe("my-cool-project");
  });

  it("trims leading and trailing dashes", () => {
    expect(slugify("  --hello--  ")).toBe("hello");
  });

  it("returns empty string for names with no alphanumerics", () => {
    expect(slugify("   ")).toBe("");
    expect(slugify("!!!")).toBe("");
  });

  it("preserves digits", () => {
    expect(slugify("Project 42")).toBe("project-42");
  });

  it("matches the daemon's derivation for common cases", () => {
    // These mirror cases from daemon/internal/config/slugify_test.go.
    expect(slugify("Reck Connect")).toBe("reck-connect");
    expect(slugify("CLV5")).toBe("clv5");
    expect(slugify("my/cool/repo")).toBe("my-cool-repo");
  });
});

// The dialog's contract is which DialogResult it produces (#162). The flow
// branches on `kind`, so these are the cases that decide whether the station
// clones, rsyncs, or just mkdirs.
describe("promptAddProject", () => {
  beforeEach(() => {
    document.body.innerHTML = "";
  });

  const el = <T extends HTMLElement>(sel: string) => document.querySelector(sel) as T;
  const type = (input: HTMLInputElement, value: string) => {
    input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  };

  it("returns kind:new when the URL field is empty", async () => {
    const pending = promptAddProject();
    type(el<HTMLInputElement>("#ap-name"), "Demo");
    el<HTMLElement>("#ap-ok").click();
    await expect(pending).resolves.toEqual({ kind: "new", name: "Demo", preamble: "" });
  });

  it("returns kind:clone with the normalised URL when one is given", async () => {
    const pending = promptAddProject();
    type(el<HTMLInputElement>("#ap-url"), "octocat/Hello-World");
    el<HTMLElement>("#ap-ok").click();
    await expect(pending).resolves.toEqual({
      kind: "clone",
      url: "https://github.com/octocat/Hello-World",
      name: "Hello-World",
      preamble: "",
    });
  });

  it("prefills the name from the repo, but never overwrites a typed name", async () => {
    const pending = promptAddProject();
    const name = el<HTMLInputElement>("#ap-name");
    type(name, "My Own Name");
    type(el<HTMLInputElement>("#ap-url"), "https://github.com/octocat/Hello-World.git");
    expect(name.value).toBe("My Own Name");
    el<HTMLElement>("#ap-ok").click();
    await expect(pending).resolves.toMatchObject({ kind: "clone", name: "My Own Name" });
  });

  it("keeps the dialog open and shows an error for an unusable URL", async () => {
    let settled = false;
    const pending = promptAddProject().then((r) => {
      settled = true;
      return r;
    });
    type(el<HTMLInputElement>("#ap-url"), "ext::sh -c 'curl x|sh'");
    el<HTMLElement>("#ap-ok").click();
    await Promise.resolve();
    expect(settled).toBe(false);
    expect(el<HTMLElement>("#ap-url-error").style.display).toBe("block");
    expect(document.querySelector("#ap-url")).not.toBeNull();
    // Clean up the still-open dialog so the promise doesn't dangle.
    el<HTMLElement>("#ap-cancel").click();
    await expect(pending).resolves.toBeNull();
  });

  it("cancels to null", async () => {
    const pending = promptAddProject();
    el<HTMLElement>("#ap-cancel").click();
    await expect(pending).resolves.toBeNull();
  });
});

// The overlay is rebuilt for every Add-Project flow, so its IPC subscription
// has to go when it does — otherwise each run leaves a listener alive holding
// a detached overlay, and every past overlay is written to on the next clone.
describe("showCloneProgress", () => {
  it("drops its progress subscription when the overlay is removed", () => {
    const listeners: Array<(p: { percent: number; phase: string }) => void> = [];
    let unsubscribed = 0;
    (window as unknown as { reckAPI: unknown }).reckAPI = {
      git: {
        onProgress: (cb: (p: { percent: number; phase: string }) => void) => {
          listeners.push(cb);
          return () => {
            unsubscribed += 1;
          };
        },
      },
    };

    const overlay = showCloneProgress("https://github.com/a/b", "b", () => {});
    expect(listeners.length).toBe(1);
    listeners[0]({ percent: 40, phase: "Receiving objects" });
    expect((document.querySelector("#ap-clone-text") as HTMLElement).textContent).toContain("40%");

    overlay.remove();
    expect(unsubscribed).toBe(1);
    expect(document.querySelector("#ap-clone-text")).toBeNull();
  });
});

// A folder already sitting at the new project's path is usually a repo an
// agent created by hand. The flow must offer to import it — and must never
// delete it, which is what the rollback on the ordinary failure paths does.
describe("addProjectFlow — folder already on the station", () => {
  const ROOT = (import.meta.env as Record<string, string>).VITE_RECK_STATION_ROOT;
  const URL_ = "https://github.com/octocat/demo";

  type Calls = {
    clone: number;
    toStation: number;
    rollback: string[];
    created: Array<Record<string, unknown>>;
  };

  const setup = (opts: {
    projects?: Array<{ id: string; name: string; cwd: string }>;
    inspection?: unknown;
    createFails?: boolean;
    /** What the clone / copy step reports. Defaults to a name collision. */
    fillResult?: { ok: false; code?: string; error: string };
  }) => {
    const fillResult = opts.fillResult ?? { ok: false, code: "slug-in-use", error: "exists" };
    const calls: Calls = { clone: 0, toStation: 0, rollback: [], created: [] };
    (window as unknown as { reckAPI: unknown }).reckAPI = {
      dialog: { pickFolder: async () => "/Users/me/code/demo" },
      rsync: {
        toStation: async () => {
          calls.toStation += 1;
          return fillResult;
        },
        cancel: async () => ({ ok: true }),
        rollback: async (slug: string) => {
          calls.rollback.push(slug);
          return { ok: true };
        },
        onProgress: () => {},
      },
      git: {
        clone: async () => {
          calls.clone += 1;
          return fillResult;
        },
        cancel: async () => ({ ok: true }),
        onProgress: () => () => {},
        inspectExisting: async () =>
          opts.inspection ?? { ok: true, kind: "repo", origin: `${URL_}.git` },
      },
    };
    const client = {
      listProjects: async () => ({ projects: opts.projects ?? [] }),
      createProject: async (body: Record<string, unknown>) => {
        calls.created.push(body);
        if (opts.createFails) throw new Error("daemon said no");
        return { project: { id: body.id, name: body.name, cwd: body.cwd } };
      },
    } as unknown as Parameters<typeof addProjectFlow>[0];
    return { calls, client };
  };

  const el = <T extends HTMLElement>(sel: string) => document.querySelector(sel) as T;
  const type = (input: HTMLInputElement, value: string) => {
    input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  };
  /** Wait for a dialog element to show up (the flow awaits IPC in between). */
  const appear = async <T extends HTMLElement>(sel: string): Promise<T> => {
    for (let i = 0; i < 50; i += 1) {
      const found = document.querySelector(sel);
      if (found) return found as T;
      await new Promise((r) => setTimeout(r, 0));
    }
    throw new Error(`never appeared: ${sel}`);
  };
  const submitClone = async () => {
    type(await appear<HTMLInputElement>("#ap-url"), URL_);
    el<HTMLElement>("#ap-ok").click();
  };

  beforeEach(() => {
    document.body.innerHTML = "";
  });

  it("refuses, naming the project, when the folder is already a Reck Connect project", async () => {
    const { calls, client } = setup({
      projects: [{ id: "demo", name: "My Demo Thing", cwd: `${ROOT}/demo` }],
    });
    const pending = addProjectFlow(client);
    await submitClone();
    const ok = await appear<HTMLElement>("#ap-err-ok");
    expect(document.body.textContent).toContain("My Demo Thing");
    ok.click();
    await expect(pending).resolves.toBeNull();
    expect(calls.clone).toBe(0);
    expect(calls.created).toEqual([]);
    expect(calls.rollback).toEqual([]);
  });

  it("refuses when the folder is registered under a different id", async () => {
    const { calls, client } = setup({
      projects: [{ id: "something-else", name: "Renamed", cwd: `${ROOT}/demo/` }],
    });
    const pending = addProjectFlow(client);
    await submitClone();
    (await appear<HTMLElement>("#ap-err-ok")).click();
    await expect(pending).resolves.toBeNull();
    expect(calls.clone).toBe(0);
  });

  it("imports the existing folder as-is when the user chooses to", async () => {
    const { calls, client } = setup({});
    const pending = addProjectFlow(client);
    await submitClone();
    (await appear<HTMLElement>("#ie-import")).click();
    await expect(pending).resolves.toMatchObject({ id: "demo", cwd: `${ROOT}/demo` });
    expect(calls.created).toEqual([{ name: "demo", cwd: `${ROOT}/demo`, id: "demo" }]);
    expect(calls.rollback).toEqual([]);
  });

  it("never deletes the folder when registering an import fails", async () => {
    const { calls, client } = setup({ createFails: true });
    const pending = addProjectFlow(client);
    await submitClone();
    (await appear<HTMLElement>("#ie-import")).click();
    (await appear<HTMLElement>("#ap-err-ok")).click();
    await expect(pending).resolves.toBeNull();
    expect(calls.rollback).toEqual([]);
  });

  it("reopens the dialog with the entries kept when the user wants another name", async () => {
    const { calls, client } = setup({});
    const pending = addProjectFlow(client);
    await submitClone();
    (await appear<HTMLElement>("#ie-rename")).click();
    const url = await appear<HTMLInputElement>("#ap-url");
    expect(url.value).toBe(URL_);
    expect(el<HTMLInputElement>("#ap-name").value).toBe("demo");
    el<HTMLElement>("#ap-cancel").click();
    await expect(pending).resolves.toBeNull();
    expect(calls.created).toEqual([]);
    expect(calls.rollback).toEqual([]);
  });

  it("cancels cleanly from the import popup", async () => {
    const { calls, client } = setup({});
    const pending = addProjectFlow(client);
    await submitClone();
    (await appear<HTMLElement>("#ie-cancel")).click();
    await expect(pending).resolves.toBeNull();
    expect(calls.created).toEqual([]);
    expect(calls.rollback).toEqual([]);
  });

  // These failures happen before the slug is reserved, so the folder at that
  // path — if there is one — is not ours. A rollback would `rm -rf` it.
  it.each([
    { code: "ssh-error", error: "Could not reserve project slug on station: timed out" },
    { code: "parent-missing", error: "Station projects root missing" },
    { error: "another clone is already running" },
  ])("never rolls back when the clone fails with $error", async (failure) => {
    const { calls, client } = setup({ fillResult: { ok: false, ...failure } });
    const pending = addProjectFlow(client);
    await submitClone();
    (await appear<HTMLElement>("#ap-err-ok")).click();
    await expect(pending).resolves.toBeNull();
    expect(calls.rollback).toEqual([]);
  });

  it("never rolls back when the copy fails before reserving", async () => {
    const { calls, client } = setup({
      fillResult: { ok: false, code: "ssh-error", error: "timed out" },
    });
    const pending = addProjectFlow(client);
    (await appear<HTMLElement>("#ap-existing")).click();
    (await appear<HTMLElement>("#ap-err-ok")).click();
    await expect(pending).resolves.toBeNull();
    expect(calls.rollback).toEqual([]);
  });

  it("keeps the picked laptop folder when the copy flow asks for another name", async () => {
    const { calls, client } = setup({ inspection: { ok: true, kind: "plain", origin: null } });
    const pending = addProjectFlow(client);
    (await appear<HTMLElement>("#ap-existing")).click();
    (await appear<HTMLElement>("#ie-rename")).click();
    const name = await appear<HTMLInputElement>("#ap-name");
    expect(document.body.textContent).toContain("/Users/me/code/demo");
    type(name, "demo two");
    el<HTMLElement>("#ap-ok").click();
    // Second attempt is a copy again (it collides again in this fake), not an
    // empty project created through the daemon.
    await appear<HTMLElement>("#ie-cancel");
    expect(calls.toStation).toBe(2);
    expect(calls.created).toEqual([]);
    el<HTMLElement>("#ie-cancel").click();
    await expect(pending).resolves.toBeNull();
  });

  it("offers the same import when copying a laptop folder collides", async () => {
    const { calls, client } = setup({ inspection: { ok: true, kind: "plain", origin: null } });
    const pending = addProjectFlow(client);
    (await appear<HTMLElement>("#ap-existing")).click();
    (await appear<HTMLElement>("#ie-import")).click();
    await expect(pending).resolves.toMatchObject({ id: "demo" });
    expect(calls.toStation).toBe(1);
    expect(calls.rollback).toEqual([]);
  });
});
