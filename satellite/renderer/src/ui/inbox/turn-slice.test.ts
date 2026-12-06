import { describe, expect, it } from "vitest";
import type { ChatMessage, ChatSendCall } from "@proto/proto";
import { sentByOrchestrator, sliceTurn, turnWindow } from "./turn-slice";

// Chat X's transcript, as GET /chats/window returns it (see the daemon's
// chats/testdata/turn.jsonl): text messages with their times.
const transcript: ChatMessage[] = [
  { role: "user", text: "An older prompt", at: "2026-12-06T09:50:00Z" },
  { role: "assistant", text: "An older answer", at: "2026-12-06T09:50:05Z" },
  { role: "user", text: "Fix the login timeout", at: "2026-12-06T10:00:01Z" },
  { role: "assistant", text: "Looking at the session code.", at: "2026-12-06T10:00:03Z" },
  { role: "user", text: "<local-command-stdout>ok</local-command-stdout>", at: "2026-12-06T10:00:30Z" },
  { role: "assistant", text: "Fixed: the timeout is now 30 minutes.", at: "2026-12-06T10:03:00Z" },
  { role: "user", text: "A later prompt", at: "2026-12-06T10:10:00Z" },
  { role: "assistant", text: "A later answer", at: "2026-12-06T10:10:05Z" },
];

describe("sliceTurn", () => {
  it("with turn_at: the user entry at or just after it, then every answer up to the report, last first", () => {
    const t = sliceTurn(transcript, { turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:04:00Z" });
    expect(t.sent?.text).toBe("Fix the login timeout");
    expect(t.reply.map((m) => m.text)).toEqual(["Fixed: the timeout is now 30 minutes.", "Looking at the session code."]);
  });

  it("with turn_at a moment after the entry was written, the entry still counts", () => {
    const t = sliceTurn(transcript, { turnAt: "2026-12-06T10:00:02Z", at: "2026-12-06T10:04:00Z" });
    expect(t.sent?.text).toBe("Fix the login timeout");
  });

  it("without turn_at: the last real user entry before the report", () => {
    const t = sliceTurn(transcript, { at: "2026-12-06T10:04:00Z" });
    expect(t.sent?.text).toBe("Fix the login timeout");
    expect(t.reply).toHaveLength(2);
    const later = sliceTurn(transcript, { at: "2026-12-06T10:11:00Z" });
    expect(later.sent?.text).toBe("A later prompt");
    expect(later.reply.map((m) => m.text)).toEqual(["A later answer"]);
  });

  it("the reply stops at the next prompt, even when the report came later", () => {
    const t = sliceTurn(transcript, { turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:12:00Z" });
    expect(t.sent?.text).toBe("Fix the login timeout");
    expect(t.reply.map((m) => m.text)).toEqual(["Fixed: the timeout is now 30 minutes.", "Looking at the session code."]);
  });

  it("an answer stamped a little after the report (X's clock ahead) still counts", () => {
    const t = sliceTurn(transcript, { turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:02:50Z" });
    expect(t.reply.map((m) => m.text)).toContain("Fixed: the timeout is now 30 minutes.");
    expect(turnWindow({ turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:02:50Z" }).until).toBe("2026-12-06T10:03:20Z");
  });

  it("with turn_at but no prompt from then on, it shows none rather than an earlier turn's", () => {
    const t = sliceTurn(transcript.slice(0, 2), { turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:04:00Z" });
    expect(t).toEqual({ sent: null, reply: [] });
  });

  it("skips entries that are not a person's prompt", () => {
    const noise: ChatMessage[] = [
      { role: "user", text: "Real prompt", at: "2026-12-06T10:00:00Z" },
      { role: "user", text: "<command-name>/clear</command-name>", at: "2026-12-06T10:00:01Z" },
      { role: "user", text: "[reck inbox] inb-1 · 1 new: 1 direct.", at: "2026-12-06T10:00:02Z" },
      { role: "user", text: "[Request interrupted by user]", at: "2026-12-06T10:00:03Z" },
      { role: "assistant", text: "Answer", at: "2026-12-06T10:00:04Z" },
    ];
    expect(sliceTurn(noise, { at: "2026-12-06T10:01:00Z" }).sent?.text).toBe("Real prompt");
  });

  it("nothing before the report: no Sent, no Reply", () => {
    expect(sliceTurn(transcript, { at: "2026-12-06T09:00:00Z" })).toEqual({ sent: null, reply: [] });
    expect(sliceTurn([], { turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:04:00Z" })).toEqual({ sent: null, reply: [] });
  });
});

describe("turnWindow", () => {
  it("asks from just before the turn, or a day back without one, up to 30 s past the report", () => {
    expect(turnWindow({ turnAt: "2026-12-06T10:00:00Z", at: "2026-12-06T10:04:00Z" })).toEqual({
      since: "2026-12-06T09:59:00Z",
      until: "2026-12-06T10:04:30Z",
    });
    expect(turnWindow({ at: "2026-12-06T10:04:00Z" })).toEqual({
      since: "2026-12-05T10:04:00Z",
      until: "2026-12-06T10:04:30Z",
    });
  });
});

describe("sentByOrchestrator", () => {
  const sends: ChatSendCall[] = [
    { chat: "station|web|s:x", text: "Fix the login timeout", at: "2026-12-06T09:59:58Z" },
    { chat: "station|web|s:y", text: "Something else", at: "2026-12-06T10:00:00Z" },
  ];
  it("is a send_message call to that chat at about the time of the entry", () => {
    expect(sentByOrchestrator(sends, ["station|web|s:x"], "2026-12-06T10:00:01Z")).toBe(true);
    // A send made mid-turn arrives at the chat's next pause: minutes later.
    expect(sentByOrchestrator(sends, ["station|web|s:x"], "2026-12-06T10:06:00Z")).toBe(true);
  });
  it("is not a call to another chat, nor one long before or after", () => {
    expect(sentByOrchestrator(sends, ["station|web|s:z"], "2026-12-06T10:00:01Z")).toBe(false);
    expect(sentByOrchestrator(sends, ["station|web|s:x"], "2026-12-06T11:00:00Z")).toBe(false);
    expect(sentByOrchestrator(sends, ["station|web|s:x"], "2026-12-06T09:58:00Z")).toBe(false);
  });
});
