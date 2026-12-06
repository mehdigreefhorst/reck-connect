# A session orchestrator with its own chats (#283)

Status: round 1 of the decision page answered and built (6 Dec 2026, see "Round 1, as built" at the end); round 2 open. The sections up to there are the first design, kept as written.

## What was asked

Mehdi, 6 Dec 2026: "let's also build the things we discussed with rudie's call. We want for sure a second orchestrator."

In the call (recording 538) he said he already has multiple orchestrators. What he lacks is a side panel per orchestrator: "if I click a different orchestrator, the side panel that opens chats is linked to it ... with the ones that it opened." One orchestrator per work session, named for example after today, showing only that session's chats; at a break or the end of the day he goes back to the main one. Rudie: "just try to make the minimal viable".

Out of scope (Mehdi, 6 Dec, Rudie decision page): counting a session orchestrator's time as focus time. That is CyborgStudio's.

## What already exists (origin/main 22d88be, also the live daemon)

Multiple orchestrators shipped on 4 Dec (#225, #230). The live station has one, `main`.

| Concern | Today |
|---|---|
| Start and name | Right-click an orchestrator tab, *New orchestrator…*, a name of 1 to 40 characters |
| End | *Close* stops it and keeps its conversation, token and view; *Open* resumes it. *Delete* drops it. The first cannot be closed or deleted |
| Notes | One shared `CLAUDE.md` and role prompt; per orchestrator *Extra instructions* |
| Reports | To the orchestrator that started the turn, and to no other |
| `tell_orchestrator` and hand-back | To the orchestrator that last submitted a prompt in that chat (`pty.Pane.lastOrch`), else the first. In memory: a daemon restart forgets it, so a request then goes to the first |
| Inbox | Every orchestrator has its own personal inbox. A named inbox belongs to the orchestrator that made it. The git hub sender reaches `main` |
| Reaching chats | Every orchestrator's tools reach every ordinary chat its permissions allow. No orchestrator's tools reach any orchestrator's chat (#225) |
| Its view | `view-<id>.json`: the chats it placed. `open_chat`, `resume_chat`, `place_chat` and `show_chat` place; `close_chat` and `remove_chat` take out; `send_message` does not place |
| Side panel | `buildOrchTabs` (`satellite/renderer/src/orchestrate/view-model.ts`): **every awake chat on both machines**, plus the selected orchestrator's placed chats |
| Glasses | Not built (Rokid-glasses repo is a design). The role prompt keeps replies short for a glasses display |

So the one thing that makes a second orchestrator useless as a session is the last row but one: every orchestrator's side panel shows the same awake chats.

```mermaid
flowchart LR
  subgraph today [Today]
    M1[main] --> P1[Side panel]
    S1[session] --> P1
    A1[every awake chat] --> P1
  end
```

```mermaid
flowchart LR
  subgraph proposed [Proposed]
    M2[main] --> PM[main panel]
    A2[every awake chat] --> PM
    S2[session] --> PS[session panel]
    V2[chats it opened or placed] --> PS
  end
```

## The smallest change

**Satellite only. No daemon change, no daemon restart, no wire change.** The daemon already keeps each orchestrator's own chats (its placed list) and sends them in the view state.

1. `view-model.ts`: `OrchTabsInput` gets `onlyPlaced: boolean`. When true, a chat that is not placed is left out, awake or not.
2. `controller.ts` `render()`: pass `onlyPlaced: cur.id !== FIRST_ORCHESTRATOR_ID`. The first orchestrator stays the home view with every awake chat; every other one shows its own.
3. `controller.ts`: a chat that newly appears in an orchestrator's placed list is taken out of that orchestrator's `hidden` map (today only `show()` clears it, `controller.ts:366`), so a chat you closed with × comes back when the orchestrator places it again. With the filter, placing is the only way into a session panel, so this matters now.
4. Tests first (`view-model.test.ts`): placed-only drops an awake unplaced chat, keeps a placed asleep one, keeps the hidden-until-active rule, and `onlyPlaced: false` behaves exactly as today. Controller tests: switching orchestrator switches the panel; re-placing a hidden chat shows it. `satellite/e2e/orchestrate.spec.ts:202-203` asserts that unplaced awake chats are in both views: flip it to absent in the second orchestrator's view and present in the first's.
5. No empty-state text: with no chats, `buildOrchTree` already gives the orchestrator the whole view (`tree.ts:108-113`), and the split returns when its first chat is placed.
6. Docs: `docs/concepts/orchestrator.md`, "The Orchestrate view" paragraph, and the why (main is the home view; a session shows only what it opened).

Ships as a Mac app rebuild. Depending on his answers, two optional small additions:

- **A dated default name** (question *name*): the *New orchestrator…* prompt is prefilled with e.g. `Session 6 Dec`. One line in `tab-actions.ts`.
- **A setting instead of a rule** (question *which-panel*): a per-orchestrator *Side panel: every awake chat / its own chats*. That one needs a field in the permissions entry, so a daemon change and restart. Not in the default plan.

## Not changed, and why

- Report, request and hand-back routing already follow the orchestrator that started the turn.
- Notes stay shared; *Extra instructions* already give a session its own text.
- Inbox ownership stays as it is: outside senders keep reaching `main`.
- Cross-orchestrator reach stays: a session may send into a chat main opened (and that chat does not join the session's panel unless it places it).
- Closing a session leaves its chats running; they stay in main's panel while awake.

These are the defaults on the decision page; an answer that changes one becomes its own small step.

## Risks

- An orchestrator that only calls `send_message` into an existing chat never sees it in its panel, yet that chat's requests and hand-back go to it (`lastOrch`). The reviewer's advice: make `SendMessage` also place the chat, one `View.Place` call in `tools.go`. That is a daemon change and needs a restart, so it is the question *send-places*, suggested yes, shipped with the next restart he agrees to. The panel change does not wait for it.
- The Mac app on his laptop must be rebuilt for this to show; the daemon is untouched.

## Verification

- `npm test` for the satellite (view-model, controller), one e2e run of `orchestrate.spec.ts`. Run alone: the station reset under memory pressure on 6 Dec, so not next to a dashboard build.
- On the Mac after the rebuild: create *Session 6 Dec*, have it open one chat; its panel shows that chat only; the main tab shows every awake chat.

## Round 1, as built (6 Dec 2026)

Mehdi's answers on https://claude.ai/artifact/VY1r99zdsNZFTXYTpqiAkk changed the plan in four places:

| Question | His answer | Built |
|---|---|---|
| Panel | A setting per orchestrator; several may list the same chat | `panel` in its permissions (`all`, `own`, default first all, others own), sent resolved as `own_chats_only`; a select in its Settings |
| Send places | Yes | `send_message` places the chat |
| Name | Date filled in; the main one may also create orchestrators | `Session 6 Dec` filled in. The create tool waits for round 2 (who may) |
| Session end | Close asks, per chat: close, sleep or leave open; and all three for every chat | The close pop-up, and `POST /projects/{id}/panes/{pane_id}/sleep` |
| Notes | Each its own notes file, filled by the main one or at creation; CLAUDE.md shared | `notes/<id>.md`, named in its prompt, optional at create |
| Reports | To the one that started the turn, main as fallback when it is closed | Closed: to the first. Deleted: still dropped |
| Inbox, hide | Every open orchestrator; a hidden main gets none | Round 2 (hide is new) |
| Reach | As today | Nothing |
| Glasses | Decide later: the open orchestrator, main when several | Into the glasses design |

So the change is no longer app-only: the daemon part needs a restart, which round 2 asks for.
