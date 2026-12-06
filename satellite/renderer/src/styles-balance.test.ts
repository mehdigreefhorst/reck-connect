// A rule left open in styles.css makes the browser read everything after
// it as part of that rule, and quietly drop it: a merge once lost a `}`
// above the artifact strip's block, and the strip lost all its styles.
import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";
import url from "node:url";

const here = path.dirname(url.fileURLToPath(import.meta.url));

describe("styles.css", () => {
  it("closes every rule it opens, and closes none it did not", () => {
    const raw = fs.readFileSync(path.join(here, "styles.css"), "utf8");
    // Comments and strings may hold braces that are not rules.
    const css = raw
      .replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, ""))
      .replace(/"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'/g, '""');
    let depth = 0;
    let line = 1;
    let firstNegative = 0;
    // The line of each opening brace still open, innermost last.
    const open: number[] = [];
    for (const ch of css) {
      if (ch === "\n") line++;
      else if (ch === "{") {
        depth++;
        open.push(line);
      } else if (ch === "}") {
        depth--;
        open.pop();
        if (depth < 0 && !firstNegative) firstNegative = line;
      }
    }
    expect(firstNegative, "a } with no rule to close").toBe(0);
    expect(open, "rules opened on these lines are never closed").toEqual([]);
  });
});
