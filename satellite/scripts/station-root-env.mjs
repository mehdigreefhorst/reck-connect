// station-root-env.mjs — the station root the renderer is built with (#300).
//
// The renderer reads `import.meta.env.VITE_RECK_STATION_ROOT`, which Vite
// compiles in at build time. ~/.config/reck/satellite.env sets
// RECK_STATION_ROOT, and only ops/build-app.sh used to copy it to the
// VITE_ name: a build by hand without that copy produced an app that
// boots to "Boot error: VITE_RECK_STATION_ROOT is required at build
// time". vite.config.ts calls this on `vite build`, so the copy is made
// here and a build without either name stops before it starts.

/**
 * @param {Record<string, string | undefined>} env
 * @returns {{ VITE_RECK_STATION_ROOT: string }}
 */
export function stationRootEnv(env) {
  const value = (env.VITE_RECK_STATION_ROOT || env.RECK_STATION_ROOT || "").trim();
  if (!value) {
    throw new Error(
      "VITE_RECK_STATION_ROOT is not set, so the app would boot to an error. " +
        "Source ~/.config/reck/satellite.env first (set -a; . ~/.config/reck/satellite.env; set +a) " +
        "or build with ops/build-app.sh.",
    );
  }
  return { VITE_RECK_STATION_ROOT: value };
}
