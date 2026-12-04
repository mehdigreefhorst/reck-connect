# Deploying the inbox batch on the station

The one place for the steps, in order, and the checks after. Nothing here has been run: the user
decides when. Restarting the daemon stops every open chat (they come back as closed chats, which
can be resumed). A station reboot restarts the daemon anyway.

## What is in the batch

The live daemon was built from `~/src/reck-connect` at `3e715d8` (#207). A POST to `/inbox/probe`
answers `unauthorized`, which shows that #226 is not live.
Everything merged to `main` since then goes in, among it the inbox series:

- #221: open_chat confirms that a first message was submitted (Phase 0)
- #223: orchestrator chats get real chat ids (Phase 1)
- #226: the inbox store and `POST /inbox/{name}` (Phase 2)
- #239: delivery, the Reck channel plugin, and reports going into the orchestrator's inbox (Phase 3)
- Phase 4 (orchestrator inbox tools), and Phase 5 if it is merged by then. Without Phase 4 there
  is no tool to create an inbox or a key, so the end-to-end check below needs it.

Other PRs merged in the same window (#209, #210, #214, #216, #217, #225, #229, #230, #232, #234)
come along too.

## Steps

```bash
# 1. Update the build checkout (it should be clean).
cd ~/src/reck-connect
git status --short
git pull --ff-only origin main

# 2. Allowlist the Reck channel (root, once). Check the JSON first: a broken
#    drop-in stops every Claude start.
python3 -m json.tool ops/claude-plugin/reck-channels.json
sudo install -D -m 0644 ops/claude-plugin/reck-channels.json \
  /etc/claude-code/managed-settings.d/reck-channels.json

# 3. Build, install the plugin, restart the daemon (this is the restart).
./ops/install-station-linux.sh

# 4. (Or reboot the station now instead of relying on step 3's restart.)
```

Step 2 comes before step 3 so that the first Claude chats after the restart already start with
the channel. If it comes later, chats started in between get notices typed in; they pick up the
channel when they are next started.

### What the allowlist replaces

Setting `allowedChannelPlugins` replaces Anthropic's default approved channel list (the official
channel plugins: Telegram, Discord, iMessage and the fakechat demo) with Reck's alone. None of
those is installed on the station, so nothing in use stops working. To allow one later, add it
to the same file. To undo, run
`sudo rm /etc/claude-code/managed-settings.d/reck-channels.json` and restart the chats: Reck then
types notices in instead.

## Live checks after

1. The daemon is up and the inbox and channel are on:
   ```bash
   systemctl --user status reck-stationd --no-pager | head -5
   journalctl --user -u reck-stationd -b --no-pager | grep -E "inbox ready|claude chats start with the reck channel"
   ```
   Both lines appear.
2. The inbox refuses a post with no key, and answers the right way:
   ```bash
   curl -s -X POST http://127.0.0.1:7315/inbox/probe -d '{}'; echo
   ```
   It says `unknown inbox or wrong key`, not `unauthorized`.
3. The plugin is installed:
   ```bash
   claude plugin list 2>/dev/null | grep -A2 "reck@reck"
   ```
   It is listed and enabled.
4. A new Claude chat starts with the channel. Open a chat in any project, then:
   ```bash
   ps -eo args | grep -c -- "--channels plugin:reck@reck"
   ```
   The count is at least 1. In that chat, `/mcp` lists `plugin:reck:reck` as connected, with no
   startup notice that the plugin is not on the approved list.
5. End to end. Ask the orchestrator to:
   - create an inbox `smoke`;
   - subscribe that chat;
   - make a sender key for `smoke` (it shows the key once).

   Then:
   ```bash
   KEY=rk_...   # the key it showed
   curl -s -X POST http://127.0.0.1:7315/inbox/smoke -H "Authorization: Bearer $KEY" \
     -H 'Content-Type: application/json' -d '{"from":"smoke","title":"hello","ref":"smoke:1"}'; echo
   ```
   - The answer is `202` with an id.
   - Within about 45 s the chat gets a notice ("1 new: 1 in smoke. Read them with read_inbox."),
     calls `read_inbox` and asks you before acting.
   - The same curl again answers `{"id": ..., "duplicate": true}` and nothing new arrives.
   - Afterwards, ask the orchestrator to revoke the key and pause or forget `smoke`.
6. Reports. Have the orchestrator give a chat a small task. When it finishes, the orchestrator
   gets a notice ("1 new: 1 report") and reads the report with `read_inbox`. There should be no
   `[reck report]` typed text.
7. Typed fallback (optional). Subscribe a Codex chat to `smoke` and post again. The messages are
   typed into it as `[reck inbox] ...` lines.
8. The earlier PRs:
   - #221: `open_chat` with a first message reports it as sent only once the chat took it.
   - #223: the orchestrator's `list_chats` shows chat ids, and `GET /chats` lists the
     orchestrator's own chat.

If a check fails, the journal (`journalctl --user -u reck-stationd -b`) has a line for each
delivery (`inbox: ...`).

## Rolling back

```bash
cd ~/src/reck-connect && git checkout 3e715d8 && ./ops/install-station-linux.sh && git checkout main
```

This builds the old daemon again. The inbox files in the sessions directory stay but are not
used. Removing the allowlist is the line above under "What the allowlist replaces".
