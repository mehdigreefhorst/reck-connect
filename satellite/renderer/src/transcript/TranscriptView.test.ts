// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { createTranscriptView, type TranscriptViewHandle } from "./TranscriptView";
import type { TranscriptTurn } from "./parseTranscript";

function turn(role: "user" | "assistant", text: string): TranscriptTurn {
  return { role, blocks: [{ kind: "text", text }] };
}

describe("TranscriptView", () => {
  let host: HTMLElement;
  let onClose: ReturnType<typeof vi.fn>;
  let view: TranscriptViewHandle;

  beforeEach(() => {
    document.body.innerHTML = "";
    host = document.createElement("div");
    document.body.appendChild(host);
    onClose = vi.fn();
    view = createTranscriptView({ host, onClose });
  });

  it("mounts an overlay with a scrollable body and no header bar", () => {
    expect(host.querySelector(".transcript-view")).toBe(view.root);
    expect(view.root.querySelector(".transcript-header")).toBeNull();
    expect(view.body.classList.contains("transcript-body")).toBe(true);
  });

  it("renders user turns as escaped text and assistant turns as markdown", () => {
    view.render([turn("user", "<script>alert(1)</script> plain"), turn("assistant", "**bold** move")], 0);
    const turns = view.body.querySelectorAll(".transcript-turn");
    expect(turns).toHaveLength(2);
    // User content must be text, never parsed as HTML.
    expect(turns[0].querySelector("script")).toBeNull();
    expect(turns[0].textContent).toContain("<script>alert(1)</script> plain");
    // Assistant content is rendered markdown.
    expect(turns[1].querySelector("strong")?.textContent).toBe("bold");
  });

  it("appends incrementally without touching earlier turn elements", () => {
    view.render([turn("user", "one")], 0);
    const first = view.body.querySelector(".transcript-turn");
    view.render([turn("user", "one"), turn("assistant", "two")], 1);
    const after = view.body.querySelectorAll(".transcript-turn");
    expect(after).toHaveLength(2);
    expect(after[0]).toBe(first); // same node — no full re-render
  });

  it("re-renders a merged turn in place", () => {
    view.render([turn("assistant", "partial")], 0);
    view.render(
      [{ role: "assistant", blocks: [{ kind: "text", text: "partial" }, { kind: "text", text: "more" }] }],
      0,
    );
    const turns = view.body.querySelectorAll(".transcript-turn");
    expect(turns).toHaveLength(1);
    expect(turns[0].textContent).toContain("more");
  });

  // A streaming turn is re-rendered on EVERY appended JSONL line. Rebuilding
  // its markdown blocks each time would re-run the post-mount enhancement
  // passes (mermaid re-imports and re-runs, images re-issue their IPC) for
  // prose that has not changed, so unchanged blocks must survive in place.
  it("reuses the elements of unchanged blocks when a turn grows", () => {
    view.render([{ role: "assistant", blocks: [{ kind: "text", text: "first" }] }], 0);
    const before = view.body.querySelector(".transcript-md");
    view.render(
      [
        {
          role: "assistant",
          blocks: [
            { kind: "text", text: "first" },
            { kind: "text", text: "second" },
          ],
        },
      ],
      0,
    );
    const blocks = view.body.querySelectorAll(".transcript-md");
    expect(blocks).toHaveLength(2);
    expect(blocks[0]).toBe(before); // same node — not torn down and re-mounted
    expect(blocks[1].textContent).toContain("second");
  });

  it("still repaints a block whose content changed", () => {
    view.render([{ role: "assistant", blocks: [{ kind: "text", text: "draft" }] }], 0);
    view.render([{ role: "assistant", blocks: [{ kind: "text", text: "final" }] }], 0);
    const blocks = view.body.querySelectorAll(".transcript-md");
    expect(blocks).toHaveLength(1);
    expect(blocks[0].textContent).toContain("final");
    expect(blocks[0].textContent).not.toContain("draft");
  });

  it("keeps the tool group last and current as a turn grows", () => {
    view.render(
      [
        {
          role: "assistant",
          blocks: [
            { kind: "text", text: "working" },
            { kind: "tool_use", name: "Bash", input: "{}" },
          ],
        },
      ],
      0,
    );
    const text = view.body.querySelector(".transcript-md");
    view.render(
      [
        {
          role: "assistant",
          blocks: [
            { kind: "text", text: "working" },
            { kind: "tool_use", name: "Bash", input: "{}" },
            { kind: "tool_use", name: "Read", input: "{}" },
          ],
        },
      ],
      0,
    );
    const t = view.body.querySelector(".transcript-turn") as HTMLElement;
    expect(t.querySelector(".transcript-md")).toBe(text); // prose untouched
    const groups = t.querySelectorAll("details.transcript-tools");
    expect(groups).toHaveLength(1); // rebuilt, not duplicated
    expect(groups[0].querySelector("summary")?.textContent).toContain("2 tool calls");
    // The group stays the LAST child, after the prose it belongs to.
    expect(t.lastElementChild).toBe(groups[0]);
  });

  it("groups thinking/tool_use/tool_result into ONE collapsed group after the text", () => {
    view.render(
      [
        {
          role: "assistant",
          blocks: [
            { kind: "text", text: "Working on it." },
            { kind: "thinking", text: "hmm" },
            { kind: "tool_use", name: "Bash", input: '{"cmd":"ls"}' },
            { kind: "tool_result", text: "out" },
            { kind: "tool_use", name: "Read", input: "{}" },
            { kind: "tool_result", text: "file" },
          ],
        },
      ],
      0,
    );
    const turn = view.body.querySelector(".transcript-turn") as HTMLElement;
    // The text renders inline; the tool activity collapses into ONE group.
    expect(turn.querySelector(".transcript-md")?.textContent).toContain("Working on it.");
    const groups = turn.querySelectorAll("details.transcript-tools");
    expect(groups).toHaveLength(1);
    const group = groups[0] as HTMLDetailsElement;
    expect(group.open).toBe(false);
    // Summary counts the tool_use blocks (2), not results/thinking.
    expect(group.querySelector("summary")?.textContent).toContain("2 tool calls");
    expect(group.textContent).toContain("Bash");
    expect(group.textContent).toContain("Read");
    // The text block is NOT inside the collapsed group.
    expect(group.querySelector(".transcript-md")).toBeNull();
  });

  it("renders a user turn as plain text with no tool group", () => {
    view.render([{ role: "user", blocks: [{ kind: "text", text: "hello" }] }], 0);
    const turn = view.body.querySelector(".transcript-turn") as HTMLElement;
    expect(turn.classList.contains("transcript-turn--user")).toBe(true);
    expect(turn.querySelector("details")).toBeNull();
    expect(turn.textContent).toContain("hello");
  });

  it("follows the bottom only when already near it", () => {
    Object.defineProperty(view.body, "scrollHeight", { value: 1000, configurable: true });
    Object.defineProperty(view.body, "clientHeight", { value: 200, configurable: true });

    view.body.scrollTop = 790; // within follow threshold of the bottom
    view.render([turn("user", "new")], 0);
    expect(view.body.scrollTop).toBe(1000);

    view.body.scrollTop = 100; // reader scrolled up — do not yank
    view.body.dispatchEvent(new Event("scroll"));
    view.render([turn("user", "new"), turn("assistant", "later")], 1);
    expect(view.body.scrollTop).toBe(100);
  });

  it("closes via Escape", () => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("shows search match ticks via setMatches", () => {
    view.setMatches([0.25, 0.75]);
    expect(view.root.querySelectorAll(".reck-scrollbar-tick")).toHaveLength(2);
  });

  it("dispose removes the overlay and the Escape listener", () => {
    view.dispose();
    expect(host.querySelector(".transcript-view")).toBeNull();
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(onClose).not.toHaveBeenCalled();
  });

  it("setStatus shows loading/empty/error messages and 'live' hides the banner", () => {
    const status = () => view.root.querySelector(".transcript-status") as HTMLElement;

    view.setStatus({ kind: "loading", message: "Loading transcript…" });
    expect(status().textContent).toContain("Loading transcript…");
    expect(status().classList.contains("transcript-status--hidden")).toBe(false);

    view.setStatus({ kind: "error", message: "fetch failed (404) — retrying…" });
    expect(status().textContent).toContain("404");
    expect(status().classList.contains("transcript-status--error")).toBe(true);

    view.setStatus({ kind: "empty", message: "No transcript session found." });
    expect(status().textContent).toContain("No transcript session");
    expect(status().classList.contains("transcript-status--error")).toBe(false);

    view.setStatus({ kind: "live" });
    expect(status().classList.contains("transcript-status--hidden")).toBe(true);
  });

  it("renders a command block as a slim pill, not prose or a tool group", () => {
    view.render([{ role: "user", blocks: [{ kind: "command", name: "/clear" }] }], 0);
    const t = view.body.querySelector(".transcript-turn") as HTMLElement;
    const pill = t.querySelector(".transcript-command");
    expect(pill).not.toBeNull();
    expect(pill?.textContent).toContain("/clear");
    // A command is not tool activity — never folded into the tool group.
    expect(t.querySelector("details.transcript-tools")).toBeNull();
  });

  it("linkifies file paths in user plain-text turns as reck-internal-link anchors", () => {
    view.render([{ role: "user", blocks: [{ kind: "text", text: "look at services/gpu/ovh.py please" }] }], 0);
    const t = view.body.querySelector(".transcript-turn--user") as HTMLElement;
    const link = t.querySelector("a.reck-internal-link");
    expect(link).not.toBeNull();
    expect(link?.getAttribute("href")).toBe("services/gpu/ovh.py");
    // Still plain text around the link (user prose is never parsed as markdown).
    expect(t.textContent).toContain("look at");
    expect(t.textContent).toContain("please");
  });

  it("shows a start-of-session divider as the first body element with the short session id", () => {
    const v = createTranscriptView({
      host,
      onClose,
      sessionId: "abcd1234-5678-90ab-cdef-000000000000",
    });
    v.render([turn("user", "hi")], 0);
    const first = v.body.firstElementChild as HTMLElement;
    expect(first.classList.contains("transcript-session-start")).toBe(true);
    expect(first.textContent?.toLowerCase()).toContain("start of session");
    expect(first.textContent).toContain("abcd1234");
    v.dispose();
  });

  it("opens an internal path on ⌘+click and prevents navigation on plain click", () => {
    const onLinkActivate = vi.fn();
    const onExternalActivate = vi.fn();
    const v = createTranscriptView({ host, onClose, onLinkActivate, onExternalActivate });
    v.render([{ role: "user", blocks: [{ kind: "text", text: "see services/gpu/ovh.py" }] }], 0);
    const link = v.body.querySelector("a.reck-internal-link") as HTMLAnchorElement;
    expect(link).not.toBeNull();

    // Plain click never opens, but navigation to the file href is prevented.
    const plain = new MouseEvent("click", { bubbles: true, cancelable: true });
    link.dispatchEvent(plain);
    expect(onLinkActivate).not.toHaveBeenCalled();
    expect(plain.defaultPrevented).toBe(true);

    // ⌘+click opens the internal path.
    link.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, metaKey: true }));
    expect(onLinkActivate).toHaveBeenCalledWith("services/gpu/ovh.py", expect.any(MouseEvent));
    expect(onExternalActivate).not.toHaveBeenCalled();
    v.dispose();
  });

  it("renders a plan block as a compact card: clickable path + collapsed full text", () => {
    view.render(
      [{ role: "assistant", blocks: [{ kind: "plan", text: "# Big Plan\n\nlots of detail", path: ".claude/plans/x.md" }] }],
      0,
    );
    const t = view.body.querySelector(".transcript-turn") as HTMLElement;
    const card = t.querySelector(".transcript-plan") as HTMLElement;
    expect(card).not.toBeNull();
    // The plan path is a ⌘-clickable internal link.
    const link = card.querySelector("a.reck-internal-link");
    expect(link?.getAttribute("href")).toBe(".claude/plans/x.md");
    // The full plan text is collapsed (not shown "extensively"), but present.
    const details = card.querySelector("details") as HTMLDetailsElement;
    expect(details).not.toBeNull();
    expect(details.open).toBe(false);
    expect(details.textContent).toContain("lots of detail");
    // Never folded into the generic tool group.
    expect(t.querySelector("details.transcript-tools")).toBeNull();
  });

  it("renders a question block with the question text and its options", () => {
    view.render(
      [
        {
          role: "assistant",
          blocks: [
            {
              kind: "question",
              questions: [
                { question: "Which approach?", header: "Approach", options: [{ label: "A", description: "first" }, { label: "B" }] },
              ],
            },
          ],
        },
      ],
      0,
    );
    const card = view.body.querySelector(".transcript-question") as HTMLElement;
    expect(card).not.toBeNull();
    expect(card.textContent).toContain("Which approach?");
    expect(card.textContent).toContain("A");
    expect(card.textContent).toContain("first");
    expect(card.textContent).toContain("B");
    expect(view.body.querySelector("details.transcript-tools")).toBeNull();
  });

  it("renders a plan_approved block as a slim chip", () => {
    view.render([{ role: "assistant", blocks: [{ kind: "plan_approved" }] }], 0);
    const chip = view.body.querySelector(".transcript-plan-approved");
    expect(chip).not.toBeNull();
    expect(chip?.textContent?.toLowerCase()).toContain("approved");
  });

  it("clamps a long user turn behind Show more, keeping the full text in the DOM (searchable)", () => {
    const long = Array.from({ length: 30 }, (_, i) => `line ${i}`).join("\n");
    view.render([{ role: "user", blocks: [{ kind: "text", text: long }] }], 0);
    const t = view.body.querySelector(".transcript-turn--user") as HTMLElement;
    const clampable = t.querySelector(".transcript-clampable") as HTMLElement;
    expect(clampable).not.toBeNull();
    expect(clampable.classList.contains("transcript-clampable--clamped")).toBe(true);
    // Full text stays in the DOM (clipped, not display:none) so search finds it.
    expect(t.textContent).toContain("line 29");
    const btn = t.querySelector(".transcript-clamp-toggle") as HTMLButtonElement;
    expect(btn.textContent).toBe("Show more");
    btn.click();
    expect(clampable.classList.contains("transcript-clampable--clamped")).toBe(false);
    expect(btn.textContent).toBe("Show less");
  });

  it("does not clamp a short user turn", () => {
    view.render([{ role: "user", blocks: [{ kind: "text", text: "just a short message" }] }], 0);
    const t = view.body.querySelector(".transcript-turn--user") as HTMLElement;
    expect(t.querySelector(".transcript-clampable")).toBeNull();
  });

  it("exposes a cached markdown speak surface over the body, disposed with the view", () => {
    const surface = view.getSpeakSurface();
    expect(surface.kind).toBe("markdown");
    // The control bar mounts into the PANE wrapper's top-right stack — the
    // same one holding the history clock — so search/TTS/History stay ONE
    // stack (History at the bottom via CSS order) even in History mode. A
    // nested stack inside the overlay root would float separately, leaving
    // the clock stranded on top.
    const stack = host.querySelector(":scope > .pane-controls");
    expect(stack).not.toBeNull();
    expect(surface.getContainerEl()).toBe(stack);
    expect(view.root.querySelector(".pane-controls")).toBeNull();
    // Same instance on repeat calls (one highlight overlay, not N).
    expect(view.getSpeakSurface()).toBe(surface);
    const disposeSpy = vi.spyOn(surface, "dispose");
    view.dispose();
    expect(disposeSpy).toHaveBeenCalledTimes(1);
  });

  // Issue #186: `[[note]]` typed in a prompt was plain text in History.
  it("links a wikilink in user prose and opens it on a plain click", () => {
    const onLinkActivate = vi.fn();
    const onExternalActivate = vi.fn();
    const v = createTranscriptView({ host, onClose, onLinkActivate, onExternalActivate });
    v.render([{ role: "user", blocks: [{ kind: "text", text: "summarise [[2026-11-19-offerte]] please" }] }], 0);
    const link = v.body.querySelector('a[href="2026-11-19-offerte.md"]') as HTMLAnchorElement;
    expect(link).not.toBeNull();
    // Plain prose keeps what the user typed, brackets included.
    expect(link.textContent).toBe("[[2026-11-19-offerte]]");
    const ev = new MouseEvent("click", { bubbles: true, cancelable: true });
    link.dispatchEvent(ev);
    expect(onLinkActivate).toHaveBeenCalledWith("2026-11-19-offerte.md", expect.any(MouseEvent));
    expect(onExternalActivate).not.toHaveBeenCalled();
    expect(ev.defaultPrevented).toBe(true);
    v.dispose();
  });

  // Issue #182: a bare "Loading transcript…" banner over an empty overlay.
  it("shows skeleton turns while loading and removes them once turns render", () => {
    const v = createTranscriptView({ host, onClose });
    v.setStatus({ kind: "loading", message: "Loading transcript…" });
    expect(v.body.querySelector(".skeleton")).not.toBeNull();

    v.render([{ role: "user", blocks: [{ kind: "text", text: "hello" }] }], 0);
    expect(v.body.querySelector(".skeleton")).toBeNull();
    v.dispose();
  });

  it("drops the skeleton on empty, error and live states", () => {
    for (const status of [
      { kind: "empty", message: "No turns yet" },
      { kind: "error", message: "boom" },
      { kind: "live" },
    ] as const) {
      const v = createTranscriptView({ host, onClose });
      v.setStatus({ kind: "loading", message: "Loading transcript…" });
      v.setStatus(status);
      expect(v.body.querySelector(".skeleton"), status.kind).toBeNull();
      v.dispose();
    }
  });

  it("does not put a skeleton over turns that are already on screen", () => {
    // A reconnect flips the status back to loading after content rendered.
    const v = createTranscriptView({ host, onClose });
    v.render([{ role: "user", blocks: [{ kind: "text", text: "hello" }] }], 0);
    v.setStatus({ kind: "loading", message: "Loading transcript…" });
    expect(v.body.querySelector(".skeleton")).toBeNull();
    v.dispose();
  });

  // Issue #180: clicking a web link in the History view did nothing.
  it("opens an http/https link on a plain click", () => {
    const onLinkActivate = vi.fn();
    const onExternalActivate = vi.fn();
    const v = createTranscriptView({ host, onClose, onLinkActivate, onExternalActivate });
    v.render([{ role: "assistant", blocks: [{ kind: "text", text: "[docs](https://example.com/x)" }] }], 0);
    const link = v.body.querySelector('a[href="https://example.com/x"]') as HTMLAnchorElement;
    const ev = new MouseEvent("click", { bubbles: true, cancelable: true });
    link.dispatchEvent(ev);
    expect(onExternalActivate).toHaveBeenCalledTimes(1);
    expect(onExternalActivate).toHaveBeenCalledWith("https://example.com/x", expect.any(MouseEvent));
    expect(onLinkActivate).not.toHaveBeenCalled();
    // The app window itself must never navigate.
    expect(ev.defaultPrevented).toBe(true);
    v.dispose();
  });

  it("routes external links to onExternalActivate on ⌘+click", () => {
    const onLinkActivate = vi.fn();
    const onExternalActivate = vi.fn();
    const v = createTranscriptView({ host, onClose, onLinkActivate, onExternalActivate });
    v.render([{ role: "assistant", blocks: [{ kind: "text", text: "[docs](https://example.com/x)" }] }], 0);
    // External markdown links render as a bare <a> (no reck-internal-link class).
    const link = v.body.querySelector('a[href="https://example.com/x"]') as HTMLAnchorElement;
    expect(link?.getAttribute("href")).toBe("https://example.com/x");
    link.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, metaKey: true }));
    expect(onExternalActivate).toHaveBeenCalledWith("https://example.com/x", expect.any(MouseEvent));
    expect(onLinkActivate).not.toHaveBeenCalled();
    v.dispose();
  });

  // --- Images ---------------------------------------------------------
  const PNG = "iVBORw0KGgoAAAANSUhEUg";

  it("paints an image block as an <img> carrying the bytes", () => {
    view.render(
      [
        {
          role: "user",
          blocks: [
            { kind: "text", text: "see" },
            { kind: "image", mime: "image/png", base64: PNG, width: 680, height: 880, pasteId: 3 },
          ],
        },
      ],
      0,
    );
    const img = view.body.querySelector("img") as HTMLImageElement;
    expect(img).not.toBeNull();
    expect(img.getAttribute("src")).toBe(`data:image/png;base64,${PNG}`);
    // Intrinsic size up front, so the turn does not reflow on decode.
    expect(img.getAttribute("width")).toBe("680");
    expect(img.getAttribute("height")).toBe("880");
    expect(img.getAttribute("alt")).toBe("Pasted image #3");
  });

  it("mounts the image in a lightbox-capable container so a click zooms it", () => {
    view.render(
      [{ role: "user", blocks: [{ kind: "image", mime: "image/png", base64: PNG }] }],
      0,
    );
    const img = view.body.querySelector("img") as HTMLImageElement;
    // The container carries `.transcript-md`, which is what the lightbox CSS
    // and renderedDom's per-container attachment both key off. Without it the
    // overlay renders unpositioned and inline.
    const container = img.closest(".transcript-md");
    expect(container).not.toBeNull();
    expect(container?.classList.contains("transcript-image")).toBe(true);
    img.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
    const overlay = container?.querySelector(".reck-lightbox img") as HTMLImageElement;
    expect(overlay?.getAttribute("src")).toBe(`data:image/png;base64,${PNG}`);
  });

  it("keeps the image element across a re-render that only appends", () => {
    const image = { kind: "image", mime: "image/png", base64: PNG } as const;
    view.render([{ role: "assistant", blocks: [image] }], 0);
    const first = view.body.querySelector("img");
    view.render([{ role: "assistant", blocks: [image, { kind: "text", text: "after" }] }], 0);
    // Re-decoding a 50KB data: URI on every appended JSONL line would make the
    // live tail flicker; the prefix diff must reuse the mounted element.
    expect(view.body.querySelector("img")).toBe(first);
  });

  it("repaints when an image is replaced by a different one of the same length", () => {
    // Every PNG opens with the same base64 header, so a diff key built from
    // the payload's head alone would call these two the same block and leave
    // the first image on screen.
    const head = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB";
    const a = { kind: "image", mime: "image/png", base64: `${head}AAAAAAAA` } as const;
    const b = { kind: "image", mime: "image/png", base64: `${head}ZZZZZZZZ` } as const;
    view.render([{ role: "assistant", blocks: [a] }], 0);
    view.render([{ role: "assistant", blocks: [b] }], 0);
    const imgs = view.body.querySelectorAll("img");
    expect(imgs).toHaveLength(1);
    expect(imgs[0].getAttribute("src")).toBe(`data:image/png;base64,${b.base64}`);
  });
});

describe("TranscriptView on a sleeping pane", () => {
  let host: HTMLElement;
  let onClose: ReturnType<typeof vi.fn>;
  let onWake: ReturnType<typeof vi.fn>;
  let view: TranscriptViewHandle;
  const bar = () => view.root.querySelector(".transcript-sleep-bar") as HTMLElement | null;
  const key = (k: string, init: KeyboardEventInit = {}) =>
    document.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, ...init }));

  beforeEach(() => {
    document.body.innerHTML = "";
    host = document.createElement("div");
    // Stand-in for the pane's terminal input, which holds focus when the
    // pane is the active one.
    const input = document.createElement("textarea");
    host.appendChild(input);
    document.body.appendChild(host);
    onClose = vi.fn();
    onWake = vi.fn();
    view = createTranscriptView({ host, onClose, sleeping: { onWake } });
    view.render([turn("user", "what is this chat about"), turn("assistant", "It is about **x**.")], 0);
  });

  it("says the chat is asleep and how to continue it", () => {
    expect(bar()?.textContent).toContain("Sleeping");
    expect(bar()?.textContent).toContain("click or type");
    expect(view.root.classList.contains("transcript-view--sleeping")).toBe(true);
  });

  it("shows why the chat is asleep once told", () => {
    const reason = () => view.root.querySelector(".transcript-sleep-reason") as HTMLElement | null;
    expect(reason()?.hidden ?? true).toBe(true);
    view.setSleepReason("Asleep since 09:23 — free memory was 18% (floor 25%)");
    expect(reason()?.hidden).toBe(false);
    expect(reason()?.textContent).toBe("Asleep since 09:23 — free memory was 18% (floor 25%)");
    expect(bar()?.textContent).toContain("click or type");
    view.setSleepReason(null);
    expect(reason()?.hidden).toBe(true);
  });

  it("an ordinary overlay has no sleep bar", () => {
    const other = document.createElement("div");
    document.body.appendChild(other);
    const plain = createTranscriptView({ host: other, onClose });
    expect(plain.root.querySelector(".transcript-sleep-bar")).toBeNull();
  });

  it("a click anywhere on the transcript wakes the pane", () => {
    (view.body.querySelector(".transcript-turn") as HTMLElement).click();
    expect(onWake).toHaveBeenCalledTimes(1);
  });

  it("scrolling does not wake the pane", () => {
    view.body.dispatchEvent(new Event("scroll"));
    view.body.dispatchEvent(new WheelEvent("wheel", { deltaY: 120, bubbles: true }));
    expect(onWake).not.toHaveBeenCalled();
  });

  it("a click on a link or a button does its own job and does not wake", () => {
    const a = document.createElement("a");
    a.setAttribute("href", "https://example.com");
    const b = document.createElement("button");
    view.body.append(a, b);
    a.click();
    b.click();
    expect(onWake).not.toHaveBeenCalled();
  });

  it("releasing the mouse after selecting text does not wake", () => {
    const spy = vi.spyOn(window, "getSelection").mockReturnValue({
      isCollapsed: false,
      toString: () => "about",
    } as unknown as Selection);
    (view.body.querySelector(".transcript-turn") as HTMLElement).click();
    spy.mockRestore();
    expect(onWake).not.toHaveBeenCalled();
  });

  it("typing wakes the pane when this pane holds the focus", () => {
    (host.querySelector("textarea") as HTMLTextAreaElement).focus();
    key("h");
    expect(onWake).toHaveBeenCalledTimes(1);
  });

  it("typing in another pane does not wake this one", () => {
    const elsewhere = document.createElement("textarea");
    document.body.appendChild(elsewhere);
    elsewhere.focus();
    key("h");
    expect(onWake).not.toHaveBeenCalled();
  });

  it("shortcuts and bare modifier keys do not wake", () => {
    (host.querySelector("textarea") as HTMLTextAreaElement).focus();
    key("f", { metaKey: true });
    key("c", { ctrlKey: true });
    key("Shift");
    key("Meta");
    expect(onWake).not.toHaveBeenCalled();
  });

  it("Escape does not close a sleeping pane's transcript", () => {
    (host.querySelector("textarea") as HTMLTextAreaElement).focus();
    key("Escape");
    expect(onClose).not.toHaveBeenCalled();
  });

  it("shows that it is waking and stops asking once woken", () => {
    view.setWaking();
    expect(bar()?.textContent).toContain("Waking");
    (view.body.querySelector(".transcript-turn") as HTMLElement).click();
    (host.querySelector("textarea") as HTMLTextAreaElement).focus();
    key("h");
    expect(onWake).not.toHaveBeenCalled();
  });
});

describe("TranscriptView bottom-first", () => {
  let host: HTMLElement;
  let view: TranscriptViewHandle;
  const texts = () =>
    Array.from(view.body.querySelectorAll(".transcript-turn")).map((el) =>
      (el.textContent ?? "").replace(/^(You|Claude)/, "").trim(),
    );
  // jsdom has no layout: give the body a height and a growing content size.
  function fakeLayout(clientHeight: number, heightPerTurn: number) {
    Object.defineProperty(view.body, "clientHeight", { configurable: true, get: () => clientHeight });
    Object.defineProperty(view.body, "scrollHeight", {
      configurable: true,
      get: () => view.body.querySelectorAll(".transcript-turn").length * heightPerTurn,
    });
  }

  beforeEach(() => {
    document.body.innerHTML = "";
    host = document.createElement("div");
    document.body.appendChild(host);
    view = createTranscriptView({ host, onClose: vi.fn() });
  });

  it("opens scrolled to the last message", () => {
    fakeLayout(100, 80);
    view.render([turn("user", "a"), turn("assistant", "b"), turn("user", "c")], 0);
    expect(view.body.scrollTop).toBe(240);
  });

  it("prepend puts older turns above the ones already shown", () => {
    view.render([turn("user", "c")], 0);
    view.prepend([turn("user", "a"), turn("assistant", "b")]);
    expect(texts()).toEqual(["a", "b", "c"]);
  });

  it("stays at the bottom while older turns are built above", () => {
    fakeLayout(100, 80);
    view.render([turn("user", "c")], 0);
    view.prepend([turn("user", "a"), turn("assistant", "b")]);
    expect(view.body.scrollTop).toBe(240);
  });

  it("keeps the reader's place when they have scrolled up", () => {
    fakeLayout(100, 80);
    view.render([turn("user", "c"), turn("user", "d"), turn("user", "e"), turn("user", "f")], 0);
    view.body.scrollTop = 40; // reading near the top
    view.body.dispatchEvent(new Event("scroll"));
    view.prepend([turn("user", "a"), turn("assistant", "b")]);
    // Two turns (160px) were added above; what they were reading must not move.
    expect(view.body.scrollTop).toBe(200);
  });

  it("a later render still updates the right turn after a prepend", () => {
    view.render([turn("assistant", "c")], 0);
    view.prepend([turn("user", "a")]);
    view.render([turn("user", "a"), turn("assistant", "c and more")], 1);
    expect(texts()).toEqual(["a", "c and more"]);
  });

  it("says earlier messages are still loading instead of claiming the start", () => {
    view.setHasEarlier(true);
    view.render([turn("user", "c")], 0);
    expect(view.body.querySelector(".transcript-earlier")).not.toBeNull();
    expect(
      view.body.querySelector(".transcript-session-start")?.classList.contains("transcript-session-start--hidden"),
    ).toBe(true);
    view.setHasEarlier(false);
    expect(view.body.querySelector(".transcript-earlier")).toBeNull();
    expect(
      view.body.querySelector(".transcript-session-start")?.classList.contains("transcript-session-start--hidden"),
    ).toBe(false);
  });
});

describe("TranscriptView stays on the last message while content settles", () => {
  let host: HTMLElement;
  let view: TranscriptViewHandle;
  let height = 0;
  let resized: (() => void)[] = [];
  let origRO: unknown;

  beforeEach(() => {
    document.body.innerHTML = "";
    resized = [];
    origRO = (globalThis as { ResizeObserver?: unknown }).ResizeObserver;
    (globalThis as { ResizeObserver: unknown }).ResizeObserver = class {
      constructor(cb: () => void) {
        resized.push(cb);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    };
    host = document.createElement("div");
    document.body.appendChild(host);
    view = createTranscriptView({ host, onClose: vi.fn() });
    height = 0;
    Object.defineProperty(view.body, "clientHeight", { configurable: true, get: () => 100 });
    Object.defineProperty(view.body, "scrollHeight", { configurable: true, get: () => height });
  });
  afterEach(() => {
    (globalThis as { ResizeObserver: unknown }).ResizeObserver = origRO;
  });
  const settle = () => resized.forEach((cb) => cb());

  it("follows when the last message grows after it was drawn (markdown, images)", () => {
    height = 300;
    view.render([turn("assistant", "a very long last message")], 0);
    expect(view.body.scrollTop).toBe(300);
    height = 2400; // the message finished laying out: several pages tall
    settle();
    expect(view.body.scrollTop).toBe(2400);
  });

  it("is still at the bottom when older messages arrive after that growth", () => {
    height = 300;
    view.render([turn("assistant", "long")], 0);
    height = 2400; // grew, and no resize notice has been delivered yet
    view.prepend([turn("user", "older")]);
    height = 3000;
    settle();
    expect(view.body.scrollTop).toBe(3000);
  });

  it("goes to the bottom when a pane that was hidden while loading is shown", () => {
    height = 0; // hidden: no layout at all
    view.render([turn("assistant", "long")], 0);
    expect(view.body.scrollTop).toBe(0);
    height = 1800; // tab selected, layout appears
    settle();
    expect(view.body.scrollTop).toBe(1800);
  });

  it("leaves a reader who scrolled up where they are", () => {
    height = 2400;
    view.render([turn("assistant", "long")], 0);
    view.body.scrollTop = 500;
    view.body.dispatchEvent(new Event("scroll"));
    height = 3000;
    settle();
    expect(view.body.scrollTop).toBe(500);
  });
});
