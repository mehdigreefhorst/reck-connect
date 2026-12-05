// WCAG contrast of rendered text: the computed text colour against the
// background actually behind it (walking up through translucent layers),
// for e2e checks of a view's readability.

import type { Page } from "@playwright/test";

export interface ContrastSample {
  selector: string;
  text: string;
  fg: string;
  bg: string;
  ratio: number;
  fontPx: number;
  weight: number;
  /** 4.5 for normal text, 3 for large (>= 24px, or >= 18.66px bold). */
  required: number;
  /** True when no visible element matched the selector. */
  missing?: boolean;
}

/** Measure the first visible match of each selector inside root. */
export async function measureContrast(page: Page, root: string, selectors: string[]): Promise<ContrastSample[]> {
  return page.evaluate(
    ({ root, selectors }) => {
      // Any CSS colour syntax (rgb with % alpha, color(), color-mix(), oklch…)
      // is normalised by painting it on a 1x1 canvas. A value the canvas
      // cannot read throws, so it can never pass unmeasured.
      const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
      ctx.canvas.width = ctx.canvas.height = 1;
      const parse = (c: string): [number, number, number, number] => {
        if (c === "transparent" || c === "rgba(0, 0, 0, 0)") return [0, 0, 0, 0];
        ctx.fillStyle = "#010203";
        ctx.fillStyle = c;
        if (ctx.fillStyle === "#010203" && !/^(#010203|rgba?\(1, 2, 3(, 1)?\))$/i.test(c)) {
          throw new Error(`contrast: cannot read the colour ${JSON.stringify(c)}`);
        }
        ctx.clearRect(0, 0, 1, 1);
        ctx.fillRect(0, 0, 1, 1);
        const d = ctx.getImageData(0, 0, 1, 1).data;
        return [d[0], d[1], d[2], d[3] / 255];
      };
      const over = (top: number[], under: number[]) => {
        const a = top[3];
        return [0, 1, 2].map((i) => top[i] * a + under[i] * (1 - a)).concat(1);
      };
      const lum = (c: number[]) => {
        const f = (v: number) => {
          const s = v / 255;
          return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
        };
        return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]);
      };
      const background = (el: Element): number[] => {
        const layers: number[][] = [];
        for (let n: Element | null = el; n; n = n.parentElement) {
          const c = parse(getComputedStyle(n).backgroundColor);
          if (c[3] > 0) layers.push(c);
          if (c[3] >= 1) break;
        }
        let acc = [255, 255, 255, 1];
        for (const l of layers.reverse()) acc = over(l, acc);
        return acc;
      };
      const scope = document.querySelector(root);
      const out = [];
      for (const selector of selectors) {
        const el = [...(scope?.querySelectorAll(selector) ?? [])].find((n) => (n as HTMLElement).offsetParent !== null);
        // A selector with nothing visible is reported, not skipped: the
        // caller asserts every role was measured.
        if (!el) {
          out.push({ selector, text: "", fg: "", bg: "", ratio: 0, fontPx: 0, weight: 0, required: 4.5, missing: true });
          continue;
        }
        const cs = getComputedStyle(el);
        const bg = background(el);
        const fg = over(parse(cs.color), bg);
        const [l1, l2] = [lum(fg), lum(bg)].sort((a, b) => b - a);
        const fontPx = parseFloat(cs.fontSize);
        const weight = Number(cs.fontWeight) || 400;
        const large = fontPx >= 24 || (fontPx >= 18.66 && weight >= 700);
        const hex = (c: number[]) => "#" + c.slice(0, 3).map((v) => Math.round(v).toString(16).padStart(2, "0")).join("");
        out.push({
          selector,
          text: (el.textContent ?? "").trim().slice(0, 40),
          fg: hex(fg),
          bg: hex(bg),
          // Unrounded: 4.496 must not pass as 4.50.
          ratio: (l1 + 0.05) / (l2 + 0.05),
          fontPx,
          weight,
          required: large ? 3 : 4.5,
        });
      }
      return out;
    },
    { root, selectors },
  );
}
