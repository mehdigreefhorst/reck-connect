// "This folder already exists on the station" — the import popup.
//
// When the clone or copy flow finds a folder already sitting at the new
// project's path, that folder is usually a repo an agent created by hand: a
// real project that was never registered. Rather than refuse, we show what is
// there and let the user import it as-is.
//
// Everything station-derived (path, origin, ssh errors) is written with
// `textContent` — an origin URL is whatever someone typed into `git remote`.

import { brand } from "../brand";
import type { Project } from "@proto/proto";

export type FolderInspection =
  | { ok: true; kind: "repo" | "plain" | "not-a-directory"; origin: string | null }
  | { ok: false; error: string };

export type ImportChoice = "import" | "rename" | "cancel";

/**
 * `host/owner/repo`, lowercased and without `.git`, so the https, ssh and
 * scp-style spellings of one repository compare equal. Null when `url` is not
 * recognisably a remote. A comparison key only — never handed to git.
 */
export function remoteIdentity(url: string): string | null {
  const raw = url.trim();
  if (raw === "") return null;
  let host: string;
  let path: string;
  const scp = /^[^@/\s]+@([^:/\s]+):(\S+)$/.exec(raw);
  if (scp) {
    [, host, path] = scp;
  } else {
    let parsed: URL;
    try {
      parsed = new URL(raw);
    } catch {
      return null;
    }
    if (parsed.hostname === "") return null;
    host = parsed.hostname;
    path = parsed.pathname;
  }
  const cleanPath = path.replace(/^\/+|\/+$/g, "").replace(/\.git$/i, "");
  if (cleanPath === "") return null;
  return `${host}/${cleanPath}`.toLowerCase();
}

const stripTrailingSlash = (p: string): string => p.replace(/\/+$/, "");

/** The project already registered under this id or at this folder, if any. */
export function findRegisteredProject(
  projects: readonly Project[],
  slug: string,
  cwd: string,
): Project | undefined {
  const wanted = stripTrailingSlash(cwd);
  return projects.find((p) => p.id === slug || stripTrailingSlash(p.cwd) === wanted);
}

export interface FolderDescription {
  /** What the popup says about the folder. */
  detail: string;
  /** False when registering it could never work (not a real directory). */
  canImport: boolean;
  /** True only when we positively know it is the repo the user asked for. */
  importIsDefault: boolean;
}

/**
 * Turn an inspection into the popup's wording and button policy.
 *
 * `wantedUrl` is the Git URL the user entered, or null in the copy-a-laptop-
 * folder flow. Import is the default action only on a positive origin match:
 * in every other case the folder may not be what the user meant, so they have
 * to choose it deliberately.
 */
export function describeExistingFolder(
  inspection: FolderInspection,
  wantedUrl: string | null,
): FolderDescription {
  const notCopied =
    wantedUrl === null
      ? " If you import it, the station's copy is used and your laptop folder will not be copied."
      : "";

  if (!inspection.ok) {
    // Without a look inside we cannot tell a real folder from a file or a
    // link, so importing stays off rather than registering it blind.
    return {
      detail: `Could not check what is in it, so it cannot be imported right now: ${inspection.error}`,
      canImport: false,
      importIsDefault: false,
    };
  }
  if (inspection.kind === "not-a-directory") {
    return {
      detail: "It is not a regular folder (a file or a link), so it cannot be imported.",
      canImport: false,
      importIsDefault: false,
    };
  }
  if (inspection.kind === "plain") {
    return {
      detail: `It is not a git repository.${notCopied}`,
      canImport: true,
      importIsDefault: false,
    };
  }
  if (inspection.origin === null) {
    return {
      detail: `It is a git repository with no origin remote.${notCopied}`,
      canImport: true,
      importIsDefault: false,
    };
  }
  if (wantedUrl === null) {
    return {
      detail: `It is a git repository (origin: ${inspection.origin}).${notCopied}`,
      canImport: true,
      importIsDefault: false,
    };
  }
  const wanted = remoteIdentity(wantedUrl);
  const matches = wanted !== null && wanted === remoteIdentity(inspection.origin);
  return matches
    ? {
        detail: `It is a clone of the same repository (origin: ${inspection.origin} — matches the URL you entered).`,
        canImport: true,
        importIsDefault: true,
      }
    : {
        detail: `It is a git repository, but for a different remote (origin: ${inspection.origin}).`,
        canImport: true,
        importIsDefault: false,
      };
}

function button(id: string, label: string, primary: boolean): HTMLButtonElement {
  const b = document.createElement("button");
  b.id = id;
  b.type = "button";
  b.textContent = label;
  if (primary) b.className = "primary";
  return b;
}

/**
 * Ask what to do about a folder that already exists at the project's path.
 * Importing registers the folder untouched — no clone, no pull, no copy.
 */
export function promptImportExisting(opts: {
  path: string;
  inspection: FolderInspection;
  wantedUrl: string | null;
}): Promise<ImportChoice> {
  const desc = describeExistingFolder(opts.inspection, opts.wantedUrl);
  const defaultChoice: ImportChoice = desc.importIsDefault ? "import" : "rename";

  return new Promise((resolve) => {
    const overlay = document.createElement("div");
    overlay.className = "new-pane-dialog";

    const box = document.createElement("div");
    box.className = "options";
    box.setAttribute("role", "alertdialog");
    box.setAttribute("aria-label", "Folder already exists on the station");
    box.style.maxWidth = "520px";

    const title = document.createElement("div");
    title.className = "dialog-title";
    title.textContent = "This folder already exists on the station";

    const body = document.createElement("div");
    body.className = "dialog-body";
    body.style.marginTop = "12px";
    const pathEl = document.createElement("code");
    pathEl.textContent = opts.path;
    pathEl.style.wordBreak = "break-all";
    const detail = document.createElement("div");
    detail.style.cssText = "margin-top:10px; font-size:12px; line-height:1.45;";
    detail.textContent = desc.detail;
    body.append(pathEl, detail);
    if (desc.canImport) {
      const note = document.createElement("div");
      note.style.cssText = "margin-top:10px; font-size:11px; opacity:0.65; line-height:1.4;";
      note.textContent =
        `Importing adds the folder to ${brand.name} exactly as it is. Nothing in it is changed.`;
      body.append(note);
    }

    const buttons = document.createElement("div");
    buttons.className = "dialog-buttons";
    buttons.style.cssText =
      "margin-top:16px; display:flex; gap:8px; justify-content:flex-end; align-items:center;";
    const cancelBtn = button("ie-cancel", "Cancel", false);
    const renameBtn = button("ie-rename", "Change name", defaultChoice === "rename");
    buttons.append(cancelBtn, renameBtn);
    const importBtn = desc.canImport
      ? button("ie-import", "Import folder", defaultChoice === "import")
      : null;
    if (importBtn) buttons.append(importBtn);

    box.append(title, body, buttons);
    overlay.append(box);
    document.body.appendChild(overlay);

    const finish = (choice: ImportChoice) => {
      overlay.remove();
      window.removeEventListener("keydown", onKey, true);
      resolve(choice);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        finish("cancel");
      } else if (e.key === "Enter") {
        e.preventDefault();
        e.stopPropagation();
        // Enter activates the button the user tabbed to; the default only
        // applies when focus is somewhere else.
        const focused = document.activeElement;
        if (focused === cancelBtn) finish("cancel");
        else if (focused === renameBtn) finish("rename");
        else if (importBtn && focused === importBtn) finish("import");
        else finish(defaultChoice);
      }
    };
    window.addEventListener("keydown", onKey, true);
    cancelBtn.addEventListener("click", () => finish("cancel"));
    renameBtn.addEventListener("click", () => finish("rename"));
    importBtn?.addEventListener("click", () => finish("import"));
    (defaultChoice === "import" && importBtn ? importBtn : renameBtn).focus();
  });
}
