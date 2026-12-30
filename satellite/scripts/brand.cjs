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
/** Each colour a brand sets, and the style sheet's variable for it. */
const COLOR_VARS = {
  accent: "--claude-orange",
  accentGlow: "--claude-orange-glow",
  background: "--claude-cream",
  backgroundRaised: "--claude-cream-raised",
  border: "--claude-light-gray",
  text: "--text-primary",
  textDim: "--text-secondary",
  muted: "--claude-mid",
  darkBackground: "--claude-dark",
  darkBackgroundRaised: "--dark-raised",
  darkBorder: "--dark-border",
  darkText: "--dark-title",
  darkTextDim: "--dark-body",
};
/** Those also used see-through, so as "r, g, b" too. */
const RGB_COLORS = ["accent", "accentGlow", "background", "darkBackground"];
const MAX_LOGO_BYTES = 64 * 1024;
const MAY_BE_EMPTY = new Set(["edition", "maker"]);

/** The brand file RECK_BRAND points at. */
function brandFile(env = process.env) {
  const pick = (env.RECK_BRAND ?? "").trim() || "reck";
  if (pick.endsWith(".json")) {
    // Relative to what? The build changes folder half-way.
    if (!path.isAbsolute(pick)) throw new Error(`RECK_BRAND=${pick}: give the full path of the brand file`);
    return pick;
  }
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
  // It names the .app, which scripts look up by name.
  if (!/^[\p{L}\p{N}][\p{L}\p{N} _-]*$/u.test(b.productName)) refuse('"productName" may hold letters, digits, spaces, - and _ only');
  if (!Array.isArray(b.wordmark) || b.wordmark.length < 1 || b.wordmark.length > 2) refuse('"wordmark" must be one or two words');
  b.wordmark.forEach((w) => text("wordmark", w, false));
  if (typeof b.appId !== "string" || !/^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/.test(b.appId)) refuse('"appId" must look like com.example.app');
  if (typeof b.icon !== "string" || !b.icon.endsWith(".icns")) refuse('"icon" must be the path of an .icns file');
  if (typeof b.logo !== "string" || (b.logo && !b.logo.endsWith(".svg"))) refuse('"logo" must be the path of an .svg file, or empty');
  if (!b.colors || typeof b.colors !== "object") refuse('"colors" is missing');
  for (const key of Object.keys(COLOR_VARS)) {
    if (!/^#[0-9a-f]{6}$/i.test(b.colors[key] ?? "")) refuse(`"colors.${key}" must be a colour like #1a2b3c`);
  }
  const unknown = Object.keys(b.colors).find((k) => !(k in COLOR_VARS));
  if (unknown) refuse(`"colors.${unknown}" is not a colour the app has`);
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
  return { ...raw, icon, logo: raw.logo ? logoUri(path.resolve(path.dirname(file), raw.logo), file) : "" };
}

/** The logo as a data: address. In an <img> an svg can't run scripts. */
function logoUri(svg, file) {
  if (!fs.existsSync(svg)) throw new Error(`brand ${file}: no logo at ${svg}`);
  const body = fs.readFileSync(svg);
  if (body.length > MAX_LOGO_BYTES) throw new Error(`brand ${file}: the logo is over 64 KB`);
  return `data:image/svg+xml;base64,${body.toString("base64")}`;
}

/** The logo, or the animated dot in the accent colour. */
function brandMark(brand, dotClass) {
  return brand.logo ? `<img class="brand-logo" src="${brand.logo}" alt="" />` : `<span class="${dotClass}" aria-hidden="true"></span>`;
}

/** The brand's colours as style sheet variables. */
function brandStyle(brand) {
  const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)).join(", ");
  const vars = Object.entries(COLOR_VARS).map(([key, name]) => `${name}:${brand.colors[key]}`);
  const rgbs = RGB_COLORS.map((key) => `${COLOR_VARS[key]}-rgb:${rgb(brand.colors[key])}`);
  // html:root beats the style sheet's :root, whichever loads first.
  return `<style>html:root{${[...vars, ...rgbs].join(";")}}</style>`;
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
    `<h1 class="boot-splash-wordmark"><span>${first}</span> ${brandMark(brand, "boot-splash-dot")}${second ? ` <span>${second}</span>` : ""}</h1>`,
  ].join("");
}

/** Compile-time constants for the renderer (vite and vitest). */
function brandDefines(brand) {
  return {
    __RECK_BRAND__: JSON.stringify(shownBrand(brand)),
    __RECK_BRAND_MARK__: JSON.stringify(brandMark(brand, "dot")),
    __RECK_BRAND_SPLASH__: JSON.stringify(splashHead(brand)),
  };
}

/** Fills the %BRAND_...% marks in the html files, and adds the colours. */
function brandHtml(html, brand) {
  return html
    .replace("</head>", () => `${brandStyle(brand)}</head>`)
    .replaceAll("%BRAND_PRODUCT%", () => brand.productName)
    .replaceAll("%BRAND_SHORT%", () => brand.shortName)
    .replaceAll("%BRAND_SPLASH%", () => splashHead(brand));
}

module.exports = { COLOR_VARS, brandStyle, loadBrand, shownBrand, splashHead, brandDefines, brandHtml };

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
