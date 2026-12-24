import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { ApiClient, HttpContentTypeError } from "./client";

describe("ApiClient", () => {
  let origFetch: typeof fetch;

  beforeEach(() => {
    origFetch = global.fetch;
  });
  afterEach(() => {
    global.fetch = origFetch;
  });

  it("attaches bearer token when present", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315", token: "sek" });
    let capturedHeaders: Record<string, string> = {};
    global.fetch = vi.fn(async (_u, init) => {
      capturedHeaders = (init?.headers as Record<string, string>) ?? {};
      return new Response(JSON.stringify({ status: "ok", version: "1", uptime_sec: 0 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.health();
    expect(capturedHeaders["Authorization"]).toBe("Bearer sek");
  });

  it("throws on non-2xx", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () => new Response("nope", { status: 500, statusText: "Server Error" }),
    ) as unknown as typeof fetch;
    await expect(c.health()).rejects.toThrow(/500/);
  });

  it("builds ws url without token in query string (bearer goes via subprotocol)", () => {
    const c = new ApiClient({ baseUrl: "http://host:7315", token: "abc" });
    expect(c.wsUrl("p1", "p_123")).toBe("ws://host:7315/ws/p1/p_123");
    // Belt-and-braces: the URL itself must never include the secret.
    // Query strings leak into access logs, devtools, referrers.
    expect(c.wsUrl("p1", "p_123")).not.toContain("token=");
    expect(c.wsUrl("p1", "p_123")).not.toContain("abc");
  });

  it("builds ws url without token when missing", () => {
    const c = new ApiClient({ baseUrl: "https://host:7315" });
    expect(c.wsUrl("p1", "p_123")).toBe("wss://host:7315/ws/p1/p_123");
  });

  it("wsSubprotocols returns reck-bearer.<token> when token is set", () => {
    const c = new ApiClient({ baseUrl: "http://host:7315", token: "abc" });
    expect(c.wsSubprotocols()).toEqual(["reck-bearer.abc"]);
  });

  it("wsSubprotocols returns empty array when token missing", () => {
    const c = new ApiClient({ baseUrl: "http://host:7315" });
    expect(c.wsSubprotocols()).toEqual([]);
  });

  it("GETs /dictation/providers for dictationProviders", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315", token: "sek" });
    let capturedUrl = "";
    global.fetch = vi.fn(async (u) => {
      capturedUrl = String(u);
      return new Response(
        JSON.stringify({
          providers: [
            { provider: "claude", available: true, uses_subscription: true },
            { provider: "codex", available: false, reason: "Run codex once.", uses_subscription: false },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;
    const out = await c.dictationProviders();
    expect(capturedUrl).toBe("http://x:7315/dictation/providers");
    expect(out.providers).toHaveLength(2);
    expect(out.providers[0].provider).toBe("claude");
    expect(out.providers[1].reason).toBe("Run codex once.");
  });

  it("builds the dictation stream ws url without the token", () => {
    const c = new ApiClient({ baseUrl: "http://host:7315", token: "abc" });
    const url = c.dictationStreamUrl("claude", 16000, "auto");
    expect(url).toBe(
      "ws://host:7315/dictation/stream?provider=claude&sample_rate=16000&language=auto",
    );
    expect(url).not.toContain("abc");
  });

  it("POSTs to /projects for createProject", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "", method: "", body: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = {
        url: String(u),
        method: String(init?.method ?? "GET"),
        body: String(init?.body ?? ""),
      };
      return new Response(
        JSON.stringify({
          project: { id: "foo", name: "Foo", cwd: "/", stoplight: "gray", pane_count: 0 },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;
    const resp = await c.createProject({ name: "Foo", cwd: "/" });
    expect(captured.url).toBe("http://x:7315/projects");
    expect(captured.method).toBe("POST");
    expect(JSON.parse(captured.body)).toEqual({ name: "Foo", cwd: "/" });
    expect(resp.project.id).toBe("foo");
  });

  it("createProject accepts name-only body (no cwd)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "", method: "", body: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = {
        url: String(u),
        method: String(init?.method ?? "GET"),
        body: String(init?.body ?? ""),
      };
      return new Response(
        JSON.stringify({
          project: {
            id: "demo",
            name: "Demo",
            cwd: "/Users/reck-connect/projects/demo",
            stoplight: "gray",
            pane_count: 0,
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;
    const resp = await c.createProject({ name: "Demo" });
    expect(captured.url).toBe("http://x:7315/projects");
    expect(captured.method).toBe("POST");
    expect(JSON.parse(captured.body)).toEqual({ name: "Demo" });
    expect(resp.project.id).toBe("demo");
  });

  it("DELETEs /projects/:id for deleteProject", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "", method: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = { url: String(u), method: String(init?.method ?? "GET") };
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.deleteProject("foo");
    expect(captured.url).toBe("http://x:7315/projects/foo");
    expect(captured.method).toBe("DELETE");
  });

  it("GETs /projects/:id/sessions for listSessions", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "", method: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = { url: String(u), method: String(init?.method ?? "GET") };
      return new Response(JSON.stringify({ sessions: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.listSessions("foo");
    expect(captured.url).toBe("http://x:7315/projects/foo/sessions");
    expect(captured.method).toBe("GET");
  });

  it("GETs the transcript with offset and parses tail headers", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315", token: "sek" });
    let captured = { url: "", method: "", auth: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = {
        url: String(u),
        method: String(init?.method ?? "GET"),
        auth: ((init?.headers as Record<string, string>) ?? {})["Authorization"] ?? "",
      };
      return new Response('{"type":"user"}\n', {
        status: 200,
        headers: {
          "Content-Type": "application/x-ndjson",
          "X-Reck-Transcript-Offset": "1234",
          "X-Reck-Transcript-More": "1",
        },
      });
    }) as unknown as typeof fetch;
    const resp = await c.getTranscript("foo", "sid-1", 42);
    expect(captured.url).toBe(
      "http://x:7315/projects/foo/sessions/sid-1/transcript?offset=42",
    );
    expect(captured.method).toBe("GET");
    expect(captured.auth).toBe("Bearer sek");
    expect(resp).toEqual({ chunk: '{"type":"user"}\n', nextOffset: 1234, hasMore: true });
  });

  it("getTranscript defaults offset to 0 and hasMore to false", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "" };
    global.fetch = vi.fn(async (u) => {
      captured = { url: String(u) };
      return new Response("", {
        status: 200,
        headers: {
          "Content-Type": "application/x-ndjson",
          "X-Reck-Transcript-Offset": "0",
        },
      });
    }) as unknown as typeof fetch;
    const resp = await c.getTranscript("foo", "sid-1");
    expect(captured.url).toBe(
      "http://x:7315/projects/foo/sessions/sid-1/transcript?offset=0",
    );
    expect(resp).toEqual({ chunk: "", nextOffset: 0, hasMore: false });
  });

  it("getTranscript throws on non-2xx", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () => new Response("gone", { status: 404, statusText: "Not Found" }),
    ) as unknown as typeof fetch;
    await expect(c.getTranscript("foo", "sid-1")).rejects.toThrow(/404/);
  });

  it("getTranscript throws when the offset header is missing (intercepted response)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () =>
        new Response("<html>portal</html>", {
          status: 200,
          headers: { "Content-Type": "text/html" },
        }),
    ) as unknown as typeof fetch;
    await expect(c.getTranscript("foo", "sid-1")).rejects.toThrow(HttpContentTypeError);
  });

  it("getTranscript uses a generous timeout (not the 5s JSON default) for bulk chunks", async () => {
    // A 4MB transcript chunk over a station/Tailscale link can't arrive
    // in the 5s tuned for small JSON calls — that produced
    // 'TimeoutError: signal timed out' on large transcripts. Bulk
    // fetches get their own long default, overridable per call.
    const c = new ApiClient({ baseUrl: "http://x:7315", timeoutMs: 5000 });
    const spy = vi.spyOn(AbortSignal, "timeout");
    global.fetch = vi.fn(
      async () =>
        new Response("", {
          status: 200,
          headers: {
            "Content-Type": "application/x-ndjson",
            "X-Reck-Transcript-Offset": "0",
          },
        }),
    ) as unknown as typeof fetch;

    await c.getTranscript("foo", "sid-1");
    expect(spy).toHaveBeenLastCalledWith(60000);

    await c.getTranscript("foo", "sid-1", 0, 12345);
    expect(spy).toHaveBeenLastCalledWith(12345);
    spy.mockRestore();
  });

  it("getTranscript URL-encodes project and session ids", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "" };
    global.fetch = vi.fn(async (u) => {
      captured = { url: String(u) };
      return new Response("", {
        status: 200,
        headers: {
          "Content-Type": "application/x-ndjson",
          "X-Reck-Transcript-Offset": "0",
        },
      });
    }) as unknown as typeof fetch;
    await c.getTranscript("a/b", "s#1");
    expect(captured.url).toBe(
      "http://x:7315/projects/a%2Fb/sessions/s%231/transcript?offset=0",
    );
  });

  it("forwards resume_session_id on createPane when given", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let body = "";
    global.fetch = vi.fn(async (_u, init) => {
      body = String(init?.body ?? "");
      return new Response(JSON.stringify({ pane_id: "p_123" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.createPane("foo", "claude", { resumeSessionId: "abc-def" });
    expect(JSON.parse(body)).toEqual({ kind: "claude", resume_session_id: "abc-def" });
  });

  it("omits resume_session_id on createPane when not given", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let body = "";
    global.fetch = vi.fn(async (_u, init) => {
      body = String(init?.body ?? "");
      return new Response(JSON.stringify({ pane_id: "p_123" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.createPane("foo", "claude");
    expect(JSON.parse(body)).toEqual({ kind: "claude" });
  });

  it("forwards restore_slot_id on createPane when given (Scope B)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let body = "";
    global.fetch = vi.fn(async (_u, init) => {
      body = String(init?.body ?? "");
      return new Response(JSON.stringify({ pane_id: "p_abc" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.createPane("foo", "shell", { restoreSlotId: "slot-42" });
    expect(JSON.parse(body)).toEqual({ kind: "shell", restore_slot_id: "slot-42" });
  });

  it("forwards global_preamble on createPane when given", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let body = "";
    global.fetch = vi.fn(async (_u, init) => {
      body = String(init?.body ?? "");
      return new Response(JSON.stringify({ pane_id: "p_123" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.createPane("foo", "claude", { globalPreamble: "RECK_GLOBAL_RULE" });
    expect(JSON.parse(body)).toEqual({ kind: "claude", global_preamble: "RECK_GLOBAL_RULE" });
  });

  it("omits global_preamble on createPane when empty string (explicit opt-out)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let body = "";
    global.fetch = vi.fn(async (_u, init) => {
      body = String(init?.body ?? "");
      return new Response(JSON.stringify({ pane_id: "p_123" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.createPane("foo", "claude", { globalPreamble: "" });
    expect(JSON.parse(body)).toEqual({ kind: "claude" });
  });

  it("GETs /restore-candidates for restoreCandidates", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "", method: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = { url: String(u), method: String(init?.method ?? "GET") };
      return new Response(JSON.stringify({ candidates: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.restoreCandidates();
    // No kinds param when caller omits — post-review default stays
    // "legacy Claude-only" on the wire so old daemons behave too.
    expect(captured.url).toBe("http://x:7315/restore-candidates");
    expect(captured.method).toBe("GET");
  });

  it("appends ?kinds= when restoreCandidates is given kinds (Scope B)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let capturedUrl = "";
    global.fetch = vi.fn(async (u) => {
      capturedUrl = String(u);
      return new Response(JSON.stringify({ candidates: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.restoreCandidates(["claude", "shell"]);
    expect(capturedUrl).toBe("http://x:7315/restore-candidates?kinds=claude%2Cshell");
  });

  it("omits ?kinds= when the provided kinds list is empty", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let capturedUrl = "";
    global.fetch = vi.fn(async (u) => {
      capturedUrl = String(u);
      return new Response(JSON.stringify({ candidates: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.restoreCandidates([]);
    expect(capturedUrl).toBe("http://x:7315/restore-candidates");
  });

  // an earlier release content-type guard — before the fix, res.json() was called on
  // ANY 2xx body, which crashed with a raw SyntaxError when a proxy
  // returned HTML or a 204. Now a typed HttpContentTypeError propagates.

  it("rejects 2xx responses that lack application/json content-type", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () =>
        new Response("<html><body>portal login</body></html>", {
          status: 200,
          headers: { "Content-Type": "text/html" },
        }),
    ) as unknown as typeof fetch;
    await expect(c.health()).rejects.toBeInstanceOf(HttpContentTypeError);
  });

  it("rejects 2xx responses with no content-type header at all", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () => new Response("mystery body", { status: 200 }),
    ) as unknown as typeof fetch;
    await expect(c.health()).rejects.toBeInstanceOf(HttpContentTypeError);
  });

  it("accepts application/json with a charset parameter", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () =>
        new Response(JSON.stringify({ status: "ok", version: "1", uptime_sec: 0 }), {
          status: 200,
          headers: { "Content-Type": "application/json; charset=utf-8" },
        }),
    ) as unknown as typeof fetch;
    const res = await c.health();
    expect(res.status).toBe("ok");
  });

  it("treats 204 No Content as success without attempting to parse JSON", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () =>
        // Node's Response rejects a body on 204; use an empty body.
        new Response(null, { status: 204 }),
    ) as unknown as typeof fetch;
    // The typed return is null, which surfaces at the caller's field
    // access — but crucially NO SyntaxError bubbles out of res.json().
    const res = (await c.health()) as unknown as null;
    expect(res).toBeNull();
  });

  it("PUTs wholesale projects payload for putProjects (hybrid phase 9)", async () => {
    const c = new ApiClient({ baseUrl: "http://127.0.0.1:7315", token: "tok" });
    let captured = { url: "", method: "", body: "", auth: "" };
    global.fetch = vi.fn(async (u, init) => {
      const headers = (init?.headers as Record<string, string>) ?? {};
      captured = {
        url: String(u),
        method: String(init?.method ?? "GET"),
        body: String(init?.body ?? ""),
        auth: headers["Authorization"] ?? "",
      };
      return new Response(JSON.stringify({ ok: true, count: 2 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const resp = await c.putProjects([
      { id: "alpha", cwd: "/Users/me/reck/projects/alpha" },
      { id: "beta", cwd: "/Users/me/reck/projects/beta" },
    ]);
    expect(captured.url).toBe("http://127.0.0.1:7315/projects");
    expect(captured.method).toBe("PUT");
    expect(captured.auth).toBe("Bearer tok");
    expect(JSON.parse(captured.body)).toEqual({
      projects: [
        { id: "alpha", cwd: "/Users/me/reck/projects/alpha" },
        { id: "beta", cwd: "/Users/me/reck/projects/beta" },
      ],
    });
    expect(resp).toEqual({ ok: true, count: 2 });
  });

  it("putProjects with an empty list PUTs {projects: []} (wholesale clear)", async () => {
    const c = new ApiClient({ baseUrl: "http://127.0.0.1:7315" });
    let body = "";
    global.fetch = vi.fn(async (_u, init) => {
      body = String(init?.body ?? "");
      return new Response(JSON.stringify({ ok: true, count: 0 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.putProjects([]);
    expect(JSON.parse(body)).toEqual({ projects: [] });
  });

  it("POSTs session_ids for dismissSessions", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    let captured = { url: "", method: "", body: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = {
        url: String(u),
        method: String(init?.method ?? "GET"),
        body: String(init?.body ?? ""),
      };
      return new Response(JSON.stringify({ dismissed: 2 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    await c.dismissSessions("p1", ["a", "b"]);
    expect(captured.url).toBe("http://x:7315/projects/p1/sessions/dismiss");
    expect(captured.method).toBe("POST");
    expect(JSON.parse(captured.body)).toEqual({ session_ids: ["a", "b"] });
  });

  // pasteImage — phase 2 → phase 2. Sends raw
  // image bytes to /panes/:id/clipboard-image; returns true on 2xx,
  // false on any 5xx (NSPasteboard write failed in-daemon, or legacy
  // sidecar 503 mid-migration), throws on 4xx (caller bugs).
  it("pasteImage POSTs raw bytes with declared Content-Type", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315", token: "secret" });
    let captured = { url: "", method: "", ctype: "" };
    global.fetch = vi.fn(async (u, init) => {
      captured = {
        url: String(u),
        method: String(init?.method ?? "GET"),
        ctype: String((init?.headers as Record<string, string>)["Content-Type"] ?? ""),
      };
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const blob = new Blob([new Uint8Array([1, 2, 3])], { type: "image/png" });
    const ok = await c.pasteImage("p_abc", blob, "image/png");
    expect(ok).toBe(true);
    expect(captured.url).toBe("http://x:7315/panes/p_abc/clipboard-image");
    expect(captured.method).toBe("POST");
    expect(captured.ctype).toBe("image/png");
  });

  it("pasteImage returns false on 500 (NSPasteboard write failed)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () =>
        new Response("clipboard write: NSPasteboard rejected image/png payload", {
          status: 500,
        }),
    ) as unknown as typeof fetch;
    const blob = new Blob([new Uint8Array([0])], { type: "image/png" });
    const ok = await c.pasteImage("p_abc", blob, "image/png");
    expect(ok).toBe(false);
  });

  it("pasteImage returns false on legacy 503 (back-compat with mid-migration daemon)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () =>
        new Response(JSON.stringify({ ok: false, reason: "sidecar_socket_missing" }), {
          status: 503,
          headers: { "Content-Type": "application/json" },
        }),
    ) as unknown as typeof fetch;
    const blob = new Blob([new Uint8Array([0])], { type: "image/png" });
    const ok = await c.pasteImage("p_abc", blob, "image/png");
    expect(ok).toBe(false);
  });

  it("pasteImage throws on 4xx (caller bug — bad MIME, pane gone, oversize)", async () => {
    const c = new ApiClient({ baseUrl: "http://x:7315" });
    global.fetch = vi.fn(
      async () => new Response("pane not found", { status: 404, statusText: "Not Found" }),
    ) as unknown as typeof fetch;
    const blob = new Blob([new Uint8Array([0])], { type: "image/png" });
    await expect(c.pasteImage("p_abc", blob, "image/png")).rejects.toThrow(/404/);
  });

  // an earlier release — `getProject` autoSpawn opt-out. The default omits the
  // query param so the daemon's pre-existing new-project starter-pane UX
  // keeps working on primary-host calls; passing `autoSpawn: false`
  // surfaces `?autospawn=false`, which the daemon treats as "skip the
  // empty-project auto-spawn". Used by hybrid satellite to read pane
  // state from the secondary host without provoking a phantom spawn.
  describe("getProject autoSpawn opt-out ", () => {
    function projectDetailResponse() {
      return new Response(
        JSON.stringify({ id: "p1", name: "P1", cwd: "/", panes: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    it("default getProject does not append autospawn query param", async () => {
      const c = new ApiClient({ baseUrl: "http://x:7315" });
      let capturedUrl = "";
      global.fetch = vi.fn(async (u) => {
        capturedUrl = String(u);
        return projectDetailResponse();
      }) as unknown as typeof fetch;
      await c.getProject("p1");
      expect(capturedUrl).toBe("http://x:7315/projects/p1");
      expect(capturedUrl).not.toContain("autospawn");
    });

    it("autoSpawn=false appends ?autospawn=false to the URL", async () => {
      const c = new ApiClient({ baseUrl: "http://x:7315" });
      let capturedUrl = "";
      global.fetch = vi.fn(async (u) => {
        capturedUrl = String(u);
        return projectDetailResponse();
      }) as unknown as typeof fetch;
      await c.getProject("p1", { autoSpawn: false });
      expect(capturedUrl).toBe("http://x:7315/projects/p1?autospawn=false");
    });

    // Pin the contract (review L2): explicit `autoSpawn: true` should NOT
    // emit `?autospawn=true`. The daemon already defaults to true when
    // the param is omitted, so adding the redundant query string would
    // bloat request logs and — worse — expose callers to the strict
    // 400-on-malformed-value surface that the opt-out path needs.
    // Bare URL is the canonical "I want auto-spawn" wire shape.
    it("autoSpawn=true does NOT append the query param (relies on daemon default)", async () => {
      const c = new ApiClient({ baseUrl: "http://x:7315" });
      let capturedUrl = "";
      global.fetch = vi.fn(async (u) => {
        capturedUrl = String(u);
        return projectDetailResponse();
      }) as unknown as typeof fetch;
      await c.getProject("p1", { autoSpawn: true });
      expect(capturedUrl).toBe("http://x:7315/projects/p1");
      expect(capturedUrl).not.toContain("autospawn");
    });

    it("autoSpawn=false strips the option before passing init to fetch", async () => {
      // Belt-and-braces: if `autoSpawn` leaked into RequestInit, fetch
      // would silently ignore unknown keys but typed callers might
      // construct a polluted init. Verify we hand a clean init off.
      const c = new ApiClient({ baseUrl: "http://x:7315" });
      let capturedInitKeys: string[] = [];
      global.fetch = vi.fn(async (_u, init) => {
        capturedInitKeys = init ? Object.keys(init) : [];
        return projectDetailResponse();
      }) as unknown as typeof fetch;
      const ctrl = new AbortController();
      await c.getProject("p1", { autoSpawn: false, signal: ctrl.signal });
      expect(capturedInitKeys).not.toContain("autoSpawn");
      expect(capturedInitKeys).toContain("signal");
    });

    it("autoSpawn=true also strips the option before passing init to fetch", async () => {
      // Symmetric strip: autoSpawn is our private extension, never a
      // valid RequestInit key. Pass it through `true` and confirm fetch
      // doesn't see it either.
      const c = new ApiClient({ baseUrl: "http://x:7315" });
      let capturedInitKeys: string[] = [];
      global.fetch = vi.fn(async (_u, init) => {
        capturedInitKeys = init ? Object.keys(init) : [];
        return projectDetailResponse();
      }) as unknown as typeof fetch;
      const ctrl = new AbortController();
      await c.getProject("p1", { autoSpawn: true, signal: ctrl.signal });
      expect(capturedInitKeys).not.toContain("autoSpawn");
      expect(capturedInitKeys).toContain("signal");
    });
  });

  describe("setPaneKeepAwake", () => {
    it("posts the flag to the pane's keep-awake route", async () => {
      const c = new ApiClient({ baseUrl: "http://x:7315" });
      let capturedUrl = "";
      let capturedInit: RequestInit | undefined;
      global.fetch = vi.fn(async (u, init) => {
        capturedUrl = String(u);
        capturedInit = init;
        return new Response(JSON.stringify({ keep_awake: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }) as unknown as typeof fetch;
      const res = await c.setPaneKeepAwake("p 1", "p_1", true);
      expect(capturedUrl).toBe("http://x:7315/projects/p%201/panes/p_1/keep-awake");
      expect(capturedInit?.method).toBe("POST");
      expect(JSON.parse(String(capturedInit?.body))).toEqual({ keep_awake: true });
      expect(res).toEqual({ keep_awake: true });
    });
  });

  describe("hibernation", () => {
    function capture(body: unknown, status = 200) {
      const calls: { url: string; init?: RequestInit }[] = [];
      global.fetch = vi.fn(async (u, init) => {
        calls.push({ url: String(u), init });
        return new Response(body === null ? null : JSON.stringify(body), {
          status,
          headers: { "Content-Type": "application/json" },
        });
      }) as unknown as typeof fetch;
      return calls;
    }

    it("reads the station's hibernation setting", async () => {
      const calls = capture({ enabled: false, available: true, after_seconds: 4500 });
      const res = await new ApiClient({ baseUrl: "http://x:7315" }).getHibernationSettings();
      expect(calls[0].url).toBe("http://x:7315/settings/hibernation");
      expect(res).toEqual({ enabled: false, available: true, after_seconds: 4500 });
    });

    it("switches hibernation on with a PUT", async () => {
      const calls = capture({ enabled: true, available: true, after_seconds: 4500 });
      const res = await new ApiClient({ baseUrl: "http://x:7315" }).setHibernationEnabled(true);
      expect(calls[0].init?.method).toBe("PUT");
      expect(JSON.parse(String(calls[0].init?.body))).toEqual({ enabled: true });
      expect(res.enabled).toBe(true);
    });

    it("changes only the hibernation fields given", async () => {
      const calls = capture({ enabled: true, available: true, after_seconds: 4500, floor_percent: 30, budget_mb: 0 });
      const res = await new ApiClient({ baseUrl: "http://x:7315" }).updateHibernationSettings({ floor_percent: 30 });
      expect(calls[0].url).toBe("http://x:7315/settings/hibernation");
      expect(calls[0].init?.method).toBe("PUT");
      expect(JSON.parse(String(calls[0].init?.body))).toEqual({ floor_percent: 30 });
      expect(res.floor_percent).toBe(30);
    });

    it("answers a Continue offer with a POST, and drops it with a DELETE", async () => {
      const calls = capture({ queued: false }, 200);
      const api = new ApiClient({ baseUrl: "http://x:7315" });
      expect(await api.continuePane("p 1", "p_1")).toEqual({ queued: false });
      expect(calls[0].url).toBe("http://x:7315/projects/p%201/panes/p_1/continue");
      expect(calls[0].init?.method).toBe("POST");
      // Longer than the 5 s default: the daemon waits for the agent first.
      expect(calls[0].init?.signal).toBeDefined();
      capture(null, 204);
      await api.dismissContinue("p 1", "p_1");
    });

    it("wakes a pane with a POST and no body", async () => {
      const calls = capture(null, 204);
      await new ApiClient({ baseUrl: "http://x:7315" }).wakePane("p 1", "p_1");
      expect(calls[0].url).toBe("http://x:7315/projects/p%201/panes/p_1/wake");
      expect(calls[0].init?.method).toBe("POST");
    });
  });

  describe("getTranscriptWindow", () => {
    function respond(body: string, headers: Record<string, string>) {
      const calls: string[] = [];
      global.fetch = vi.fn(async (u) => {
        calls.push(String(u));
        return new Response(body, { status: 200, headers });
      }) as unknown as typeof fetch;
      return calls;
    }

    it("asks for the end of the transcript and reports where the window starts", async () => {
      const calls = respond("line\n", {
        "X-Reck-Transcript-Offset": "300",
        "X-Reck-Transcript-Start": "200",
      });
      const res = await new ApiClient({ baseUrl: "http://x:7315" }).getTranscriptWindow("p 1", "sid");
      expect(calls[0]).toBe("http://x:7315/projects/p%201/sessions/sid/transcript?tail=1");
      expect(res).toEqual({ chunk: "line\n", start: 200, nextOffset: 300, hasMore: false });
    });

    it("asks for the window before an offset", async () => {
      const calls = respond("older\n", {
        "X-Reck-Transcript-Offset": "200",
        "X-Reck-Transcript-Start": "0",
        "X-Reck-Transcript-More": "1",
      });
      const res = await new ApiClient({ baseUrl: "http://x:7315" }).getTranscriptWindow("p", "sid", 200);
      expect(calls[0]).toBe("http://x:7315/projects/p/sessions/sid/transcript?before=200");
      expect(res).toEqual({ chunk: "older\n", start: 0, nextOffset: 200, hasMore: true });
    });

    it("treats an older daemon's answer as starting at the top", async () => {
      respond("first\n", { "X-Reck-Transcript-Offset": "50", "X-Reck-Transcript-More": "1" });
      const res = await new ApiClient({ baseUrl: "http://x:7315" }).getTranscriptWindow("p", "sid");
      expect(res).toEqual({ chunk: "first\n", start: 0, nextOffset: 50, hasMore: true });
    });
  });

  describe("chats and the orchestrator", () => {
    function capture(body: unknown = {}) {
      const calls: { url: string; init?: RequestInit }[] = [];
      global.fetch = vi.fn(async (u, init) => {
        calls.push({ url: String(u), init });
        return new Response(JSON.stringify(body), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }) as unknown as typeof fetch;
      return calls;
    }
    const client = () => new ApiClient({ baseUrl: "http://x:7315", token: "sek" });
    const bodyOf = (c: { init?: RequestInit }) => JSON.parse(String(c.init?.body));
    const CHAT = "station|web|s:abc";

    it("lists chats, with and without a filter", async () => {
      const calls = capture({ chats: [] });
      await client().listChats();
      await client().listChats({ projectId: "my web", states: ["running", "asleep"], awake: true });
      expect(calls[0].url).toBe("http://x:7315/chats");
      expect(calls[1].url).toBe(
        "http://x:7315/chats?project_id=my+web&state=running%2Casleep&awake=1",
      );
      expect(calls[0].init?.method ?? "GET").toBe("GET");
    });

    it("searches chats", async () => {
      const calls = capture({ hits: [], truncated: false });
      await client().searchChats("escape key");
      await client().searchChats("x", { limit: 5 });
      await client().searchChats("x", { projects: ["web", "my api"] });
      expect(calls[0].url).toBe("http://x:7315/chats/search?q=escape+key");
      expect(calls[1].url).toBe("http://x:7315/chats/search?q=x&limit=5");
      expect(calls[2].url).toBe("http://x:7315/chats/search?q=x&project=web&project=my+api");
    });

    it("reads a chat", async () => {
      const calls = capture({ chat: {}, messages: [] });
      await client().readChat(CHAT);
      await client().readChat(CHAT, 5);
      expect(calls[0].url).toBe("http://x:7315/chats/read?chat=station%7Cweb%7Cs%3Aabc");
      expect(calls[1].url).toBe("http://x:7315/chats/read?chat=station%7Cweb%7Cs%3Aabc&messages=5");
    });

    it("reads reports after a cursor", async () => {
      const calls = capture({ epoch: "e", reports: [] });
      const res = await client().chatReports(7);
      expect(calls[0].url).toBe("http://x:7315/chats/reports?after=7");
      expect(res).toEqual({ epoch: "e", reports: [] });
    });

    it("lists a chat's summaries and asks for one now", async () => {
      const calls = capture({ summaries: [], writing: false });
      await client().getChatSummaries(CHAT);
      await client().getChatSummaries(CHAT, { before: "2026-12-03T10:00:00Z", limit: 5 });
      expect(calls[0].url).toBe("http://x:7315/chats/summaries?chat=station%7Cweb%7Cs%3Aabc");
      expect(calls[1].url).toBe(
        "http://x:7315/chats/summaries?chat=station%7Cweb%7Cs%3Aabc&before=2026-12-03T10%3A00%3A00Z&limit=5",
      );
      const by = capture({ summaries: [], writing: false });
      await client().getChatSummaries({ session: "sid-1" }, { limit: 1 });
      await client().getChatSummaries({ pane: "p_1" });
      expect(by[0].url).toBe("http://x:7315/chats/summaries?session=sid-1&limit=1");
      expect(by[1].url).toBe("http://x:7315/chats/summaries?pane=p_1");
      const byNow = capture({ started: true });
      await client().summarizeNow({ session: "sid-1" });
      expect(bodyOf(byNow[0])).toEqual({ session_id: "sid-1" });
      const now = capture({ started: true });
      const res = await client().summarizeNow(CHAT);
      expect(now[0].url).toBe("http://x:7315/chats/summaries/now");
      expect(now[0].init?.method).toBe("POST");
      expect(bodyOf(now[0])).toEqual({ chat_id: CHAT });
      expect(res).toEqual({ started: true });
    });

    it("reads a window of a chat by chat id, session or pane (#281)", async () => {
      const calls = capture({ messages: [], sends: [] });
      await client().chatWindow(CHAT, { since: "2026-12-06T10:00:00Z", until: "2026-12-06T10:05:00Z" });
      await client().chatWindow({ session: "sid-1" }, { until: "2026-12-06T10:05:00Z" });
      await client().chatWindow({ pane: "p_1" });
      expect(calls[0].url).toBe(
        "http://x:7315/chats/window?chat=station%7Cweb%7Cs%3Aabc&since=2026-12-06T10%3A00%3A00Z&until=2026-12-06T10%3A05%3A00Z",
      );
      expect(calls[1].url).toBe("http://x:7315/chats/window?session=sid-1&until=2026-12-06T10%3A05%3A00Z");
      expect(calls[2].url).toBe("http://x:7315/chats/window?pane=p_1");
    });

    it("sends a message into a chat", async () => {
      const calls = capture({ queued: true });
      const res = await client().sendChat(CHAT, "hello");
      expect(calls[0].url).toBe("http://x:7315/chats/send");
      expect(calls[0].init?.method).toBe("POST");
      expect(bodyOf(calls[0])).toEqual({ chat_id: CHAT, text: "hello" });
      expect(res).toEqual({ queued: true });
    });

    it("answers a chat's open question", async () => {
      const calls = capture({ answers: { "Q?": "A" } });
      const req = { chat_id: CHAT, question_id: "ev_1", answers: [{ options: ["2"] }] };
      expect(await client().answerQuestion(req)).toEqual({ answers: { "Q?": "A" } });
      expect(calls[0].url).toBe("http://x:7315/chats/question/answer");
      expect(calls[0].init?.method).toBe("POST");
      expect(bodyOf(calls[0])).toEqual(req);
    });

    it("changes a chat's model and effort", async () => {
      const answer = { status: "applied", before: { model: "opus", effort: "" }, after: { model: "sonnet", effort: "high" }, ready: true };
      const calls = capture(answer);
      const req = { chat_id: CHAT, model: "sonnet", effort: "high" };
      expect(await client().setChatModel(req)).toEqual(answer);
      expect(calls[0].url).toBe("http://x:7315/chats/model");
      expect(calls[0].init?.method).toBe("POST");
      expect(bodyOf(calls[0])).toEqual(req);
    });

    it("sets the wait of an inbox or a sender key", async () => {
      const calls = capture({});
      await client().setInboxWait({ inbox: "decision-pages" }, 1);
      await client().setInboxWait({ sender: "snd-1" }, 0);
      expect(calls[0].url).toBe("http://x:7315/inboxes/wait");
      expect(calls[0].init?.method).toBe("POST");
      expect(bodyOf(calls[0])).toEqual({ inbox: "decision-pages", seconds: 1 });
      expect(bodyOf(calls[1])).toEqual({ sender: "snd-1", seconds: 0 });
    });

    it("opens a new chat and resumes a closed one", async () => {
      const calls = capture({ pane_id: "pp" });
      expect(await client().openChat("web")).toEqual({ pane_id: "pp" });
      await client().resumeChat(CHAT);
      expect(calls[0].url).toBe("http://x:7315/chats/open");
      expect(bodyOf(calls[0])).toEqual({ project_id: "web" });
      expect(calls[1].url).toBe("http://x:7315/chats/resume");
      expect(bodyOf(calls[1])).toEqual({ chat_id: CHAT });
      expect(calls[1].init?.method).toBe("POST");
    });

    it("opens and resets the orchestrator", async () => {
      const calls = capture({ project_id: "__reck_orchestrator__", pane_id: "po" });
      const res = await client().openOrchestrator({ cols: 100, rows: 30 });
      await client().openOrchestrator();
      await client().resetOrchestrator();
      expect(res.pane_id).toBe("po");
      expect(calls[0].url).toBe("http://x:7315/orchestrator/open");
      expect(calls[0].init?.method).toBe("POST");
      expect(bodyOf(calls[0])).toEqual({ cols: 100, rows: 30 });
      expect(bodyOf(calls[1])).toEqual({});
      expect(calls[2].url).toBe("http://x:7315/orchestrator/reset");
      expect(calls[2].init?.method).toBe("POST");
    });

    it("removes a chat from the Orchestrate view", async () => {
      const calls = capture();
      await client().removeFromOrchestrateView(CHAT);
      expect(calls[0].url).toBe("http://x:7315/orchestrator/view/remove");
      expect(calls[0].init?.method).toBe("POST");
      expect(bodyOf(calls[0])).toEqual({ chat_id: CHAT });
    });

    it("builds the orchestrator channel url without the token", () => {
      expect(client().orchestratorWsUrl()).toBe("ws://x:7315/ws/orchestrator");
      expect(new ApiClient({ baseUrl: "https://h:1", token: "sek" }).orchestratorWsUrl()).toBe(
        "wss://h:1/ws/orchestrator",
      );
    });

    it("the slow chat calls take a per-call timeout; the others keep the default", async () => {
      const spy = vi.spyOn(AbortSignal, "timeout");
      const json = () =>
        new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
      global.fetch = vi.fn(async () => json()) as unknown as typeof fetch;
      const c = new ApiClient({ baseUrl: "http://x:7315", timeoutMs: 5000 });
      const slow = { timeoutMs: 14000 };

      await c.sendChat("station|p|s:a", "hi", slow);
      expect(spy).toHaveBeenLastCalledWith(14000);
      await c.openChat("p", slow);
      expect(spy).toHaveBeenLastCalledWith(14000);
      await c.resumeChat("station|p|s:a", slow);
      expect(spy).toHaveBeenLastCalledWith(14000);
      await c.readChat("station|p|s:a", 5, slow);
      expect(spy).toHaveBeenLastCalledWith(14000);
      await c.searchChats("x", { limit: 3, timeoutMs: 14000 });
      expect(spy).toHaveBeenLastCalledWith(14000);

      await c.sendChat("station|p|s:a", "hi");
      expect(spy).toHaveBeenLastCalledWith(5000);
      spy.mockRestore();
    });
  });
});
