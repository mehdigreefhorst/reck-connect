// A small pop-up that asks for one name, in the app's dialog style.
// Resolves the trimmed name, or null when cancelled (Cancel, Escape, a
// click outside). An empty name is not accepted.

export interface NamePromptOpts {
  title: string;
  confirmLabel: string;
  /** Shown under the title. */
  hint?: string;
  placeholder?: string;
  initial?: string;
  maxLength?: number;
}

export interface NameAndNotesOpts extends NamePromptOpts {
  /** Label of the notes box under the name. */
  notesLabel: string;
  notesPlaceholder?: string;
  notesMaxLength?: number;
}

export interface NameAndNotes {
  name: string;
  /** Trimmed; "" when left empty. */
  notes: string;
}

export async function promptForName(opts: NamePromptOpts): Promise<string | null> {
  const got = await openPrompt(opts, null);
  return got?.name ?? null;
}

/** The same pop-up with a notes box under the name. Enter in the notes is a new line. */
export function promptForNameAndNotes(opts: NameAndNotesOpts): Promise<NameAndNotes | null> {
  return openPrompt(opts, opts);
}

function notesBox(o: NameAndNotesOpts): { label: HTMLLabelElement; area: HTMLTextAreaElement } {
  const area = document.createElement("textarea");
  area.className = "form-input";
  area.rows = 5;
  area.style.width = "100%";
  area.style.resize = "vertical";
  if (o.notesPlaceholder) area.placeholder = o.notesPlaceholder;
  if (o.notesMaxLength) area.maxLength = o.notesMaxLength;
  const label = document.createElement("label");
  label.className = "name-prompt-hint";
  label.textContent = o.notesLabel;
  label.appendChild(area);
  return { label, area };
}

function openPrompt(opts: NamePromptOpts, withNotes: NameAndNotesOpts | null): Promise<NameAndNotes | null> {
  return new Promise((resolve) => {
    const overlay = document.createElement("div");
    overlay.className = "new-pane-dialog";
    const card = document.createElement("div");
    card.className = "options name-prompt";
    card.setAttribute("role", "dialog");
    card.setAttribute("aria-label", opts.title);
    card.style.maxWidth = "380px";

    const title = document.createElement("div");
    title.className = "dialog-title";
    title.textContent = opts.title;
    const body = document.createElement("div");
    body.className = "dialog-body";
    if (opts.hint) {
      const hint = document.createElement("p");
      hint.className = "name-prompt-hint";
      hint.textContent = opts.hint;
      body.appendChild(hint);
    }
    const input = document.createElement("input");
    input.type = "text";
    input.className = "form-input";
    input.autocomplete = "off";
    input.spellcheck = false;
    input.value = opts.initial ?? "";
    if (opts.placeholder) input.placeholder = opts.placeholder;
    if (opts.maxLength) input.maxLength = opts.maxLength;
    input.style.width = "100%";
    const error = document.createElement("p");
    error.className = "name-prompt-error";
    body.append(input, error);
    const notes = withNotes ? notesBox(withNotes) : null;
    if (notes) {
      card.style.maxWidth = "460px";
      body.appendChild(notes.label);
    }

    const buttons = document.createElement("div");
    buttons.className = "dialog-buttons";
    const cancel = document.createElement("button");
    cancel.type = "button";
    cancel.dataset.action = "cancel";
    cancel.textContent = "Cancel";
    const confirm = document.createElement("button");
    confirm.type = "button";
    confirm.className = "primary";
    confirm.dataset.action = "confirm";
    confirm.textContent = opts.confirmLabel;
    buttons.append(cancel, confirm);

    card.append(title, body, buttons);
    overlay.appendChild(card);
    document.body.appendChild(overlay);

    const finish = (value: NameAndNotes | null): void => {
      overlay.remove();
      window.removeEventListener("keydown", onKey, true);
      resolve(value);
    };
    const commit = (): void => {
      const name = input.value.trim();
      if (!name) {
        error.textContent = "Give it a name.";
        input.focus();
        return;
      }
      finish({ name, notes: notes?.area.value.trim() ?? "" });
    };
    const onKey = (e: KeyboardEvent): void => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        finish(null);
      } else if (e.key === "Enter" && e.target !== notes?.area) {
        e.preventDefault();
        e.stopPropagation();
        commit();
      }
    };
    window.addEventListener("keydown", onKey, true);
    overlay.addEventListener("click", (e) => {
      if (e.target === overlay) finish(null);
    });
    cancel.addEventListener("click", () => finish(null));
    confirm.addEventListener("click", commit);
    input.focus();
    input.select();
  });
}
