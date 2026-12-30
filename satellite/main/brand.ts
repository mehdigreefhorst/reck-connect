// The brand this build carries, for the main process (#373). `pnpm
// build:main` writes it to dist/brand.json; a run from source without that
// file uses the default brand.

import fs from "node:fs";
import path from "node:path";

export interface MainBrand {
  productName: string;
  name: string;
  shortName: string;
  edition: string;
  colors: { background: string; darkBackground: string };
}

export function readBrand(dir: string): MainBrand {
  const candidates = [
    path.join(dir, "..", "brand.json"), // dist/main → dist/brand.json
    path.join(dir, "..", "brands", "reck.json"), // main/ (tests)
    path.join(dir, "..", "..", "brands", "reck.json"), // dist/main, not built with build:main
  ];
  const file = candidates.find((f) => fs.existsSync(f));
  if (!file) throw new Error(`no brand file: looked for ${candidates.join(", ")}`);
  return JSON.parse(fs.readFileSync(file, "utf8")) as MainBrand;
}

export const brand: MainBrand = readBrand(__dirname);
