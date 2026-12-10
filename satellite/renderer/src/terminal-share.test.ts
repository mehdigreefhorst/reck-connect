import { beforeEach, describe, expect, it, vi } from "vitest";
import { createTerminalShare, type TermSizeBridge, type TermRoleMessage } from "./terminal-share";

const FOLLOW: TermRoleMessage = { follows: "Orchestrator", size: { cols: 120, rows: 40 }, answers: false };
const OWN: TermRoleMessage = { follows: null, size: null, answers: true };

function setup(first: TermRoleMessage = OWN) {
  let push: (id: number, r: TermRoleMessage) => void = () => {};
  const bridge: TermSizeBridge = {
    attach: vi.fn(() => first),
    detach: vi.fn(),
    visible: vi.fn(),
    click: vi.fn(),
    report: vi.fn(),
    onRole: (cb) => { push = cb; },
  };
  const make = createTerminalShare(bridge)!;
  const share = make("station|p_1");
  const container = document.createElement("div");
  document.body.appendChild(container);
  const role = vi.fn();
  share.onRole(role);
  let selected = false;
  return {
    bridge, make, share, container, role,
    push: (r: TermRoleMessage, id = 1) => push(id, r),
    select: () => { selected = true; },
    mount: () => share.mounted(container, () => selected),
    mouse: (type: string, x = 0, y = 0, button = 0) =>
      container.dispatchEvent(new MouseEvent(type, { clientX: x, clientY: y, button, bubbles: true })),
    label: () => container.querySelector<HTMLElement>(".pane-size-label"),
  };
}

describe("createTerminalShare", () => {
  beforeEach(() => { document.body.innerHTML = ""; });

  it("is absent without a bridge (the phone, a test page)", () => {
    expect(createTerminalShare(undefined)).toBeNull();
  });

  it("knows its role once mounted, and says whether it is shown", () => {
    const t = setup(FOLLOW);
    t.share.shown(false);
    t.mount();
    expect(t.bridge.attach).toHaveBeenCalledWith(1, "station|p_1", false);
    expect(t.share.role()).toEqual({ follows: true, size: { cols: 120, rows: 40 }, answers: false });
    t.share.shown(true);
    expect(t.bridge.visible).toHaveBeenCalledWith(1, true);
  });

  it("shows a label naming the other window while it follows; a click on it takes over", () => {
    const t = setup(FOLLOW);
    t.mount();
    expect(t.label()!.textContent).toBe("Sized for Orchestrator. Click to fit this window");
    t.label()!.click();
    expect(t.bridge.click).toHaveBeenCalledWith(1);
    t.push(OWN);
    expect(t.label()).toBeNull();
    expect(t.role).toHaveBeenCalledOnce();
  });

  it("takes over on a plain click", () => {
    const t = setup(FOLLOW);
    t.mount();
    t.mouse("mousedown", 10, 10);
    t.mouse("mouseup", 11, 11);
    expect(t.bridge.click).toHaveBeenCalledOnce();
  });

  it("not on a drag, a selection or another button", () => {
    const t = setup(FOLLOW);
    t.mount();
    t.mouse("mousedown", 10, 10);
    t.mouse("mouseup", 60, 10);
    t.mouse("mousedown", 10, 10, 2);
    t.mouse("mouseup", 10, 10, 2);
    t.mouse("mouseup", 10, 10);
    t.select();
    t.mouse("mousedown", 10, 10);
    t.mouse("mouseup", 10, 10);
    expect(t.bridge.click).not.toHaveBeenCalled();
  });

  it("hears only its own role, and nothing after it is gone", () => {
    const t = setup(OWN);
    t.mount();
    t.push(FOLLOW, 2);
    expect(t.role).not.toHaveBeenCalled();
    t.share.dispose();
    t.push(FOLLOW);
    expect(t.role).not.toHaveBeenCalled();
    expect(t.bridge.detach).toHaveBeenCalledWith(1);
  });

  it("gives every terminal its own id", () => {
    const t = setup();
    t.mount();
    const b = t.make("station|p_2");
    b.mounted(document.createElement("div"), () => false);
    expect(t.bridge.attach).toHaveBeenLastCalledWith(2, "station|p_2", true);
  });
});
