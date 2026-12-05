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
}

/** Measure the first visible match of each selector inside root. */
export async function measureContrast(page: Page, root: string, selectors: string[]): Promise<ContrastSample[]> {
  return page.evaluate(
    ({ root, selectors }) => {
      const parse = (c: string): [number, number, number, number] => {
        const m = c.match(/rgba?\(([^)]+)\)/);
        if (!m) return [0, 0, 0, 0];
        const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number);
        return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1];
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
        if (!el) continue;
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
          ratio: Math.round(((l1 + 0.05) / (l2 + 0.05)) * 100) / 100,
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
