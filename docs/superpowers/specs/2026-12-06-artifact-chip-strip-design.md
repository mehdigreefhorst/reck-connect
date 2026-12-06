# Artifact chip strip — design

Date: 2026-12-06
Status: approved by Mehdi on 2026-12-06 through the decision page
(docs/decision-pages/artifact-chip-strip.json,
https://claude.ai/artifact/E31UVbqKBfY1v9A9yiJ22w); built on this branch

## Intent

When a Claude chat in a station pane publishes a Claude artifact, the link
appears once in the terminal and then scrolls away as the chat continues.
Finding it again means scrolling back through the chat. The artifact should
stay one click away for as long as the chat exists.

A click opening the artifact in the default browser is enough. The Claude app
shows artifacts inside the app; that is not asked for here.

## Goals

- Every artifact a chat publishes stays reachable from a fixed place on that
  chat's pane, without scrolling.
- It works without the agent doing anything extra: publishing an artifact
  pins it, with no tool to call and no prompt instruction to remember.
- The agent can also pin an artifact itself, and take one off the strip
  when it is finished with (for example a decision page whose decisions
  are made).
- The list survives a daemon restart, a satellite restart and a chat resume.

## Non-goals

- An embedded artifact viewer inside the satellite.
- A separate long-running process or server.
- Local HTML files, images or other non-artifact output.
- Claude Docs. Offered on the decision page; Mehdi chose artifacts only.
- Codex panes (they have no artifact tools today).
- Changing who an artifact is shared with.

## Anti-goals

- A strip that takes terminal rows when the chat has no artifacts.
- Chips that open anything other than a claude.ai artifact page.
- A second, parallel copy of the strip for popped-out panes.

## Approaches

1. **Chip strip on the satellite pane (chosen).** A thin bar at the bottom
   edge of the pane lists the chat's artifacts by title, newest first. Holds
   several artifacts, has room for titles, and persists through the daemon.
   Costs a daemon change, a wire field and a renderer component.
2. **Claude Code status line inside the terminal.** Reuses
   `reck-statusline.sh`, so less UI work. Rejected: one cramped line shared
   with usage info, awkward with more than one artifact, and clicking depends
   on terminal link detection of a truncated string.
3. **A `present_artifact` tool the agent calls.** The original idea. Not
   enough on its own: it relies on the agent remembering to call it, and the
   daemon already sees every tool call through the `PostToolUse` hook.

Chosen by Mehdi on 2026-12-06: approach 1, listing all of the chat's
artifacts, with the daemon picking them up by itself **and** tools the agent
can call (3 as an addition, not a replacement).

## How it works

### Detection (daemon)

Each pane's Claude Code already forwards `PostToolUse` to
`POST /panes/<id>/agent-event?kind=post_tool`, HMAC-signed, with the full hook
payload (tool name, input and response, up to 1 MiB). `applyAgentEvent` in
`daemon/internal/http/router.go` is the single place both live and replayed
events pass through.

A new small package (`daemon/internal/artifacts`) holds a pure function:

    Extract(payload []byte) (change Change, ok bool)

- It looks only at `post_tool` payloads whose `tool_name` is one of the
  artifact connector's publishing tools (`publish_version`,
  `publish_files`, `edit_version`, `create_from_type`,
  `declare_capabilities`) or `delete_artifact`, on an MCP server whose name
  contains `artifacts`, or Claude Code's built-in artifact tool. Its
  read-only tools never add a chip.
- When a response names more than one artifact, the one with the slug the
  call named wins, then the result's own `url`, then a link in its text.
- It reads the artifact URL, slug and title from the tool response, taking
  the title from the tool input when the response has none.
- A publish yields an upsert; a delete yields a removal by slug.
- A URL is accepted only if it is `https`, on `claude.ai`, and has an artifact
  path. Anything else is dropped.

The allowlist and URL pattern are constants in that package, not scattered
literals.

**Not yet confirmed against a live hook:** the exact shape of
`tool_response` for these tools. The extractor therefore accepts every shape
it could take: the result object itself, MCP content blocks whose text is
that JSON, the JSON as one string, or plain text containing the link (title
and slug then come from the tool input). The first publish on the deployed
daemon is the check.

### Storage (daemon)

The list is keyed by the Claude session id, the same identity `display_name`
uses, so it follows the chat through resume and restart. It is one JSON file
per session under the daemon's state directory
(`~/.config/reck/artifacts/<project>/<session>.json`), in a store of its own
(`daemon/internal/artifacts`) rather than a field on the sessions store,
whose merge-on-write paths would have to learn to preserve it.

Per artifact: `slug`, `url`, `title`, `updated_at`.

- Republishing an existing slug updates its title and time and moves it to
  the front. It never creates a duplicate.
- The list is capped per chat (default 20, a daemon setting); the oldest
  drops off.
- Updates build a new list rather than changing the stored one in place.
- An event is filed under the session its hook names (the pane's session
  when it names none), and the list is ordered by publish time, so an
  event replayed late neither lands on the wrong chat nor jumps the queue.

### Wire

`Pane` in `proto/proto.ts` and `proto/proto.go` gains an optional field:

    artifacts?: PaneArtifact[]   // newest first; absent when empty

It is additive: old clients ignore it, and a new client treats an absent field
as an empty list. A change is pushed over the existing pane-update broadcast,
so the strip updates the moment the publish finishes.

Routes:

- `POST /projects/<id>/panes/<pane>/artifacts/remove` (bearer): the app
  removes a chip. Body `{"artifact": <url, slug or id>}`. It removes the
  entry from the list only; the artifact itself is untouched.
- `POST /panes/<pane>/artifacts/present` and `.../dismiss` (the pane's HMAC
  over the body, loopback only, like the inbox channel): the chat's tools.
- `GET` and `PUT /settings/artifacts`: the per-chat limit.

### The chat's tools (Reck channel)

The Reck channel is the MCP server Reck already runs inside each Claude chat
(`reck-stationd channel`, which gives the chat `read_inbox`). It gains:

- `present_artifact {url, title?}`: pin an artifact, or bring it to the front.
- `dismiss_artifact {artifact}`: take a chip off when the artifact is
  finished with. The artifact is not deleted.

The channel's instructions tell the chat that publishing already pins, so
these are for the cases the automatic pickup does not cover. A chat started
before the daemon was updated keeps its old channel process and gets the
tools the next time it is started or resumed; the automatic pickup needs no
restart of the chat.

### The strip (satellite)

One shared component, `satellite/renderer/src/ui/artifact-strip.ts`, mounted
by `PaneLayout` for docked panes and by `popout.ts` for popped-out panes.

    ┌──────────────────────────────────────────────────────────┐
    │ ⏺ Published the dashboard …                              │
    │                                                          │
    │ > _                                                      │
    ├──────────────────────────────────────────────────────────┤
    │ ◈ Q4 usage dashboard   ◈ Deploy plan   ◈ Voice res…  +2  │
    └──────────────────────────────────────────────────────────┘

- Hidden entirely when the list is empty; the terminal keeps its full height.
- When it appears or disappears, the terminal is re-fitted so no rows are
  hidden behind it.
- One row, never wraps. More chips than fit scroll sideways (a trackpad, or
  a mouse wheel over the strip); there is no scrollbar chrome.
- A chip shows the title, truncated, with the full title and URL as tooltip.
- Click opens the artifact through the existing `openWebUrl` path
  (`client-core/src/terminal/web-link.ts`), guarded by `isWebUrl`. The main
  process applies its http/https allowlist again, as it does for every link.
- A small `×` appears on a chip's top-right corner on hover. It sits out of
  the flow, so showing it changes neither the chip's size nor its spacing.
  It removes the chip through the remove route.
- The newest chip is briefly highlighted when it arrives.

## Decisions (decision page, 2026-12-06)

| Question | Mehdi's answer |
|---|---|
| The strip at the bottom of the pane | Yes, like this |
| Daemon pickup or a tool | Daemon pickup, and add a tool as well |
| What gets a chip | Artifacts only |
| More chips than fit | Scroll sideways |
| Removing a chip | A cross on the top-right corner on hover that does not change the chip's spacing or size; the agent can also remove a chip when it is done with it |
| A republished artifact | One chip, moved to the front |
| A deleted artifact | Its chip goes away |
| Limit per chat | 20, as a setting |
| How far to take it | Pull request, daemon restart on the station, and the Mac install |

## Calls made here, not decided by the user

- Only `claude.ai` artifact URLs are accepted, by the daemon and again by
  the app before it opens one.
- The limit is one field per daemon in Settings, under Behavior, next to
  hibernation (it is not an orchestration setting). Range 1 to 100.
- The Orchestrate view shows no strips yet: its panes come from the chats
  list, which does not carry artifacts. (Since built: see "The
  orchestrator's strip" below.)
- A pane's strip follows the session the pane is in now: after `/clear` the
  new session starts with an empty strip, and `/resume` brings back the
  resumed session's.

## Testing

- Go: table-driven tests for `Extract` against the captured payload fixtures
  (publish, republish, delete, non-artifact tool, hostile URL, malformed
  JSON); store tests for upsert order, de-duplication, cap and persistence
  across a reload; a handler test that a signed `post_tool` event results in
  the pane carrying the artifact.
- TypeScript: unit tests for the strip (empty hides it, order, overflow,
  click opens the URL, non-web URL is refused, remove calls the endpoint).
- E2E: a browser spec (`satellite/e2e/artifact-strip.spec.ts`). There is
  no Electron spec for the strip: it has no main-process part, and the
  Electron suite was run unchanged as a regression check.

## As built

- The strip is a child of the pane's positioned box. While it is shown the
  box carries `has-artifact-strip`, and CSS makes the terminal, the History
  overlay and the floating mic give up the strip's height
  (`--artifact-strip-height`). The terminal's own resize observer re-fits.
- The main window learns artifacts from the project poll it already runs
  (`Pane.artifacts`); the popout runs a small poll of its own
  (`ui/artifact-strip-poll.ts`). Both paint with `syncArtifactStrip`, and
  both hide a removed chip through `layout/pending-removals.ts` until the
  daemon's list agrees, so a poll already under way cannot bring it back.
- There is no push: a chip appears at the next poll, within about two
  seconds of the publish. (The "Wire" section's broadcast was not built.)

## The orchestrator's strip (#303)

Asked by Mehdi on 2026-12-06: a chat an orchestrator works with should
send its artifacts to the orchestrator, so the orchestrator's strip
aggregates them all, sorted by recency. Settled on a second decision page
(docs/decision-pages/orchestrator-artifact-strip.json,
https://claude.ai/artifact/53fd7aaf-e098-48f3-b7ee-ed08afa742cf).

| Question | Mehdi's answer |
|---|---|
| Which chats feed it | "The chat just reports the artifact, and the orchestrators that have the respective chats in the side panel just have all the artifacts that are inside this bar" |
| Machines | Both, in the first version |
| Showing where a chip came from | A project tag: the shorthand of the minimized rail |
| Removing a chip on the orchestrator | From both strips: it only aggregates what is in each pane's strip |
| A chat dismissing one | Goes from both: a query over the chats' own lists |
| Chips from before | Also shown |
| Limit | 50, as a setting |
| How far | Merge and deploy both |

### As built

- No new list. `GET /chats` carries each Claude chat's `artifacts` (its
  session's list, capped by the chat limit). The Orchestrate view already
  polls both daemons' chats lists every two seconds; the app keeps their
  artifacts in a second `PaneArtifactStore`, fed through `chatsToPanes`
  together with the orchestrator's own pane.
- `OrchestrateController.artifactSourcesFor(paneId)` names, for an
  orchestrator's pane, its own chat plus the Claude chats in its view (the
  tabs beside it, honouring "only its own chats"). For another orchestrator
  than the one shown, the same tab rules are applied to its own lists.
- `orchestrate/artifacts.ts` gathers them: one chip per URL (credited to
  the chat that published it last), newest first, at most the limit.
- The chip shows the project's initials in the tab's tag style
  (`.artifact-chip-tag` shares `.tab-project-tag`'s rule). `from` goes in
  the tooltip.
- The cross removes the artifact from every source chat holding it, through
  each chat's own daemon. The chats beside the orchestrator now show their
  strips too, from the same store.
- The limit is `max_per_orchestrator` on the home daemon's
  `/settings/artifacts` (1 to 200, default 50). `PUT` now takes a partial
  body, so each field saves alone. One shared field component edits both
  limits (`ui/artifact-setting.ts`).

### Calls made here

- The orchestrator's own artifacts are on its strip, untagged.
- "In its view" means the chat tabs beside that orchestrator; a chat hidden
  from the view leaves the strip.
- A popped-out orchestrator pane shows only its own chips (the popout polls
  its own project, not the chats lists).
- A chat's chips appear on the orchestrator within the Orchestrate poll
  (about two seconds), only while the Orchestrate view is open.
