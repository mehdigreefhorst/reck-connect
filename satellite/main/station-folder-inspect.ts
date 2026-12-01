// `git:inspect-existing` — a read-only look at a station folder that is
// already sitting where a new project wanted to go.
//
// The clone and rsync flows reserve `<root>/<slug>` with an atomic `mkdir`
// and report `slug-in-use` when something is there. That something is often a
// repo an agent cloned by hand: a perfectly good project that was simply never
// registered. Instead of a dead-end "choose a different name", the renderer
// asks this handler what the folder is and offers to import it as-is.
//
// Strictly read-only by design. The import flow promises the user their
// folder is left untouched, so nothing here may create, fetch, or modify.

import { ipcMain } from "electron";
import { spawn } from "node:child_process";
import { redactGitCloneUrl } from "./ipc-validation";
import { remotePath, SSH_HOST, SSH_KEY } from "./rsync-copy";

export type FolderKind = "repo" | "plain" | "not-a-directory";

export type FolderInspection =
  | { ok: true; kind: FolderKind; origin: string | null }
  | { ok: false; error: string };

const KINDS: readonly FolderKind[] = ["repo", "plain", "not-a-directory"];

/**
 * Prefix on the line that carries the folder kind. A station whose shell
 * startup files print something for non-interactive ssh would otherwise push
 * the answer off line 1 and make every inspection look like a failure.
 */
const MARKER = "reck-folder:";

/**
 * The remote command. Prints `reck-folder:<kind>` and, for a repo, its
 * `origin` URL on the following line (absent when there is none).
 *
 * A symlink is reported as `not-a-directory` even when it points at one: the
 * slug reservation treats a symlink at the target as hostile (it could aim
 * outside the projects root), and importing must not be a way around that.
 *
 * `[ -e .git ]` rather than `git rev-parse`: the latter also succeeds when
 * only a PARENT directory is a repo, which would attribute someone else's
 * origin to this folder.
 */
export function buildInspectCommand(target: string): string {
  return (
    `if [ -L '${target}' ] || ! cd '${target}' 2>/dev/null; then echo ${MARKER}not-a-directory; ` +
    `elif [ -e .git ]; then echo ${MARKER}repo; git config --get remote.origin.url || true; ` +
    `else echo ${MARKER}plain; fi`
  );
}

export function parseInspectOutput(
  stdout: string,
): { kind: FolderKind; origin: string | null } | null {
  const lines = stdout
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) => l !== "");
  const at = lines.findIndex((l) => l.startsWith(MARKER));
  if (at === -1) return null;
  const kind = KINDS.find((k) => k === lines[at].slice(MARKER.length));
  if (!kind) return null;
  const rawOrigin = kind === "repo" ? lines[at + 1] : undefined;
  // An agent may well have cloned with a token in the URL; it must not be
  // painted into a dialog.
  return { kind, origin: rawOrigin ? redactGitCloneUrl(rawOrigin) : null };
}

function inspectRemoteFolder(slug: string): Promise<FolderInspection> {
  const target = remotePath(slug); // validates the slug
  return new Promise<FolderInspection>((resolve) => {
    let stdout = "";
    let stderr = "";
    const p = spawn(
      "ssh",
      [
        "-i",
        SSH_KEY,
        "-o",
        "IdentitiesOnly=yes",
        "-o",
        "BatchMode=yes",
        "-o",
        "ConnectTimeout=5",
        SSH_HOST,
        buildInspectCommand(target),
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    p.stdout?.on("data", (chunk: Buffer) => {
      stdout += chunk.toString("utf8");
    });
    p.stderr?.on("data", (chunk: Buffer) => {
      stderr += chunk.toString("utf8");
    });
    p.on("exit", (code) => {
      const parsed = code === 0 ? parseInspectOutput(stdout) : null;
      if (parsed) {
        resolve({ ok: true, ...parsed });
        return;
      }
      resolve({
        ok: false,
        error: stderr.trim() || `could not inspect the folder (exit ${code})`,
      });
    });
    p.on("error", (err) => {
      resolve({ ok: false, error: err.message });
    });
  });
}

export function registerStationFolderInspectIpc(): void {
  ipcMain.handle("git:inspect-existing", async (_e, slug: string): Promise<FolderInspection> => {
    try {
      return await inspectRemoteFolder(slug);
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  });
}
