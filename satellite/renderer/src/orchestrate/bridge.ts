// The orchestrator runs on one daemon and must also reach the chats on
// the other. The two daemons cannot reach each other, but this satellite
// talks to both: the home daemon asks it, over the orchestrator channel,
// to run one of a fixed list of operations against the other daemon, and
// it relays that daemon's chat reports back.

import { HttpError, type ApiClient } from "@client-core/api/client";
import {
  ORCH_BRIDGE_OPS,
  type ChatAnswer,
  type ChatReport,
  type ChatStart,
  type ChatState,
  type OrchBridgeOp,
  type OrchBridgeRequest,
  type OrchBridgeResponse,
} from "@proto/proto";

export type BridgeApi = Pick<
  ApiClient,
  | "listChats"
  | "searchChats"
  | "readChat"
  | "listProjects"
  | "openChat"
  | "resumeChat"
  | "deletePane"
  | "sendChat"
  | "unarchiveProject"
  | "answerQuestion"
  | "setChatModel"
>;

/**
 * How long a bridged call that can be slow may take. Sending waits up to
 * twelve seconds for an agent that is still starting, and search reads
 * transcripts, so the client's usual five seconds would report a failure
 * for a message that is then delivered anyway. The home daemon gives a
 * bridged operation fifteen seconds; this stays inside that.
 */
export const BRIDGE_CALL_TIMEOUT_MS = 14_000;
const SLOW = { timeoutMs: BRIDGE_CALL_TIMEOUT_MS };

class InvalidArgs extends Error {}

/** The optional "start" of pane.create; the daemon checks the values. */
function optStart(a: Args): ChatStart | undefined {
  const v = a.start;
  if (v === undefined) return undefined;
  if (typeof v !== "object" || v === null || Array.isArray(v)) throw new InvalidArgs("start");
  const s = v as Args;
  const out: Record<string, string> = {};
  for (const key of ["model", "effort", "remote_control"]) {
    const field = optStr(s, key);
    if (field) out[key] = field;
  }
  return out as ChatStart;
}

type Args = Record<string, unknown>;

function str(a: Args, key: string): string {
  const v = a[key];
  if (typeof v !== "string" || v.length === 0) throw new InvalidArgs(key);
  return v;
}
function optStr(a: Args, key: string): string | undefined {
  const v = a[key];
  if (v === undefined || v === null || v === "") return undefined;
  if (typeof v !== "string") throw new InvalidArgs(key);
  return v;
}
function num(a: Args, key: string): number {
  const v = a[key];
  if (typeof v !== "number" || !Number.isFinite(v)) throw new InvalidArgs(key);
  return v;
}
function bool(a: Args, key: string): boolean {
  const v = a[key];
  if (typeof v !== "boolean") throw new InvalidArgs(key);
  return v;
}
const CHAT_STATES: ReadonlySet<string> = new Set<ChatState>(["running", "asleep", "closed"]);
function states(a: Args): ChatState[] | undefined {
  const v = a.states;
  if (v === undefined || v === null) return undefined;
  if (!Array.isArray(v) || !v.every((s) => typeof s === "string" && CHAT_STATES.has(s))) {
    throw new InvalidArgs("states");
  }
  return v as ChatState[];
}

/** A question's answers: one per question, options as strings or free text. */
function answerList(a: Args): ChatAnswer[] {
  const v = a.answers;
  if (!Array.isArray(v) || v.length === 0) throw new InvalidArgs("answers");
  return v.map((x): ChatAnswer => {
    if (typeof x !== "object" || x === null || Array.isArray(x)) throw new InvalidArgs("answers");
    const { options, other } = x as { options?: unknown; other?: unknown };
    const out: ChatAnswer = {};
    if (options !== undefined) {
      if (!Array.isArray(options) || !options.every((o) => typeof o === "string")) throw new InvalidArgs("answers");
      out.options = options as string[];
    }
    if (other !== undefined) {
      if (typeof other !== "string") throw new InvalidArgs("answers");
      out.other = other;
    }
    return out;
  });
}

/** Who answers or sends, checked against the daemon's id formats. */
function sender(a: Args): { orchestrator?: string; orchestrator_machine?: string } {
  const orchestrator = optStr(a, "orchestrator");
  if (orchestrator !== undefined && !ORCH_ID.test(orchestrator)) throw new InvalidArgs("orchestrator");
  const machine = optStr(a, "orchestrator_machine");
  if (machine !== undefined && !MACHINE_ID.test(machine)) throw new InvalidArgs("orchestrator_machine");
  return { ...(orchestrator ? { orchestrator } : {}), ...(machine ? { orchestrator_machine: machine } : {}) };
}

/** The projects a search is narrowed to: absent, or a list of ids. */
function projectList(a: Args): string[] | undefined {
  const v = a.projects;
  if (v === undefined || v === null) return undefined;
  if (!Array.isArray(v) || !v.every((s) => typeof s === "string" && s.length > 0)) throw new InvalidArgs("projects");
  return v as string[];
}

/** A daemon's machine id: "station" or "local:" and 8 hex. */
const MACHINE_ID = /^(station(:[a-z0-9][a-z0-9-]{0,31})?|local:[0-9a-f]{8})$/;
/** An orchestrator id as the daemon makes them ("main" or "o-" and 8 hex). */
const ORCH_ID = /^(main|o-[0-9a-f]{8})$/;

// One entry per operation the daemon may ask for. Nothing outside this
// table can be run, whatever the request says.
const OPS: { [K in OrchBridgeOp]: (api: BridgeApi, a: Args) => Promise<unknown> } = {
  "chats.list": (api, a) =>
    api.listChats({ projectId: optStr(a, "project_id"), states: states(a), awake: a.awake_only === true }),
  "chats.search": (api, a) => {
    const projects = projectList(a);
    return api.searchChats(str(a, "q"), { limit: num(a, "limit"), ...(projects ? { projects } : {}), ...SLOW });
  },
  "chats.read": (api, a) => api.readChat(str(a, "chat_id"), num(a, "messages"), SLOW),
  "projects.list": (api) => api.listProjects(),
  "pane.create": (api, a) => {
    const name = optStr(a, "name");
    const start = optStart(a);
    return api.openChat(str(a, "project_id"), { ...(name ? { name } : {}), ...(start ? { start } : {}), ...SLOW });
  },
  "pane.resume": (api, a) => api.resumeChat(str(a, "chat_id"), SLOW),
  "pane.close": async (api, a) => {
    await api.deletePane(str(a, "project_id"), str(a, "pane_id"));
    return {};
  },
  "pane.input": (api, a) => {
    const orchestrator = optStr(a, "orchestrator");
    if (orchestrator !== undefined && !ORCH_ID.test(orchestrator)) throw new InvalidArgs("orchestrator");
    const orchestratorMachine = optStr(a, "orchestrator_machine");
    if (orchestratorMachine !== undefined && !MACHINE_ID.test(orchestratorMachine)) {
      throw new InvalidArgs("orchestrator_machine");
    }
    return api.sendChat(str(a, "chat_id"), str(a, "text"), {
      ...SLOW,
      ...(orchestrator ? { orchestrator } : {}),
      ...(orchestratorMachine ? { orchestratorMachine } : {}),
    });
  },
  "project.unarchive": async (api, a) => {
    await api.unarchiveProject(str(a, "project_id"));
    return {};
  },
  "question.answer": (api, a) =>
    api.answerQuestion(
      { chat_id: str(a, "chat_id"), question_id: str(a, "question_id"), answers: answerList(a), ...sender(a) },
      SLOW,
    ),
  "chat.model": (api, a) => {
    const model = optStr(a, "model");
    const effort = optStr(a, "effort");
    const anyway = a.anyway === undefined ? false : bool(a, "anyway");
    return api.setChatModel(
      { chat_id: str(a, "chat_id"), ...(model ? { model } : {}), ...(effort ? { effort } : {}), ...(anyway ? { anyway } : {}) },
      SLOW,
    );
  },
};

const ALLOWED: ReadonlySet<string> = new Set(ORCH_BRIDGE_OPS);

function errorText(e: unknown): string {
  // A daemon refusal carries the sentence the orchestrator should read.
  if (e instanceof HttpError && e.body.trim() !== "") return e.body.trim();
  return e instanceof Error ? e.message : String(e);
}

/**
 * Run one bridge request against the other daemon. `other` is null when
 * this satellite has no second daemon enabled.
 */
export async function handleBridge(
  req: OrchBridgeRequest,
  other: BridgeApi | null,
): Promise<OrchBridgeResponse> {
  const fail = (error: string): OrchBridgeResponse => ({
    type: "bridge_response",
    id: req.id,
    ok: false,
    error,
  });
  if (!ALLOWED.has(req.op)) return fail("operation not allowed");
  if (!other) return fail("machine not connected");
  const args = req.args;
  if (args === null || typeof args !== "object" || Array.isArray(args)) {
    return fail("invalid arguments");
  }
  try {
    const result = await OPS[req.op as OrchBridgeOp](other, args as Args);
    return { type: "bridge_response", id: req.id, ok: true, result };
  } catch (e) {
    if (e instanceof InvalidArgs) return fail("invalid arguments");
    return fail(errorText(e));
  }
}

/**
 * Forwards the other daemon's chat reports to the home daemon, each once.
 * Reports that already existed when the satellite started are not sent.
 */
export class ReportRelay {
  private epoch: string | null = null;
  private cursor = 0;
  private busy = false;

  constructor(
    private readonly other: Pick<ApiClient, "chatReports">,
    /** Returns false when the reports could not be handed over. */
    private readonly send: (reports: ChatReport[]) => boolean,
  ) {}

  async tick(): Promise<void> {
    if (this.busy) return;
    this.busy = true;
    try {
      let res = await this.other.chatReports(this.cursor);
      if (this.epoch === null) {
        // First contact: everything listed is old news.
        this.epoch = res.epoch;
        this.cursor = maxSeq(res.reports, this.cursor);
        return;
      }
      if (res.epoch !== this.epoch) {
        // The daemon restarted: its numbering began again.
        this.epoch = res.epoch;
        this.cursor = 0;
        res = await this.other.chatReports(0);
      }
      if (res.reports.length === 0) return;
      if (this.send(res.reports)) this.cursor = maxSeq(res.reports, this.cursor);
    } catch {
      // The daemon did not answer; the next tick asks again from the same place.
    } finally {
      this.busy = false;
    }
  }
}

function maxSeq(reports: ChatReport[], floor: number): number {
  return reports.reduce((m, r) => Math.max(m, r.seq), floor);
}
