# White label: the app under another name

Everything a person sees in the Mac app comes from one brand file: name, window titles, maker line, Settings, quit dialog, copyright, logo, colours, icon and bundle id. The default is [`satellite/brands/reck.json`](../satellite/brands/reck.json).

## Make a brand

1. Copy `reck.json` to `satellite/brands/<name>.json`, or keep it anywhere outside this repository.
2. Fill it in:

| Field | Shown |
|---|---|
| `productName` | The `.app`'s name and the main window |
| `name` | The name in sentences: "Quit …?" |
| `shortName` | App bar and small windows |
| `wordmark` | One or two words on the start screen, a dot after the first |
| `edition` | Small word after the name; `""` for none |
| `maker` | "by …"; `""` for none |
| `copyright` | The About window |
| `appId` | Bundle id, `com.example.app` |
| `icon` | An `.icns` file, relative to the brand file |
| `logo` | An `.svg` (at most 64 KB) for the start screen and app bar; `""` shows the animated dot in the accent colour |
| `colors` | The theme: `accent`, `accentGlow`, and background, border and text colours for light and dark (`dark…`). All are needed, as `#rrggbb` |

3. Build with `RECK_BRAND=<name>` or `RECK_BRAND=/full/path/to/brand.json`, in front of `ops/build-app.sh` or in `~/.config/reck/satellite.env`.

A brand that can't be used stops the build and says why.

## Good to know

- **The licence stays.** This code is under PolyForm Noncommercial 1.0.0, whatever the name on it. Anyone who gets a copy gets those terms, and commercial use needs written permission from the authors. See [own-name.md](plans/own-name.md).
- **A new bundle id is a new app to macOS**: it asks for the microphone and other permissions again. The old app stays in `/Applications` next to it; don't run both at once. `ops/install-mac-app.sh` waits until the other one is quit.
- **Settings and layouts carry over.** They are stored under the internal name `reck-connect-satellite`, which no brand changes. So two brands on one Mac share them.
- **Not covered:** the status colours (green, yellow, red) and fonts, names underneath (`reck-stationd`, `RECK_*`, `~/.config/reck`), and what the daemon tells chats about where they run.
