// Is a saved chat without a pane still coming back, or is it gone? (#368)
//
// A daemon brings its panes back in the first seconds after it starts. Only
// then is it worth holding a project behind the "restoring" overlay; later, a
// missing chat has ended, and waiting for it cost 12 s on every click.

import type { HealthResponse } from "@proto/proto";
import type { HostRef } from "../host";

const RESTORE_WINDOW_SEC = 120;

/** True when one of `hosts` started just now, or cannot say. */
export async function mayStillRestore(
  hosts: HostRef[],
  health: (host: HostRef) => Promise<Pick<HealthResponse, "uptime_sec">>,
): Promise<boolean> {
  const fresh = await Promise.all(
    hosts.map(async (h) => {
      try {
        return (await health(h)).uptime_sec < RESTORE_WINDOW_SEC;
      } catch (err) {
        console.warn(`restore wait: ${h} health failed`, err);
        return true;
      }
    }),
  );
  return fresh.includes(true);
}
