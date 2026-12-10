/**
 * Every window asks for a remount after a network drop, and a second one
 * would kill the first one's mount (#332). So they share the one under
 * way, and one that worked for `keepMs` after it did. A failed one is
 * never shared: Retry has to try again.
 */
export function shareRemount<R extends { ok: boolean }>(
  remount: () => Promise<R>,
  keepMs: number,
): () => Promise<R> {
  let shared: Promise<R> | null = null;
  let until = Infinity;
  return () => {
    if (shared && Date.now() < until) return shared;
    until = Infinity;
    const mine = remount();
    shared = mine;
    mine.then(
      (r) => {
        if (r.ok) until = Date.now() + keepMs;
        else shared = null;
      },
      () => {
        shared = null;
      },
    );
    return mine;
  };
}
