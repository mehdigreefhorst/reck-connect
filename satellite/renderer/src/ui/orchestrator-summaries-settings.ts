// The "Summaries and reports" group of the Orchestrator settings section:
// the limits of chat summaries and reports (docs/concepts/summaries.md).
// They live on the home daemon, are saved with the section's Save, and
// apply at once (the daemon reads them on every tick).

import type { SettingRange, SummariesSettings } from "@proto/proto";

type NumberKey = Exclude<keyof SummariesSettings, "enabled" | "real_file_edit">;

const NUMBERS: ReadonlyArray<{ key: NumberKey; label: string; unit: string }> = [
  { key: "report_quiet_seconds", label: "Report an orchestrator turn after", unit: "seconds of quiet" },
  { key: "settle_quiet_minutes", label: "Summarise a quiet chat after", unit: "minutes" },
  { key: "settle_cap_minutes", label: "At most one such summary per chat every", unit: "minutes" },
  { key: "real_tool_calls", label: "Real work: at least", unit: "tool calls" },
  { key: "real_reply_chars", label: "or a reply of at least", unit: "characters" },
  { key: "summary_words", label: "Summary length, at most", unit: "words" },
  { key: "fork_timeout_seconds", label: "Give up on a summary after", unit: "seconds" },
  { key: "max_forks", label: "Summaries written at once, at most", unit: "" },
];

export interface SummariesGroup {
  /** Show the daemon's values; hides the group when it has none. */
  show(values: SummariesSettings | undefined, ranges: Record<string, SettingRange> | undefined): void;
  /** The group's values, `undefined` when hidden, or an error message. */
  read(): SummariesSettings | undefined | string;
  /** Whether the form differs from the last values shown. */
  isDirty(): boolean;
  controls: HTMLInputElement[];
}

/** Build the group inside `root` (initially hidden). */
export function mountSummariesGroup(root: HTMLElement): SummariesGroup {
  const group = document.createElement("fieldset");
  group.className = "orch-summaries";
  group.hidden = true;
  const legend = document.createElement("legend");
  legend.textContent = "Summaries and reports";
  group.appendChild(legend);

  const hint = document.createElement("p");
  hint.className = "orch-settings-hint";
  hint.textContent =
    "A chat writes its own summary in a short fork that reads it from the prompt cache. These limits apply at once, without a restart.";
  group.appendChild(hint);

  const checkbox = (key: "enabled" | "real_file_edit", text: string): HTMLInputElement => {
    const label = document.createElement("label");
    label.className = "orch-settings-toggle";
    const input = document.createElement("input");
    input.type = "checkbox";
    input.dataset.summaries = key;
    label.append(input, ` ${text}`);
    group.appendChild(label);
    return input;
  };
  const enabled = checkbox("enabled", "Write summaries automatically (off: reports quote the last reply)");

  const numbers = new Map<NumberKey, HTMLInputElement>();
  const addNumber = ({ key, label, unit }: (typeof NUMBERS)[number]) => {
    const row = document.createElement("label");
    row.className = "orch-summaries-row";
    const input = document.createElement("input");
    input.type = "number";
    input.step = "1";
    input.className = "form-input orch-summaries-number";
    input.dataset.summaries = key;
    const unitEl = document.createElement("span");
    unitEl.textContent = unit;
    row.append(`${label} `, input, unitEl);
    group.appendChild(row);
    numbers.set(key, input);
  };
  NUMBERS.slice(0, 5).forEach(addNumber);
  const fileEdit = checkbox("real_file_edit", "Any file edit counts as real work");
  NUMBERS.slice(5).forEach(addNumber);
  root.appendChild(group);

  let shown: SummariesSettings | undefined;
  let ranges: Record<string, SettingRange> = {};

  const read = (): SummariesSettings | undefined | string => {
    if (!shown) return undefined;
    const out: SummariesSettings = { ...shown, enabled: enabled.checked, real_file_edit: fileEdit.checked };
    for (const { key, label, unit } of NUMBERS) {
      const raw = numbers.get(key)!.value.trim();
      const n = Number(raw);
      const r = ranges[key];
      const name = `${label} … ${unit}`.trim();
      if (raw === "" || !Number.isInteger(n)) return `${name}: enter a whole number.`;
      if (r && (n < r.min || n > r.max)) return `${name}: must be between ${r.min} and ${r.max}.`;
      out[key] = n;
    }
    return out;
  };

  return {
    controls: [enabled, fileEdit, ...numbers.values()],
    show(values, rs) {
      shown = values ? { ...values } : undefined;
      ranges = rs ?? {};
      group.hidden = !values;
      if (!values) return;
      enabled.checked = values.enabled;
      fileEdit.checked = values.real_file_edit;
      for (const [key, input] of numbers) {
        input.value = String(values[key]);
        const r = ranges[key];
        if (r) {
          input.min = String(r.min);
          input.max = String(r.max);
        }
      }
    },
    read,
    isDirty() {
      const now = read();
      if (!shown) return false;
      if (typeof now === "string") return true;
      return JSON.stringify(now) !== JSON.stringify(shown);
    },
  };
}
