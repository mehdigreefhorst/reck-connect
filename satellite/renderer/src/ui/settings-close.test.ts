// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { closeOpenSettings, formSnapshot, installSettingsClose } from "./settings-close";

const flush = async () => {
  for (let i = 0; i < 6; i++) await Promise.resolve();
};

function key(k: string, mod = false): KeyboardEvent {
  const e = new KeyboardEvent("keydown", { key: k, metaKey: mod, bubbles: true, cancelable: true });
  document.body.dispatchEvent(e);
  return e;
}

describe("settings close", () => {
  let root: HTMLElement;
  let dispose: (() => void) | null = null;
  let dirty = false;
  const onClose = vi.fn();
  const confirmDiscard = vi.fn(async () => true);
  const paneShortcut = vi.fn();
  const listener = (e: KeyboardEvent) => {
    if (e.metaKey) paneShortcut(e.key);
  };

  beforeEach(() => {
    document.body.innerHTML = "";
    root = document.createElement("div");
    root.innerHTML = `<div class="settings-card"><div class="settings-back-slot"></div></div>`;
    document.body.appendChild(root);
    dirty = false;
    onClose.mockClear();
    confirmDiscard.mockClear();
    confirmDiscard.mockResolvedValue(true);
    paneShortcut.mockClear();
    // The app's shortcuts listen on window, like ui/shortcuts.ts.
    window.addEventListener("keydown", listener);
    dispose = installSettingsClose(root, { onClose, confirmDiscard, isDirty: () => dirty });
  });
  afterEach(() => {
    dispose?.();
    window.removeEventListener("keydown", listener);
  });

  it("renders a Back button that closes", async () => {
    const back = root.querySelector<HTMLButtonElement>("#s-back")!;
    expect(back).not.toBeNull();
    back.click();
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("Esc closes without saving", async () => {
    key("Escape");
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(confirmDiscard).not.toHaveBeenCalled();
  });

  it("Cmd+, closes", async () => {
    key(",", true);
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("closeOpenSettings closes it (the menu's Cmd+,) and says so", async () => {
    expect(closeOpenSettings()).toBe(true);
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose?.();
    dispose = null;
    expect(closeOpenSettings()).toBe(false);
  });

  it("Cmd+W never reaches the pane shortcuts behind it", async () => {
    const e = key("w", true);
    await flush();
    expect(paneShortcut).not.toHaveBeenCalled();
    expect(e.defaultPrevented).toBe(true);
  });

  it("other app shortcuts are kept from the panes too, editing keys are not", () => {
    key("t", true);
    key("d", true);
    key("1", true);
    expect(paneShortcut).not.toHaveBeenCalled();
    const copy = key("c", true);
    expect(copy.defaultPrevented).toBe(false);
  });

  it("asks before discarding unsaved changes, and stays when told to", async () => {
    dirty = true;
    confirmDiscard.mockResolvedValueOnce(false);
    key("Escape");
    await flush();
    expect(confirmDiscard).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    key("Escape");
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("Esc inside an open dialog is left to the dialog", async () => {
    const overlay = document.createElement("div");
    overlay.className = "new-pane-dialog";
    document.body.appendChild(overlay);
    key("Escape");
    await flush();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("a dialog left in the page before Settings opened does not block Esc", async () => {
    dispose?.();
    const stale = document.createElement("div");
    stale.className = "new-pane-dialog";
    stale.style.display = "none";
    document.body.appendChild(stale);
    dispose = installSettingsClose(root, { onClose, confirmDiscard, isDirty: () => dirty });
    key("Escape");
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("closeOpenSettings('escape') closes, but leaves an open dialog's Esc alone", async () => {
    const overlay = document.createElement("div");
    overlay.className = "new-pane-dialog";
    document.body.appendChild(overlay);
    expect(closeOpenSettings("escape")).toBe(true);
    await flush();
    expect(onClose).not.toHaveBeenCalled();
    overlay.remove();
    closeOpenSettings("escape");
    await flush();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("the forwarded Esc of a key a dialog already took does not close Settings", async () => {
    const overlay = document.createElement("div");
    overlay.className = "new-pane-dialog";
    document.body.appendChild(overlay);
    key("Escape"); // the dialog's Esc
    overlay.remove(); // it closed itself
    closeOpenSettings("escape"); // the same key, forwarded by main
    await flush();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("stops listening once disposed", async () => {
    dispose?.();
    dispose = null;
    key("Escape");
    await flush();
    expect(onClose).not.toHaveBeenCalled();
  });
});

describe("formSnapshot", () => {
  it("changes when a field changes, ignoring excluded parts", () => {
    document.body.innerHTML = `<div id="r"><input id="a" value="1"><input type="checkbox" id="b"><div id="x"><textarea id="t">z</textarea></div></div>`;
    const r = document.getElementById("r")!;
    const before = formSnapshot(r, ["#x"]);
    (document.getElementById("t") as HTMLTextAreaElement).value = "changed";
    expect(formSnapshot(r, ["#x"])).toBe(before);
    (document.getElementById("b") as HTMLInputElement).checked = true;
    expect(formSnapshot(r, ["#x"])).not.toBe(before);
  });
});
