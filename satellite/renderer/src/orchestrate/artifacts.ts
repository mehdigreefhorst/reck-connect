// The orchestrator's artifact strip: the artifacts of every chat in its
// view, newest first. It keeps no list of its own (Mehdi, decision page,
// 6 Dec): it is a view of the chats' own strips, so a chip removed here
// leaves the chat's strip, and a chip a chat dismisses leaves both.
// Pure: the caller hands it each chat's current artifacts.

import type { OrchArtifact, PaneArtifact } from "@proto/proto";
import type { HostRef } from "../host";
import type { StripArtifact } from "../ui/artifact-strip";

/** One chat whose strip feeds the orchestrator's. */
export interface OrchStripSource {
  host: HostRef;
  projectId: string;
  paneId: string;
  /** The project's initials, as the mini rail shows them; "" for none. */
  projectTag: string;
  projectName: string;
  /** The chat's title. */
  title: string;
  /** The chat's id, to match the daemon's strip to the panel. */
  chatId?: string;
}

/** A chip on the orchestrator's strip, with the chats it came from. */
export interface OrchStripArtifact extends StripArtifact {
  /** Every chat whose strip holds this artifact, newest publisher first. */
  sources: OrchStripSource[];
}

function time(a: PaneArtifact): number {
  const t = Date.parse(a.updated_at);
  return Number.isNaN(t) ? 0 : t;
}

/**
 * The orchestrator's chips: every artifact of `sources`, one chip per
 * artifact (the same link in two chats is one chip, credited to the chat
 * that published it last), newest first, at most `limit`.
 */
export function gatherOrchestratorArtifacts(
  sources: readonly { source: OrchStripSource; artifacts: readonly PaneArtifact[] }[],
  limit: number,
): OrchStripArtifact[] {
  const byUrl = new Map<string, { artifact: PaneArtifact; sources: { source: OrchStripSource; at: number }[] }>();
  for (const { source, artifacts } of sources) {
    for (const a of artifacts) {
      const seen = byUrl.get(a.url);
      if (!seen) {
        byUrl.set(a.url, { artifact: a, sources: [{ source, at: time(a) }] });
        continue;
      }
      const newer = time(a) > time(seen.artifact) ? a : seen.artifact;
      byUrl.set(a.url, { artifact: newer, sources: [...seen.sources, { source, at: time(a) }] });
    }
  }
  const chips = Array.from(byUrl.values()).map(({ artifact, sources: from }) => {
    const ordered = [...from].sort((x, y) => y.at - x.at).map((f) => f.source);
    return chip(artifact, ordered);
  });
  chips.sort((x, y) => time(y) - time(x));
  return limit > 0 ? chips.slice(0, limit) : chips;
}

/** A chip credited to `sources`, the newest publisher first. */
function chip(artifact: PaneArtifact, sources: OrchStripSource[]): OrchStripArtifact {
  const first = sources[0];
  return {
    ...artifact,
    tag: first.projectTag || undefined,
    tagHost: first.projectTag ? first.host : undefined,
    from: first.projectName ? `${first.projectName} / ${first.title}` : first.title,
    sources,
  };
}

/**
 * The orchestrator's chips as its daemon's strip query gives them (one per
 * artifact, newest first), credited to the chats of `sources` by chat id.
 * A chat the panel no longer shows, and the orchestrator's own chat, are
 * credited to `own` (sources[0]), whose strip a removal then reaches.
 */
export function chipsFromDaemon(list: readonly OrchArtifact[], sources: readonly OrchStripSource[]): OrchStripArtifact[] {
  const own = sources[0];
  const byChat = new Map(sources.slice(1).filter((x) => x.chatId).map((x) => [x.chatId as string, x]));
  return list.map((a) => {
    const from: OrchStripSource[] = [];
    for (const src of a.sources) {
      const s = byChat.get(src.chat_id) ?? own;
      if (!from.includes(s)) from.push(s);
    }
    const { sources: _ignored, ...artifact } = a;
    return chip(artifact, from.length > 0 ? from : [own]);
  });
}

/**
 * The daemon's chips plus those gathered here from chats its reck.db does
 * not hold (chats on another machine): one chip per artifact, the newer
 * publish giving the chip and its credit first, newest first, at most
 * `limit` (0 = all).
 */
export function mergeStrips(
  fromDaemon: readonly OrchStripArtifact[],
  gathered: readonly OrchStripArtifact[],
  limit: number,
): OrchStripArtifact[] {
  const byUrl = new Map<string, OrchStripArtifact>();
  for (const c of [...fromDaemon, ...gathered]) {
    const seen = byUrl.get(c.url);
    if (!seen) {
      byUrl.set(c.url, c);
      continue;
    }
    const [newer, older] = time(c) > time(seen) ? [c, seen] : [seen, c];
    const sources = [...newer.sources, ...older.sources.filter((s) => !newer.sources.includes(s))];
    byUrl.set(c.url, chip(newer, sources));
  }
  const chips = Array.from(byUrl.values()).sort((x, y) => time(y) - time(x));
  return limit > 0 ? chips.slice(0, limit) : chips;
}
