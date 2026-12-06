// What happens to an orchestrator's chats when it is closed (#283): the
// user picks, per chat, close, sleep or leave open. Pure apart from the
// api it is handed; the dialog asks, this module lists and applies.

import type { Chat } from "@proto/proto";
import type { HostRef } from "../host";
import { defaultTabTitle } from "../layout/split-tree";

export type ChatFate = "close" | "sleep" | "leave";

/** One chat of the orchestrator being closed. */
export interface CloseRow {
  chatId: string;
  host: HostRef;
  projectId: string;
  projectName: string;
  paneId: string;
  title: string;
  /** Asleep already: sleeping it changes nothing. */
  sleeping: boolean;
}

export interface ChatFateApi {
  deletePane(projectId: string, paneId: string): Promise<unknown>;
  sleepPane(projectId: string, paneId: string): Promise<unknown>;
}

const HOSTS: HostRef[] = ["station", "local"];

/** Its placed chats that have a pane, running or asleep, as the daemons report them. */
export function chatsToSettle(placed: string[], chats: Record<HostRef, Chat[]>): CloseRow[] {
  const mine = new Set(placed);
  return HOSTS.flatMap((host) =>
    (chats[host] ?? [])
      .filter((c) => mine.has(c.id) && c.kind !== "shell" && c.state !== "closed" && !!c.pane_id)
      .map((c) => ({
        chatId: c.id,
        host,
        projectId: c.project_id,
        projectName: c.project_name,
        paneId: c.pane_id!,
        title: c.name || defaultTabTitle(c.kind),
        sleeping: c.state === "asleep",
      })),
  );
}

/** Apply each chat's fate; returns "<chat>: <why>" for every one that failed. */
export async function applyChatFates(
  rows: CloseRow[],
  fates: Map<string, ChatFate>,
  api: (host: HostRef) => ChatFateApi,
): Promise<string[]> {
  const failed: string[] = [];
  for (const r of rows) {
    const fate = fates.get(r.chatId) ?? "leave";
    if (fate === "leave" || (fate === "sleep" && r.sleeping)) continue;
    try {
      if (fate === "close") await api(r.host).deletePane(r.projectId, r.paneId);
      else await api(r.host).sleepPane(r.projectId, r.paneId);
    } catch (e) {
      failed.push(`${r.title}: ${e instanceof Error ? e.message : String(e)}`);
    }
  }
  return failed;
}
