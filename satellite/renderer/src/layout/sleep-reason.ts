// The one plain line a sleeping pane shows about why it is asleep, built
// from the daemon's sleep record (Pane.last_sleep).

import type { SleepRecord } from "@proto/proto";

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

const pad = (n: number): string => String(n).padStart(2, "0");

/** "09:23" today, "3 Dec 22:05" on another day (local time). */
function when(t: Date, now: Date): string {
  const clock = `${pad(t.getHours())}:${pad(t.getMinutes())}`;
  const sameDay =
    t.getFullYear() === now.getFullYear() && t.getMonth() === now.getMonth() && t.getDate() === now.getDate();
  return sameDay ? clock : `${t.getDate()} ${MONTHS[t.getMonth()]} ${clock}`;
}

type Round = (n: number) => number;

/** "600 MB" under a gigabyte, else "6.9 GB" / "6 GB", rounded with `round`
 *  (up for usage over a limit, down otherwise, so a figure never reads as
 *  sitting exactly at the limit it crossed). */
function size(mb: number, round: Round = Math.round): string {
  if (mb < 1024) return `${round(mb)} MB`;
  const gb = round((mb / 1024) * 10) / 10;
  return `${Number.isInteger(gb) ? gb.toFixed(0) : gb.toFixed(1)} GB`;
}

/** Free share of memory, rounded down so 24.6% never reads as a 25% floor. */
function freePercent(rec: SleepRecord): number | null {
  if (!rec.total_mb || rec.available_mb === undefined) return null;
  return Math.floor((rec.available_mb / rec.total_mb) * 100);
}

function freeMemory(rec: SleepRecord): string {
  const free = freePercent(rec);
  const floor = rec.floor_percent ? `floor ${rec.floor_percent}%` : "";
  if (rec.reclaiming && free !== null && rec.target_percent) {
    return `still freeing memory (free ${free}%, target ${rec.target_percent}%)`;
  }
  if (rec.making_room) {
    const detail = [free !== null ? `free memory ${free}%` : "", floor].filter(Boolean).join(", ");
    return `made room for another chat${detail ? ` (${detail})` : ""}`;
  }
  const paren = floor ? ` (${floor})` : "";
  return free !== null ? `free memory was ${free}%${paren}` : `free memory was low${paren}`;
}

function chatsOverBudget(rec: SleepRecord): string {
  if (!rec.chats_mb || !rec.budget_mb) return "chats used more memory than allowed";
  const limit = `(limit ${size(rec.budget_mb, Math.floor)})`;
  if (rec.making_room && rec.need_mb) {
    return `chats used ${size(rec.chats_mb, Math.floor)} plus ${size(rec.need_mb)} needed ${limit}`;
  }
  return `chats used ${size(rec.chats_mb, Math.ceil)} ${limit}`;
}

/**
 * The line for a sleeping pane, e.g. "Asleep since 09:23 — free memory was
 * 18% (floor 25%)". Null when there is no record or its time is unusable.
 */
export function sleepReasonLine(rec: SleepRecord | null | undefined, now: Date = new Date()): string | null {
  // A record already marked woken belongs to an earlier sleep: the reason
  // for this one is not known.
  if (!rec || rec.woke_at) return null;
  const t = new Date(rec.slept_at);
  if (Number.isNaN(t.getTime())) return null;
  const since = `Asleep since ${when(t, now)}`;
  switch (rec.reason) {
    case "memory_floor":
      return `${since} — ${freeMemory(rec)}`;
    case "memory_budget":
      return `${since} — ${chatsOverBudget(rec)}`;
    case "restart_low_memory":
      return `Asleep since the daemon restarted at ${when(t, now)} — not enough memory to wake every chat`;
    case "restart_legacy":
      return `Asleep since the daemon restarted at ${when(t, now)}`;
    case "user":
      return `${since} — you put it to sleep`;
    case "holder_upgrade":
      return `${since} — moving to the updated chat helper`;
    default:
      return since;
  }
}
