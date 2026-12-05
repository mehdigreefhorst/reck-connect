# Deploying the inbox batch on the station

The one place for the steps, in order, and the checks after. Nothing here has been run: the user
decides when. Restarting the daemon stops every open chat (they come back as closed chats, which
can be resumed). A station reboot restarts the daemon anyway.

## What is in the batch

The live daemon was built from `~/src/reck-connect` at `3e715d8` (#207). A POST to `/inbox/probe`
answers `unauthorized`, which shows that #226 is not live. Everything merged to `main` since then
goes in. The inbox series:

| PR | Phase | What |
|---|---|---|
| #221 | 0 | `open_chat` confirms that a first message was submitted |
| #223 | 1 | orchestrator chats get real chat ids |
| #226 | 2 | the inbox store and `POST /inbox/{name}` |
| #239 | 3 | delivery after 45 s, the Reck channel plugin, reports into the orchestrator's inbox |
| #241 | 4 | the orchestrator's inbox tools, with inbox and key ownership |
| #245 | 5 | the Inbox view and its routes |
| #246 | 6 | the complete sender contract |
| #248 | #243 | chats the orchestrator opens start on Opus with remote control (user's decision: "Opus by default"); configurable per project and per `open_chat` |

Also merged in the same window: #209, #210, #214, #216, #217, #225, #229, #230, #232, #234.

## Steps (tonight, with the station reboot)

The orchestrator plans the moment with the user. Nothing here is run by an agent.

**Order, and why.** The station reboots tonight anyway, for the USB adapter fix the hub chat
needs. So: install first, allowlist second, then that one reboot. The reboot then starts
everything on the new build: the daemon, the orchestrator, and every Claude chat with the channel
allowed. No separate `systemctl --user restart` is needed. One catch: the install script itself
restarts the daemon once at its end (it always does), so **open chats stop at step 2, not
step 4**. Wrap up running work before step 2. Closed chats come back as closed chats and can be
resumed after the reboot.

```bash
# 1. Update the build checkout (it should be clean).
cd ~/src/reck-connect
git status --short
git pull --ff-only origin main        # main at 780d138 (#248) or later

# 2. Build and install: daemon, launcher and the Reck channel plugin.
#    The script restarts the daemon once here; every open chat stops.
./ops/install-station-linux.sh

# 3. Allowlist the Reck channel (root, once). Check the JSON first: a
#    broken drop-in stops every Claude start.
python3 -m json.tool ops/claude-plugin/reck-channels.json
sudo install -D -m 0644 ops/claude-plugin/reck-channels.json \
  /etc/claude-code/managed-settings.d/reck-channels.json

# 4. The one reboot, together with the USB adapter fix. The daemon comes
#    back on its own (systemd user unit with linger), and so does the
#    orchestrator; chats started from now on have the channel.
sudo reboot
```

**On the laptop (the user).** Rebuild the Reck app, so it has the Inbox view (tray button), the
new permission labels and Settings → Orchestrator → New chats. Do it from a local clone on the
laptop, not the `~/reck/projects/reck-connect` mount (that leaves out `node_modules`):

```bash
git pull --ff-only origin main
./ops/build-app.sh --install
```

Any time after step 1. The old app keeps working against the new daemon in the meantime; it just
lacks those three things.

Without a reboot, step 4 would be `systemctl --user restart reck-stationd`. Chats started
between steps 2 and 3 have no channel until they are next started, and get notices typed in.

### What the allowlist replaces

Setting `allowedChannelPlugins` replaces Anthropic's default approved channel list (the official
channel plugins: Telegram, Discord, iMessage and the fakechat demo) with Reck's alone. None of
those is installed on the station, so nothing in use stops working. To allow one later, add it
to the same file. To undo, run
`sudo rm /etc/claude-code/managed-settings.d/reck-channels.json` and restart the chats: Reck then
types notices in instead.

## Live checks after

1. The daemon is up, with the inbox and the channel:
   ```bash
   systemctl --user status reck-stationd --no-pager | head -5
   journalctl --user -u reck-stationd -b --no-pager | grep -E "inbox ready|claude chats start with the reck channel"
   ```
   Both lines appear.
2. The inbox route is live:
   ```bash
   curl -s -X POST http://127.0.0.1:7315/inbox/probe -d '{}'; echo
   ```
   It answers `unknown inbox or wrong key`, not `unauthorized` as before.
3. The plugin is installed, and the allowlist is in place:
   ```bash
   claude plugin list 2>/dev/null | grep -A2 "reck@reck"
   ls -l /etc/claude-code/managed-settings.d/reck-channels.json
   ```
4. Claude chats start with the channel. After the reboot the orchestrator is up again; open any
   chat as well, then:
   ```bash
   ps -eo args | grep -c -- "--channels plugin:reck@reck"
   ```
   The count is at least 1. In a chat, `/mcp` lists `plugin:reck:reck` as connected, and no
   startup notice says the plugin is not on the approved list.
5. End to end. Ask the orchestrator to:
   - create an inbox `smoke` and subscribe itself (`me`) and one chat;
   - make a sender key for `smoke` (it shows the key once).

   Then:
   ```bash
   KEY=rk_...   # the key it showed
   curl -s -w ' %{http_code}\n' -X POST http://127.0.0.1:7315/inbox/smoke -H "Authorization: Bearer $KEY" \
     -H 'Content-Type: application/json' -d '{"from":"smoke","title":"hello","ref":"smoke:1"}'
   ```
   - The answer is `202` with an id.
   - Within about 45 s both chats get a notice ("1 new: 1 in smoke. Read them with read_inbox.")
     and ask before acting.
   - The same curl again answers `200` with `"duplicate": true`, and nothing new arrives.
6. Reports. Have the orchestrator give a chat a small task. When it finishes, the orchestrator
   gets "1 new: 1 report" and reads it with `read_inbox`. No `[reck report]` text is typed in.
7. The Inbox view (rebuilt app). The tray button opens it. `smoke` shows its two chats as "all
   read", and the message lists both under "read". Switch one chat to "Act on them" and back.
8. Clean up: ask the orchestrator to revoke the `smoke` key and pause `smoke`.
9. New chats start on Opus (#248). Ask the orchestrator to open a chat in any project, then:
   ```bash
   ps -eo args | grep -- "--model opus" | grep -c -- "--remote-control"
   ```
   The count is at least 1, and the chat itself shows Opus. In the rebuilt app,
   Settings → Orchestrator → New chats shows "Every project: opus, on".
10. The earlier PRs:
   - #221: `open_chat` with a first message says it was sent only once the chat took it.
   - #223: the orchestrator's chat appears in `GET /chats`, with an id.
11. For the CyborgStudio hub: have the orchestrator create its inbox (for example `git-hub`) and a
    key labelled "CyborgStudio git hub", subscribe the orchestrator itself, and pass the key to
    the hub's chat with `docs/reference/inbox.md`.

If a check fails, look at delivery state first: `GET /inboxes` (with the daemon token) or the
Inbox view shows each chat's read position and unread count. The journal
(`journalctl --user -u reck-stationd -b | grep '"inbox: '`) logs only problems, not each delivery:
a chat that is gone, a channel notice that failed or went unread (and was typed in instead), a
typed delivery that failed, a failed mark-read. No such lines with messages read means delivery
went through the channel.

## Rolling back

```bash
cd ~/src/reck-connect && git checkout 3e715d8 && ./ops/install-station-linux.sh && git checkout main
```

This builds the old daemon again. The inbox files in the sessions directory stay but are not
used. Removing the allowlist is the line above under "What the allowlist replaces".
