import { describe, expect, it } from "vitest";
import { sessionName } from "./names";

describe("sessionName", () => {
  it("names a work session after its day", () => {
    expect(sessionName(new Date(2026, 11, 6, 9, 30))).toBe("Session 6 Dec");
    expect(sessionName(new Date(2027, 0, 31, 23, 59))).toBe("Session 31 Jan");
  });
});
