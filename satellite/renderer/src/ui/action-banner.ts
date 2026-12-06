// A non-modal banner: one line of text and a row of action buttons. The
// one builder for such banners (the file viewer's conflict banner, a
// resumed chat's Continue offer); each caller styles it through its own
// class prefix: <prefix>-banner, <prefix>-message, <prefix>-actions,
// <prefix>-action and <prefix>-<kind> per button.

export interface ActionBannerAction {
  label: string;
  /** Suffix of the button's own class: <prefix>-<kind>. */
  kind: string;
  onClick: (e: MouseEvent) => void;
  /** Extra classes, e.g. the shared "btn btn-primary". */
  className?: string;
  title?: string;
}

export interface ActionBannerOptions {
  parent: HTMLElement;
  classPrefix: string;
  message: string;
  actions: readonly ActionBannerAction[];
  /** First child of the parent (the default) or last. */
  placement?: "start" | "end";
  /** "alert" (the default) interrupts a screen reader; "status" waits. */
  role?: "alert" | "status";
}

export interface ActionBannerHandle {
  readonly element: HTMLElement;
  dispose(): void;
  /** True while the banner is mounted. */
  isMounted(): boolean;
}

export function mountActionBanner(opts: ActionBannerOptions): ActionBannerHandle {
  const p = opts.classPrefix;
  const banner = document.createElement("div");
  banner.className = `${p}-banner`;
  banner.setAttribute("role", opts.role ?? "alert");

  const message = document.createElement("div");
  message.className = `${p}-message`;
  message.textContent = opts.message;
  banner.appendChild(message);

  const actions = document.createElement("div");
  actions.className = `${p}-actions`;
  for (const a of opts.actions) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = a.label;
    b.className = `${p}-action ${p}-${a.kind}` + (a.className ? ` ${a.className}` : "");
    if (a.title) b.title = a.title;
    b.addEventListener("click", a.onClick);
    actions.appendChild(b);
  }
  banner.appendChild(actions);

  if (opts.placement === "end" || !opts.parent.firstChild) {
    opts.parent.appendChild(banner);
  } else {
    opts.parent.insertBefore(banner, opts.parent.firstChild);
  }

  let mounted = true;
  return {
    element: banner,
    dispose() {
      if (!mounted) return;
      mounted = false;
      banner.remove();
    },
    isMounted: () => mounted,
  };
}
