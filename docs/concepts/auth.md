# Auth

## Overview

The daemon supports two modes:

1. **No token** — daemon started without `DAEMON_TOKEN` set. All requests pass without authentication. Used in local development only.
2. **Bearer token** — `DAEMON_TOKEN` is set. Every request must carry `Authorization: Bearer <token>`, except the two endpoints that carry a credential of their own: hook callbacks and the orchestrator's tools (both below).

## DAEMON_TOKEN

`DAEMON_TOKEN` is a random 64-char hex string generated at install time by `ops/install-station.sh` using `openssl rand -hex 32`.

**Current storage location:** `/etc/reck-stationd/token`, mode `0600`, owned `reck-connect:staff`. The daemon reads this file at startup and exports the value as the `DAEMON_TOKEN` environment variable for its own process.

**Historical note:** older installs stored `DAEMON_TOKEN` directly inside the launchd plist's `EnvironmentVariables` key. That made the token world-readable via `launchctl print` and the plist file itself. A later release migrated the token to `/etc/reck-stationd/token`. The install script detects the old location and promotes the value automatically.

## Bearer header (HTTP)

```http
Authorization: Bearer <DAEMON_TOKEN>
```

Required on all requests when the daemon is running with a token, except hook callbacks and the orchestrator's tools endpoint.

## WebSocket auth via Sec-WebSocket-Protocol

Browsers cannot set `Authorization` headers on WebSocket upgrades. The bearer is instead carried as a `Sec-WebSocket-Protocol` subprotocol:

```
Sec-WebSocket-Protocol: reck-bearer.<token>
```

The server echoes this subprotocol back in the 101 response. Omitting the echo causes browsers to abort the upgrade with a subprotocol-mismatch error.

For full detail on the WebSocket upgrade flow see [protocol.md](./protocol.md).

Native clients (Go, curl) may use the standard `Authorization: Bearer <token>` header on WebSocket upgrades instead.

## Hook callbacks: per-pane signature

`POST /panes/:pane_id/agent-event` does not take the bearer. Claude Code's lifecycle hook shims run inside a pane and must report back to the daemon, and putting `DAEMON_TOKEN` in a pane's environment would hand it to anything running there (npm scripts, the shell, Claude's own tool calls).

Instead each pane gets a 32-byte secret when it is spawned, in `RECK_HOOK_SECRET`. The shim signs every POST with HMAC-SHA256 over method, path and body, and sends the signature with a timestamp and a nonce (`X-Reck-Hook-Sig`, `X-Reck-Hook-Ts`, `X-Reck-Hook-Nonce`). The daemon rejects a bad signature, a timestamp more than 60 seconds off, and a nonce it has seen before.

There is no loopback exemption. An earlier design let any loopback caller post agent events without credentials; that was removed, so a local process without the pane's secret gets a 401.

Source: `daemon/internal/http/hookauth.go`, `router.go:authMiddleware`.

## The orchestrator's token

The orchestrator pane is likewise never given `DAEMON_TOKEN`. Its tools endpoint, `POST /orchestrator/mcp`, is skipped by the bearer middleware and checks a token of its own: generated per daemon, stored in the orchestrator's folder, and passed to the pane as `RECK_ORCH_TOKEN`. That token is accepted on `/orchestrator/mcp` and nowhere else, and the daemon bearer is not accepted there.

Everything else the feature adds (`/chats…`, `/orchestrator/open`, `/orchestrator/reset`, `/orchestrator/view/remove`, `/ws/orchestrator`, `/panes/:pane_id/report-back`) takes the normal bearer. See [orchestrator.md](./orchestrator.md).

## The local daemon

The local daemon does not run without a token. The satellite generates a random token each time it starts the daemon, passes it as `DAEMON_TOKEN`, and uses it for its own requests. It is never written to disk and changes on every start.

## Token rotation

To rotate `DAEMON_TOKEN`:

1. Generate a new token: `openssl rand -hex 32`
2. Write it to `/etc/reck-stationd/token` as `reck-connect:staff` mode `0600`.
3. Restart the daemon: `launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd`
4. Update the Satellite's saved token configuration to match.

See [../operations.md](../operations.md) for the full install/uninstall impact on the system.

## Actor model

The auth middleware tags each authenticated request with an actor label on the request context:

| Actor | How authenticated | Scope |
|-------|------------------|-------|
| `"main"` | `DAEMON_TOKEN` | Full access to all endpoints |
| `""` (empty) | No token set | Full access — only when `DAEMON_TOKEN` is unset (a daemon started by hand for development; the satellite always sets one) |

Handlers read the actor via `ActorFromRequest(r)` and enforce scope restrictions at the handler level (not in the auth middleware).
