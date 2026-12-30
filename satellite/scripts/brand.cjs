// brand.cjs — the brand a build carries: everything a person sees (#373).
//
// RECK_BRAND picks it: a name in satellite/brands/, or a path to a .json
// file anywhere (so another party's brand needn't live in this repository).
// Unset is "reck". See docs/white-label.md.
//
//   node scripts/brand.cjs write             write dist/brand.json (main process)
//   node scripts/brand.cjs get productName   print one field (ops/build-app.sh)

const fs = require("node:fs");
const path = require("node:path");

const SATELLITE = path.resolve(__dirname, "..");
const TEXT_FIELDS = ["productName", "name", "shortName", "edition", "maker", "copyright"];
const MAY_BE_EMPTY = new Set(["edition", "maker"]);

/** The brand file RECK_BRAND points at. */
function brandFile(env = process.env) {
  const pick = (env.RECK_BRAND ?? "").trim() || "reck";
  if (pick.endsWith(".json")) return path.resolve(pick);
  if (!/^[a-z0-9][a-z0-9-]*$/.test(pick)) {
    throw new Error(`RECK_BRAND=${JSON.stringify(pick)}: use a name in satellite/brands/ or a path to a .json file`);
  }
  return path.join(SATELLITE, "brands", `${pick}.json`);
}

/** Throws with the reason when `b` can't be a brand. */
function checkBrand(b, file) {
  const refuse = (why) => {
    throw new Error(`brand ${file}: ${why}`);
  };
  if (!b || typeof b !== "object" || Array.isArray(b)) refuse("must be a JSON object");
  // Texts go into HTML, Info.plist and a file name as they are.
  const text = (field, v, empty) => {
    if (typeof v !== "string" || v !== v.trim() || (!v && !empty)) refuse(`"${field}" must be a text without spaces around it`);
    if (v.length > 80 || /[<>&"`\\/:\p{Cc}]/u.test(v)) refuse(`"${field}" is too long or holds one of < > & " \` \\ / :`);
  };
  for (const f of TEXT_FIELDS) text(f, b[f], MAY_BE_EMPTY.has(f));
  if (b.productName.startsWith(".")) refuse('"productName" can\'t start with a dot');
  if (!Array.isArray(b.wordmark) || b.wordmark.length < 1 || b.wordmark.length > 2) refuse('"wordmark" must be one or two words');
  b.wordmark.forEach((w) => text("wordmark", w, false));
  if (typeof b.appId !== "string" || !/^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/.test(b.appId)) refuse('"appId" must look like com.example.app');
  if (typeof b.icon !== "string" || !b.icon.endsWith(".icns")) refuse('"icon" must be the path of an .icns file');
}

/** The chosen brand, checked; `icon` is made absolute (from the brand file). */
function loadBrand(env = process.env) {
  const file = brandFile(env);
  let raw;
  try {
    raw = JSON.parse(fs.readFileSync(file, "utf8"));
  } catch (e) {
    throw new Error(`brand ${file} can't be read: ${e.message}`);
  }
  checkBrand(raw, file);
  const icon = path.resolve(path.dirname(file), raw.icon);
  if (!fs.existsSync(icon)) throw new Error(`brand ${file}: no icon at ${icon}`);
  return { ...raw, icon };
}

/** What the running app needs: no paths of the build machine. */
function shownBrand(brand) {
  const { icon: _icon, ...shown } = brand;
  return shown;
}

/** Maker line and wordmark, for the boot splash and the restoring overlay. */
function splashHead(brand) {
  const [first, second] = brand.wordmark;
  return [
    brand.maker ? `<div class="boot-splash-eyebrow">by ${brand.maker}</div>` : "",
    `<h1 class="boot-splash-wordmark"><span>${first}</span> <span class="boot-splash-dot" aria-hidden="true"></span>${second ? ` <span>${second}</span>` : ""}</h1>`,
  ].join("");
}

/** Compile-time constants for the renderer (vite and vitest). */
function brandDefines(brand) {
  return {
    __RECK_BRAND__: JSON.stringify(shownBrand(brand)),
    __RECK_BRAND_SPLASH__: JSON.stringify(splashHead(brand)),
  };
}

/** Fills the %BRAND_...% marks in the html files. */
function brandHtml(html, brand) {
  return html
    .replaceAll("%BRAND_PRODUCT%", () => brand.productName)
    .replaceAll("%BRAND_SHORT%", () => brand.shortName)
    .replaceAll("%BRAND_SPLASH%", () => splashHead(brand));
}

module.exports = { loadBrand, shownBrand, splashHead, brandDefines, brandHtml };

if (require.main === module) {
  try {
    const [cmd, field] = process.argv.slice(2);
    const brand = loadBrand();
    if (cmd === "write") {
      const out = path.join(SATELLITE, "dist", "brand.json");
      fs.mkdirSync(path.dirname(out), { recursive: true });
      fs.writeFileSync(out, JSON.stringify(shownBrand(brand), null, 2) + "\n");
    } else if (cmd === "get" && typeof brand[field] === "string") {
      console.log(brand[field]);
    } else {
      throw new Error("usage: brand.cjs write | get <field>");
    }
  } catch (e) {
    console.error(e.message);
    process.exit(1);
  }
}
