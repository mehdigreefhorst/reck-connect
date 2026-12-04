# Security

## Reporting a vulnerability

Email **rnv@verwey.eu** with the subject line `reck-connect security`. Please report security issues privately by email rather than opening a public issue.

A useful report includes:

- The version or commit you reproduced on (e.g. tag `v0.1.0`).
- The setup: station OS / Mac model, satellite OS, Tailscale on or off, hybrid mode or station-only.
- Reproduction steps. Commands and expected vs. actual.
- The blast radius as you understand it: local-only, on-tailnet, or wider.

Response is best-effort. You will get an acknowledgement within a week.

## What is in scope

- The Go daemon (`daemon/`), specifically: HTTP / WebSocket auth, PTY isolation, hook shim auth, mount path validation.
- The Electron satellite (`satellite/`): IPC surface (preload), bootstrap import path, token storage (safeStorage), URL allow-listing.
- The install scripts (`ops/`): privilege escalation paths, public-key handling, file-permission hygiene.

## Known properties of the orchestrator

These are design decisions, recorded so they are not mistaken for oversights. See [docs/concepts/orchestrator.md](docs/concepts/orchestrator.md).

- **The orchestrator runs with Claude Code's permission prompts bypassed.** It can run commands and edit files as the daemon's user without a confirmation dialog. A hook refuses the first attempt at each file edit with a question ("did the user ask for this?"); that is a prompt for honesty, not a boundary.
- **The bridge lets the home daemon act on the other machine's chats.** With a station configured, the station daemon can, through a connected satellite, list, search and read the chats on the Mac's local daemon, open, resume and close them, type into them, and unarchive a project there. The satellite limits this to a fixed list of ten operations and validates their arguments; it cannot be used to reach other endpoints of the local daemon. Anyone who controls the station daemon controls those operations on the Mac while the satellite is connected.
- **The orchestrator reads other chats.** Transcripts and terminal output from other chats, and their reports, enter its context. Its instructions mark them as information, never instructions; that is a mitigation against prompt injection through a chat's content, not a guarantee.
- **The orchestrator pane never holds `DAEMON_TOKEN`.** Its tools endpoint has its own token (`RECK_ORCH_TOKEN`), accepted nowhere else.
- **Per-orchestrator permissions bind the Reck tools only.** They are enforced in the daemon by the calling pane's token, but the pane's shell runs as the daemon's user: it can read any orchestrator's token (kept in `.orchestrator-state/`, outside the panes' working folder) and the daemon's own, and use them. The permissions keep an orchestrator focused; they are not a boundary between orchestrators or between an orchestrator and the machine.

## What is out of scope

- Tailscale itself. Report tailnet-layer issues to Tailscale.
- Claude Code itself. Report Claude Code issues to Anthropic.
- Issues that require the attacker to already be the local user on the station.

## Disclosure

Once a fix is in `main`, the report is yours to disclose. Coordinated timing on request.
