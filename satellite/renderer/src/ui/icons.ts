// Minimal inline SVG icons. 16x16 viewBox, strokes use currentColor.
// Kept as strings so they're trivial to inline into tab bars / nav.

const base = (inner: string) =>
  `<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">${inner}</svg>`;

export const iconSplitRight = base(
  `<rect x="1.5" y="2.5" width="5" height="11" rx="1"/><rect x="9.5" y="2.5" width="5" height="11" rx="1"/>`,
);

export const iconSplitDown = base(
  `<rect x="2.5" y="1.5" width="11" height="5" rx="1"/><rect x="2.5" y="9.5" width="11" height="5" rx="1"/>`,
);

export const iconPlus = base(
  `<line x1="8" y1="3" x2="8" y2="13"/><line x1="3" y1="8" x2="13" y2="8"/>`,
);

export const iconClose = base(
  `<line x1="4" y1="4" x2="12" y2="12"/><line x1="12" y1="4" x2="4" y2="12"/>`,
);

export const iconRail = base(
  `<rect x="1.5" y="2.5" width="13" height="11" rx="1"/><line x1="5.5" y1="2.5" x2="5.5" y2="13.5"/>`,
);

export const iconMic = base(
  `<rect x="6" y="1.5" width="4" height="8" rx="2"/><path d="M3.5 7.5a4.5 4.5 0 0 0 9 0"/><line x1="8" y1="12" x2="8" y2="14.5"/><line x1="5.5" y1="14.5" x2="10.5" y2="14.5"/>`,
);

// An inbox tray: the Inbox view's button in the app bar.
export const iconInbox = base(
  `<path d="M2.5 9.5 4 3.5h8l1.5 6v3a1 1 0 0 1-1 1h-9a1 1 0 0 1-1-1z"/><path d="M2.5 9.5h3l1 1.5h3l1-1.5h3"/>`,
);

export const iconChart = base(
  `<line x1="2.5" y1="13.5" x2="13.5" y2="13.5"/><rect x="3.5" y="8.5" width="2.5" height="5" rx="0.5"/><rect x="7" y="5" width="2.5" height="8.5" rx="0.5"/><rect x="10.5" y="7" width="2.5" height="6.5" rx="0.5"/>`,
);

// Tray-with-down-arrow: the download affordance in the usage view's
// header. Drawn on the same 16-unit grid and stroke weight as the rest.
export const iconDownload = base(
  `<path d="M8 2.5v7.5M5 7.5L8 10.5l3-3"/><path d="M2.5 11v1.5a1 1 0 001 1h9a1 1 0 001-1V11"/>`,
);

export const iconClear = base(
  `<path d="M3 5h10M5 5V3.5a1 1 0 011-1h4a1 1 0 011 1V5M4.5 5l.7 8a1 1 0 001 .9h3.6a1 1 0 001-.9l.7-8"/>`,
);

export const iconLightbulb = base(
  `<path d="M8 2a4 4 0 00-2.6 7.05c.35.3.6.73.6 1.2V11h4v-.75c0-.47.25-.9.6-1.2A4 4 0 008 2z"/><line x1="6.5" y1="13" x2="9.5" y2="13"/><line x1="7" y1="14.5" x2="9" y2="14.5"/>`,
);

export const iconMoon = base(
  `<path d="M13 9.5A5.5 5.5 0 016.5 3a5.5 5.5 0 107 6.5z"/>`,
);

export const iconRefresh = base(
  `<path d="M13.5 3.5v3.5h-3.5"/><path d="M2.5 12.5v-3.5h3.5"/><path d="M13 7a5.5 5.5 0 00-9.8-1.8M3 9a5.5 5.5 0 009.8 1.8"/>`,
);

// Pop-out / external-link glyph for the per-pane "Detach" action
// . Rectangle with an arrow leaving from the top-right.
export const iconDetach = base(
  `<path d="M9 3h4v4"/><path d="M13 3l-6 6"/><path d="M11 9.5V13a1 1 0 01-1 1H3a1 1 0 01-1-1V6a1 1 0 011-1h3.5"/>`,
);

// Clock glyph for the per-pane "History" action (#51) — opens the
// Claude transcript overlay.
// Crescent moon: marks a hibernated pane's tab.
export const iconSleep = base(
  `<path d="M13 9.6A5.5 5.5 0 1 1 6.4 3a4.4 4.4 0 0 0 6.6 6.6z"/>`,
);

// Circular arrow: "New conversation" on the pinned orchestrator tab.
export const iconNewConversation = base(
  `<path d="M13 8a5 5 0 1 1-1.6-3.7"/><path d="M13 2.4v3.1H9.9"/>`,
);

// Open eye: the per-pane "keep awake" toggle.
// Summaries: a page with lines, the last one short.
export const iconSummaries = base(
  `<rect x="3" y="2" width="10" height="12" rx="1.5"/><path d="M5.5 5.5h5M5.5 8h5M5.5 10.5h3"/>`,
);

export const iconKeepAwake = base(
  `<path d="M1.5 8s2.4-4.2 6.5-4.2S14.5 8 14.5 8s-2.4 4.2-6.5 4.2S1.5 8 1.5 8z"/><circle cx="8" cy="8" r="1.8"/>`,
);

export const iconHistory = base(
  `<circle cx="8" cy="8" r="5.5"/><path d="M8 5v3l2.2 1.6"/>`,
);

// Cog for the usage view's polling settings (#98). Six teeth, not eight:
// at 16px on a 1.5 stroke, eight stubs around a small hub read as a sun
// (and would be mistaken for the theme toggle). A r=4 body with teeth long
// enough to be teeth keeps it unambiguous at this size.
export const iconGear = base(
  `<circle cx="8" cy="8" r="4"/><circle cx="8" cy="8" r="1.5"/><path d="M12 8h2.2M3.8 8H1.6M10 11.46l1.1 1.91M5.9 4.54L4.8 2.63M6 11.46l-1.1 1.91M10.1 4.54l1.1-1.91"/>`,
);


// A published Claude artifact: a page, with its corner folded and a
// spark on it. Used on the chips of a pane's artifact strip.
export const iconArtifact = base(
  `<path d="M4 1.5h5l3 3v10H4z"/><path d="M9 1.5v3h3"/><path d="M8 7.5v4M6 9.5h4"/>`,
);
