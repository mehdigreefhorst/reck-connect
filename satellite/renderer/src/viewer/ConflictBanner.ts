// Non-modal banner shown when the file changed on disk while the
// viewer had unsaved edits. Three actions in v1:
//   - Force mine: overwrite disk with the viewer's content (one-shot
//     baseline-skipping save).
//   - Force theirs: discard the viewer's edits, load the disk version.
//   - Manual merge: open a side-by-side diff/merge surface so the user
//     can manually reconcile.
//
// The banner pins below the header (above the body content) and stays
// interactive — the editor underneath remains usable so the user can
// keep typing if they wish before resolving.

import { mountActionBanner, type ActionBannerAction } from "../ui/action-banner";

export interface ConflictBannerOptions {
  parent: HTMLElement;
  /** Stable message describing the conflict; rendered as-is. */
  message?: string;
  onForceMine: () => void;
  onForceTheirs: () => void;
  onOpenManualMerge: () => void;
  onDismiss?: () => void;
}

export interface ConflictBannerHandle {
  dispose(): void;
  /** True while the banner is mounted. */
  isMounted(): boolean;
}

export function mountConflictBanner(
  opts: ConflictBannerOptions,
): ConflictBannerHandle {
  const actions: ActionBannerAction[] = [
    { label: "Force mine", kind: "force-mine", onClick: opts.onForceMine },
    { label: "Force theirs", kind: "force-theirs", onClick: opts.onForceTheirs },
    { label: "Open diff", kind: "manual-merge", onClick: opts.onOpenManualMerge },
  ];
  if (opts.onDismiss) {
    actions.push({ label: "Dismiss", kind: "dismiss", onClick: opts.onDismiss });
  }
  // Pinned at the top of the parent so the body content stays visible
  // below.
  const { dispose, isMounted } = mountActionBanner({
    parent: opts.parent,
    classPrefix: "file-viewer-conflict",
    message:
      opts.message ??
      "This file was changed on disk after you started editing. Choose how to resolve.",
    actions,
  });
  return { dispose, isMounted };
}
