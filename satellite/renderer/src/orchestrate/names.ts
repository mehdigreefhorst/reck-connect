// An orchestrator's name, as the daemon accepts it: 1 to 40 characters
// once trimmed. The daemon also refuses control and invisible characters
// and says so; the app only trims and checks the length first.

/** Same limit as the daemon's. */
export const ORCHESTRATOR_NAME_MAX_CHARS = 40;

/** The name to send, or null when it cannot be one. */
export function cleanOrchestratorName(raw: string): string | null {
  const name = raw.trim();
  if (name === "" || [...name].length > ORCHESTRATOR_NAME_MAX_CHARS) return null;
  return name;
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/** The name a new work-session orchestrator starts with: "Session 6 Dec" (#283). */
export function sessionName(day: Date): string {
  return `Session ${day.getDate()} ${MONTHS[day.getMonth()]}`;
}

/** Same limit as the daemon's for an orchestrator's notes. */
export const ORCHESTRATOR_NOTES_MAX_CHARS = 8000;
