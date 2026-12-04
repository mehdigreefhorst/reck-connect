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

/** "600 MB" under a gigabyte, else "6.9 GB" / "6 GB". */
function size(mb: number): string {
  if (mb < 1024) return `${Math.round(mb)} MB`;
  const gb = Math.round((mb / 1024) * 10) / 10;
  return `${Number.isInteger(gb) ? gb.toFixed(0) : gb.toFixed(1)} GB`;
}

function freeMemory(rec: SleepRecord): string {
  const floor = rec.floor_percent ? ` (floor ${rec.floor_percent}%)` : "";
  if (rec.total_mb && rec.available_mb !== undefined) {
    return `free memory was ${Math.round((rec.available_mb / rec.total_mb) * 100)}%${floor}`;
  }
  return `free memory was low${floor}`;
}

function chatsOverBudget(rec: SleepRecord): string {
  if (!rec.chats_mb || !rec.budget_mb) return "chats used more memory than allowed";
  return `chats used ${size(rec.chats_mb)} (limit ${size(rec.budget_mb)})`;
}

/**
 * The line for a sleeping pane, e.g. "Asleep since 09:23 — free memory was
 * 18% (floor 25%)". Null when there is no record or its time is unusable.
 */
export function sleepReasonLine(rec: SleepRecord | null | undefined, now: Date = new Date()): string | null {
  if (!rec) return null;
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
    default:
      return since;
  }
}
