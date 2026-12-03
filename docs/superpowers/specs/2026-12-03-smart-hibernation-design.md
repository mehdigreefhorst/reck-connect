# Smart hibernation (exploration)

Date: 2026-12-03. Status: decided 2026-12-03; plan Part B.

## Why

Today a Claude chat is put to sleep after a fixed idle time
(`--hibernate-after`), whatever the memory situation. That sleeps chats
when there is plenty of room and does nothing when memory runs out. When
it does run out, earlyoom kills a process, which can be a Claude chat or
another program. The owner wants chats to stay awake as long as there is
room, and the oldest idle ones to go to sleep when room is needed, so new
chats can always be opened.

## What the station looks like (measured 2026-12-03)

- 7.6 GB RAM; about 5 GB available with two chats running.
- One Claude process uses about 300 to 350 MB.
- earlyoom runs with `-m 10 -s 10`: below 10% available memory and 10%
  free swap it sends SIGTERM, preferring ollama and chromium. On 2 Dec it
  killed ollama and a 905 MB python process.
- earlyoom acts at the last moment and picks by its own score. The daemon
  cannot ask it to put a chat to sleep instead, so waiting for earlyoom
  is too late. The daemon has to act before earlyoom does.

## Options

1. **Keep free memory above a floor (recommended).** Every 5 seconds,
   and before a new chat starts, the daemon reads available memory
   (`MemAvailable` in `/proc/meminfo`; memory pressure on macOS). If it is
   below the floor (proposal: 25% of RAM, well above earlyoom's 10%), it
   puts to sleep the chat that has been idle longest, then checks again.
   Before a new chat starts it makes room for about 400 MB first.
   - For: reacts to everything on the machine, including other programs;
     no per-process accounting; stays clear of earlyoom.
   - Against: another program growing can push chats to sleep.
2. **A fixed memory budget for chats.** The daemon adds up the memory of
   every chat's process tree; above the budget (for example 4 GB) the
   longest-idle chat sleeps.
   - For: predictable; other programs never push chats out.
   - Against: does not stop earlyoom when other programs grow; the
     budget has to be tuned per machine.
3. **A maximum number of awake chats** (for example 8).
   - For: simplest.
   - Against: chats differ a lot in size (a chat running a build uses far
     more), so the number is either too low or unsafe.

Options 1 and 2 can be combined: the floor protects the machine, the
budget keeps chats from crowding out other work.

## Rules shared by all options

- Only idle chats sleep: not working, no permission prompt or question
  showing, no child processes still running, keep-awake off. These are
  the existing `ShouldHibernate` checks without the time rule.
- "Longest idle" uses the daemon's existing `lastActivity` (transcript
  write, input, start or wake).
- The time rule stays as a long fallback (proposal: 4 hours) or can be
  turned off, so chats nobody uses still sleep eventually.
- When nothing can be put to sleep and memory is still low, the daemon
  logs it and lets the new chat start; it never kills a working chat.
- Sleeping is cheap to undo: a chat wakes by resuming its transcript, and
  within an hour of its last turn the prompt cache still holds it.

## Open for the owner

- Option: **decided, 1 and 2 combined** (floor 25% of RAM; chat budget to be set per machine).
- Time rule: **decided, removed.** Chats stay awake as long as memory allows, so they stay reachable from the Claude app.
- Scope: **decided, station and the Mac's local daemon.**
- Interval: every 5 seconds, plus before a chat starts or wakes.
