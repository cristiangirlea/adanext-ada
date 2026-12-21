# Chat channels

A channel is a separate executable. Install the binary built for your OS and
its matching `channel.json` together in a directory you control. Use one
directory per channel. Get both files from the same version of
[adanext-channels](https://github.com/cristiangirlea/adanext-channels).
On Unix, give the binary execute permission. Set the environment variable
named by the manifest before starting Ada.

Add channels to your existing provider settings. For example, a Telegram
installation could use this entry (use the actual executable path on Windows).

```json
{
  "channels": [{
    "name": "telegram",
    "path": "/opt/ada/telegram/ada-channel-telegram",
    "enabled": true,
    "allow": [],
    "groups": false
  }]
}
```

Run `ada channels [-config FILE]` to check paths, manifests and which binaries
are present. Each manifest accepts `name`, `label`, `secret_env` and `hosts`.
The configured name, manifest name and v2 channel handshake must agree. A
plugin receives the common system variables used for MCP and its own declared
secret. Configured provider key variables are excluded. A manifest whose
`secret_env` names an hrn variable (any name starting `HRN_`, such as
`HRN_OPERATOR_TOKEN` or `HRN_TENANT_TOKEN`; on Windows in any case) is refused
and its plugin does not start, so no plugin is handed hrn's tokens. So is one
whose `secret_env` names a variable Ada passes to other programs (`PATH`,
`HOME`, a proxy, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, any `LC_`
name; see [Security](security.md#environment)), since that program would get
the plugin's token too. Two enabled channels whose manifests name the same
`secret_env` both fail to start, so neither plugin gets the other's token. A plugin
still runs as the same user as Ada (see
[Security](security.md#what-it-does-not-cover-yet)). The hosts list
documents intended network destinations: each entry is an exact host name or
`*.` and a domain of at least two labels, matching exactly one label before it
(`*.discord.gg` matches `gateway-us-east1-b.discord.gg`, not `a.b.discord.gg`).
A manifest with any other entry is refused and its plugin does not start.

A channel's `egress` setting runs its plugin through a proxy on this computer's
loopback, started for each run of the plugin on a free port, that opens tunnels
only to port 443 of the hosts in `channel.json`, at the public addresses their
names resolve to:

| `egress` | The proxy |
|---|---|
| empty (the default) | None: the plugin connects directly, as before. |
| `ada` | Ada's own, in Ada's process. |
| `gate` | adanext-exec's (`adanext-exec egress`, the gate in the `exec` setting), run as you, which writes a line to the gate's own audit for every tunnel. |

Ada hands the plugin the proxy in `ADA_CHANNEL_PROXY`, and the plugin sends every
connection through it. Each connection the proxy refuses shows in the status
output (`telegram egress proxy refused "..."`), with the plugin's secret shown as
`[redacted]`. If the proxy cannot start (no hosts in `channel.json`, no gate for
`gate`, or a gate without `egress`), the plugin does not start; a
proxy that ends while its plugin runs stops the plugin, which restarts with a
new one. A manifest whose `secret_env` names `ADA_CHANNEL_PROXY` is refused.
This needs plugins from an adanext-channels release that reads the variable;
an older plugin ignores it and connects directly. The plugin runs as you, so
the proxy holds it as far as it uses the proxy: a plugin that dialled out
itself would not be stopped. A Matrix homeserver on a port other than 443
cannot be reached through it. `ada channels` shows each channel's `egress`.

Run `ada serve [-config FILE]` to start enabled plugins. Status goes to stderr.
Only one serve or chat process can write sessions in a data directory. Ctrl-C
or SIGTERM on Unix cancels active turns and closes plugin stdin. Ada kills a
plugin tree that is still running after four seconds. A missing or mismatched
manifest or an incompatible handshake stops that channel. Serve continues until
all enabled channels have failed or it receives a shutdown signal. With the
[desktop pages](desktop.md) on, it also continues after every channel has failed.

## Pairing and conversations

An unknown sender gets a six-character code once per ten minutes. On your
computer, run `ada pair [-config FILE] CODE` to link that sender ID on that
channel to the owner. Codes expire after ten minutes. Run
`ada unpair [-config FILE] CHANNEL SENDER` to remove a link. Entries in
`allow` are linked to the owner whenever serve starts. Ada records links it
creates this way in `channels/<name>/allow.json`. Removing an entry revokes
its link on the next start. Links made with `ada pair` survive allow-list edits.

By default, only chats explicitly identified as private are processed.
With `groups: true`, pairing still applies to each sender.
Replies and approval prompts are visible in
the originating chat. Linked identities share the user's active session and
take turns in order. Send `/new` to start a session or `/stop` from any paired
channel to cancel the current turn. `/stop` also drops the user's messages that
were waiting behind that turn, `/new` included, from every channel linked to
that user, so they never come back as new requests, now or after a restart;
the reply says how many were dropped. The [desktop](desktop.md) counts as one
more place: `/stop` there and `/stop` here each end the other's turn and drop
the other's waiting messages.
Send `/hold` to keep Ada from delegating for you in that chat until you send
`/release` (see [delegation](design.md#tools-and-delegation)). Both are
answered at once, even during a turn, and a hold applies to the running turn's
next delegation. The hold belongs to you in that chat: it outlasts `/new`, idle
sessions and restarts, and a hold in one chat does not hold another. If Ada
cannot change the hold, the reply says so and the channel keeps serving. `ada
chat` and the desktop take the same two commands, each with a hold of its own.

When a tool needs approval, Ada sends its summary with **Approve** and **Deny**
buttons. Only the original sender in the same channel and chat can answer that
prompt. Typed text cannot grant approval. Control, invisible and blank-looking
characters in the summary appear as escapes such as `\u202e`. The deadline is `approvals.timeout`.
`ada approvals` shows the decision and the channel that made it.

When groups are disabled, Ada can offer [learning proposals](learning.md)
in the session's most recent chat if its origin was recorded as private and
the sender is still linked to the same user. Older origins without a chat
type and group chats leave proposals for the CLI, and so does a session last
used in the terminal or on the desktop. While a plugin reconnects,
Ada queues eligible offers in its outbox and rechecks them before delivery.
The **Keep** (or **Keep anyway**) and **Forget it** buttons survive a serve
restart until the offer expires or the proposal is decided. If the profile
refuses a keep, Ada replies in that chat with a short reason and leaves the
proposal pending.

## Delegated runs

When a turn delegates coding work to hrn, the chat sees the run while it
works, as replies to the message that asked for it. The plugin protocol cannot
edit a sent message, so Ada coalesces the [progress lines](design.md#tools-and-delegation):
one message with the run ID as soon as hrn accepts the task, at most two
updates at least a minute apart with the steps since the last message, and
one message when the run ends. A message shows at most five lines and says
how many earlier steps it left out. The answer follows as usual.

## Delivery and recovery

Under `data_dir/channels/<name>/`, Ada syncs each inbound to `inbox.jsonl`
before acknowledging it. Replays of that ID receive another acknowledgement
and skip processing. A plugin restart leaves queued and running turns in Ada.
Ada marks each inbound processed when its turn finishes. After Ada restarts,
Ada queues unfinished messages from currently paired senders across all channels
before starting the plugins. It uses the stored receive time, then channel name,
then journal order. If shutdown interrupted a turn before Ada saved its answer
in the session, the turn restarts from the beginning and tools may ask for
approval again. Once Ada saves the answer, it sends that answer on recovery
without running the turn twice. A replayed `/new` reuses the session it created.

Ada records outgoing deliveries and outcomes in `outbox.jsonl`. After a
disconnect, outstanding deliveries keep their IDs. Restarting Ada discards
approval prompts from its previous run. Startup compacts both journals,
retaining unfinished messages, pending deliveries with their retry state,
and the most recent 10,000 inbound IDs for duplicate detection. A service can
show a duplicate if its plugin cannot recognize a previous send with the same ID.
Rate-limited sends wait for the requested delay, with up to three tries.
Other delivery failures are terminal. Ada retries a plugin exit, a handshake
timeout, or a launch failure after an earlier successful launch. Backoff starts
at one second and doubles after short-lived attempts, up to one minute.
