# Protocol

**The canonical wire contract is [`../../proto/proto.md`](../../proto/proto.md). This page provides narrative orientation; when it disagrees with `proto.md`, `proto.md` wins.**

## Overview

The daemon exposes an HTTP + WebSocket API on port `7315`. All communication between Satellite and daemon uses this surface. TypeScript definitions live in `proto/proto.ts`; Go definitions in `proto/proto.go`. Both are hand-maintained in sync with `proto.md`.

## HTTP endpoints

Base URL: `http://<station-host>:7315`

| Method | Path | Purpose | Auth |
|--------|------|---------|------|
| GET | `/health` | Daemon liveness + version + uptime + `codex_available` | Optional |
| GET | `/projects` | List all projects with aggregate stoplight | Optional |
| POST | `/projects` | Register a new project | Required |
| DELETE | `/projects/:id` | Unregister a project | Required |
| GET | `/projects/:id` | Project detail + panes (auto-spawns default pane if empty — see [behaviors](./behaviors.md)) | Optional |
| POST | `/projects/:id/rename` | Set project display name | Required |
| POST | `/projects/:id/panes` | Create a new pane | Optional |
| DELETE | `/projects/:id/panes/:pane_id` | Kill and remove a pane | Optional |
| POST | `/projects/:id/panes/:pane_id/rename` | Set pane display name | Optional |
| GET | `/projects/:id/sessions` | List Claude sessions for resume picker (Claude-only; shell rows filtered) | Optional |
| POST | `/projects/:id/sessions/dismiss` | Clear `was_live` on a batch of sessions | Optional |
| GET | `/restore-candidates` | Cross-project live-but-gone panes for restore prompt | Optional |
| POST | `/panes/:pane_id/agent-event` | Lifecycle hook POST from shim | Per-pane signature — see [auth](./auth.md) |
| GET | `/panes/:pane_id/events` | Debug event log for a pane (not in proto.md — see below) | Optional |
| POST | `/panes/:pane_id/input` | Inject text into pane stdin | Optional |
| GET | `/panes/:pane_id/output` | Tail of replay buffer (`?bytes=N`, default 8192) | Optional |
| WS | `/ws/:project_id/:pane_id` | Per-pane PTY stream | Required |
| GET | `/chats` | Chats across projects (`?project_id=`, `?state=running,asleep,closed`, `?awake=1`) | Required |
| GET | `/chats/search` | Find chats by name or content (`?q=`, `?limit=`) | Required |
| GET | `/chats/messages` | Every chat's messages in a time range (`?from=`, `?to=`, `?project=`, `?chat=`, `?role=`, `?limit=`) | Required |
| GET | `/chats/read` | Latest messages of a chat, plus its terminal tail (`?chat_id=`, `?messages=`) | Required |
| GET | `/chats/reports` | Chat reports after a sequence number (`?after=`); `epoch` changes when the daemon restarts | Required |
| GET | `/chats/summaries` | A chat's summaries, newest first (`?chat=`, `?before=`, `?limit=`), and whether one is being written | Required |
| POST | `/chats/summaries/now` | Have an open Claude chat write a summary now; 409 while one is being written | Required |
| POST | `/chats/send` | Type a message into a chat and submit it; wakes a sleeping chat | Required |
| POST | `/chats/open` | Start a new Claude chat in a project; optional `start` (`model`, `effort`, `remote_control`) | Required |
| POST | `/chats/resume` | Bring a closed chat back | Required |
| POST | `/inbox/:name` | A sender posts a message (`:name` or `@<session id>`); see [`docs/reference/inbox.md`](../reference/inbox.md) | Sender key, from this machine only |
| GET | `/inboxes` | Every inbox with its subscribers, read positions and permissions (the Inbox view) | Required |
| GET | `/inboxes/messages` | An inbox's messages, newest first, with who has read each (`?inbox=`, `?limit=`) | Required |
| POST | `/inboxes/subscribe` · `/inboxes/unsubscribe` | Start or stop a chat getting an inbox (`{inbox, chat_id}`) | Required |
| POST | `/inboxes/permission` | Whether a chat asks first or acts on inbox messages (`{chat_id, mode}`) | Required |
| POST | `/inboxes/senders` | Make a sender key (`label`, `inboxes`, `any_chat`); the key is in the answer, once | Required |
| POST | `/inboxes/senders/revoke` | Revoke any sender key by id | Required |
| POST | `/panes/:pane_id/inbox/wait` · `/inbox/read` | The Reck channel's long poll and `read_inbox` | The pane's hook signature, loopback only |
| POST | `/orchestrator/open` | Start (or find) the orchestrator pane | Required |
| POST | `/orchestrator/reset` | Start a new orchestrator conversation | Required |
| POST | `/orchestrator/view/remove` | Take a placed chat out of the Orchestrate view | Required |
| POST | `/orchestrator/mcp` | The orchestrator pane's tools (MCP, stateless JSON) | Orchestrator token only |
| WS | `/ws/orchestrator` | View state, bridge requests and report relay — see below | Required |

"Auth required" rows require `Authorization: Bearer <DAEMON_TOKEN>` when the daemon is running with a token. See [auth](./auth.md) for the full model.

## WebSocket upgrade flow

```
Client                                   Daemon
  |                                        |
  |-- GET /ws/<proj>/<pane> ------------->|
  |   Sec-WebSocket-Protocol: reck-bearer.<token>
  |                                        |
  |<-- 101 Switching Protocols -----------|
  |    Sec-WebSocket-Protocol: reck-bearer.<token>  (echoed back)
  |                                        |
  |<-- {"type":"hello", ...} -------------|   replay buffer
  |                                        |
  |<-- {"type":"output", ...} ------------|   PTY bytes (continuous)
  |<-- {"type":"status", ...} ------------|   stoplight changes
  |<-- {"type":"exit", ...} --------------|   on pane exit
  |                                        |
  |-- {"type":"input", ...} ------------->|   user keystrokes
  |-- {"type":"resize", ...} ------------>|   terminal resize
```

### Bearer via Sec-WebSocket-Protocol — NOT query string

Browsers cannot set the `Authorization` header on `new WebSocket(...)` calls. The previous `?token=<...>` query-string approach was removed because query strings appear in access logs, browser history, `Referer` headers, and crash reports.

The bearer is now carried as a `Sec-WebSocket-Protocol` subprotocol of the form `reck-bearer.<token>`. The server validates the token in `authMiddleware` (`daemon/internal/http/router.go:extractWSBearer`) and echoes the subprotocol back in the 101 response — if the server doesn't echo an offered subprotocol, browsers abort the upgrade. Native clients (Go, curl) may still use `Authorization: Bearer <token>` directly.

See `daemon/internal/http/router.go:WSBearerSubprotocol` and `daemon/internal/ws/handler.go` for the implementation.

## WebSocket message types

All message bodies are JSON. The `type` field discriminates the shape.

### Server → client

| Type | Fields | Notes |
|------|--------|-------|
| `hello` | `replay: string`, `cols: number`, `rows: number`, `stoplight: Stoplight` | Sent once on upgrade |
| `output` | `data: string` | Base64-encoded PTY bytes |
| `status` | `stoplight: Stoplight` | Stoplight changed |
| `exit` | `code: number` | Pane exited |
| `error` | `msg: string` | Daemon-side error |

### Client → server

| Type | Fields | Notes |
|------|--------|-------|
| `input` | `data: string` | Base64-encoded bytes to write to PTY |
| `resize` | `cols: number`, `rows: number` | Terminal resize |

## The orchestrator channel (`/ws/orchestrator`)

One connection per satellite, to the daemon the orchestrator runs on. See [orchestrator](./orchestrator.md).

| Direction | `type` | Meaning |
|---|---|---|
| satellite → daemon | `hello` | Names the satellite's local daemon (`machine`, `""` if it has none) |
| daemon → satellite | `view` | The whole view state: orchestrator pane, its stoplight, placed chat ids, and the latest `show` request. Act on `show` only when its `seq` is higher than the last one seen; the first message of a connection sets that baseline |
| daemon → satellite | `bridge_request` | Run one operation (`op`, `args`) against the satellite's other daemon |
| satellite → daemon | `bridge_response` | The result (`ok`, `result` or `error`), matched by `id` |
| satellite → daemon | `reports` | Chat reports picked up from the other daemon |

The operations are a fixed list (`ORCH_BRIDGE_OPS` in `proto/`); the satellite refuses anything else.

## Replay buffer on `hello`

On WebSocket upgrade the daemon sends a `hello` message whose `replay` field contains the last N bytes of the pane's PTY output, base64-encoded. The replay size is 64 KB (constant in `daemon/internal/pty/pane.go:newReplayBuffer(64 * 1024)`).

## Base64 encoding

PTY output is arbitrary bytes (escape sequences, binary control codes). All `data` fields in `output` and `input` messages are base64-encoded standard encoding (`encoding/base64.StdEncoding`) for binary-safe transport over the JSON text-mode WebSocket connection.

## Debug / unlisted endpoints

These endpoints exist in the router but are not documented in `proto.md`:

### GET `/panes/:pane_id/events`

Returns the in-memory event log for a pane. Useful for debugging hook wiring — you can confirm which lifecycle events the daemon has received and what `agent_state` they drove.

Response shape:
```json
{
  "pane_id": "p_...",
  "agent_state": "idle",
  "count": 3,
  "events": [...]
}
```

Source: `daemon/internal/http/router.go:handlePaneEvents`
