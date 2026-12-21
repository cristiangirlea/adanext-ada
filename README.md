# adanext-ada

**Problem.** Coding agents can finish a task, but the context, commands, and check results are hard to recover when you pick the work up later.

**Who it’s for.** Developers juggling several repositories who want to resume work from the terminal or a chat app.

**When to use it.** Keep using Codex or Claude Code for coding. Ada keeps the conversation, delegates through Harness, reports the run's checks, and asks before actions it classifies as writes or sends.

Ada is a personal agent for the terminal and chat apps. Use `ada chat` for a conversation
or `ada serve` to run chat plugins and scheduled jobs. Ada can remember facts, search earlier
conversations and delegate coding tasks to [hrn](https://github.com/cristiangirlea/harness).

- **Model access.** Choose a local or hosted model. Metered providers require explicit opt-in.
- **Chat access.** [Channel plugins](https://github.com/cristiangirlea/adanext-channels) run as
  separate programs. Ada checks pairing and allowlists to decide who can talk to her.
- **Execution permissions.** Ada requires approval for tool calls it classifies as writes or sends.
  For MCP tools, Ada trusts the effect configured for the server. Delegation defaults to
  `readonly`. A delegation alone does not guarantee a separate branch or passing checks.
  [Scheduled scripts](docs/schedule.md) run through
  [adanext-exec](https://github.com/cristiangirlea/adanext-exec), with the permissions of the
  account running Ada unless you turn on [isolation](docs/security.md#isolation). Only
  configure programs you trust.

## Status

### Released in v0.1.1

The [latest release](https://github.com/cristiangirlea/adanext-ada/releases/tag/v0.1.1)
is source only. Install it with `go install` as shown below. The linked guides describe
the current source, including changes since that release.

| What you can do | Guide |
|---|---|
| Chat with a model, use stdio MCP tools and delegate to hrn | [Conversation and tools](docs/design.md) |
| Resume a session, recall profile facts and search project knowledge | [Memory](docs/memory.md) |
| Pair a chat account and control who can reach Ada | [Channels](docs/channels.md) |
| Review requests to write or send a message | [Approvals](docs/approvals.md) |
| Run recurring prompts and local scripts | [Scheduled jobs](docs/schedule.md) |
| Review proposed changes to memory and coding skills | [Learning](docs/learning.md) |

### Unreleased on main

Go callers can use [`memory.BriefReader`](docs/memory.md#cited-project-briefs-for-go-callers)
to build a cited project brief from approved evidence. The current source also lets Go callers select the
newest approved check by trusted run order. It reports missing or conflicting outcomes
separately rather than substituting an older pass. The caller must supply fresh evidence and
check access on each read. Reopening a citation fails if the record changed or access was lost.

To include selected Markdown files, use
[`memory.ProjectBriefReader`](docs/memory.md#read-approved-markdown-from-a-project).
The host supplies an authorized project root, approved line ranges and file digests.
Editing even an unquoted line invalidates the selection. Neither reader adds a chat
command or a desktop view. Run both examples and their tests from a checkout with
`go test -count=1 -v -run Brief ./memory`.

Ada also reports delegated work in progress. A failed delegation ends the turn with a report
once any approved retries are exhausted. `/hold` keeps Ada from delegating in a chat until
`/release`. See [delegation](docs/design.md#tools-and-delegation)
and the [changelog](CHANGELOG.md).

Scheduled scripts run only through the adanext-exec gate, every program Ada starts gets an
allowlist of environment variables, and script jobs can run isolated: in a container that
reaches only the hosts a job lists, or as a low-privilege account. See
[Security](docs/security.md).

### Open work

- [Connect selected MCP tools over HTTP](https://github.com/cristiangirlea/adanext-ada/issues/89).
- [Run delegated hrn work through adanext-exec, and isolated](https://github.com/cristiangirlea/adanext-ada/issues/8).
- [Bring Ada into AdaNext OS and hrn watch](https://github.com/cristiangirlea/adanext-ada/issues/9).

[Issue #1](https://github.com/cristiangirlea/adanext-ada/issues/1) tracks the full plan.

## Quick start

For a conversation, you need Go and a model endpoint. A source build uses the Go version
in `go.mod`. A local OpenAI-compatible server (for
example llama.cpp's `llama-server`) needs no key and no billing.

1. Install a release, or build from a clone. `go install` writes to `$(go env GOBIN)`, or
   `$(go env GOPATH)/bin` when that is empty; that folder must be on your PATH.

   ```bash
   go install github.com/cristiangirlea/adanext-ada/cmd/ada@v0.1.1
   ada version

   go build ./cmd/ada            # in a clone: writes ada, or ada.exe on Windows
   ./ada version
   ```

2. Write `adanext-ada/settings.json` under your user configuration directory
   (`%APPDATA%` on Windows, `~/Library/Application Support` on macOS, `~/.config` on Linux),
   or pass another file with `-config FILE`:

   ```json
   {
     "providers": [
       {"name": "local", "kind": "openai", "base_url": "http://127.0.0.1:8081", "model": "my-model"}
     ],
     "chat_provider": "local"
   }
   ```

   `base_url` is the server's origin: Ada adds `/v1/chat/completions` (or `/v1/messages` for
   `kind` `anthropic`) itself. Any endpoint other than `localhost` or a loopback or private IP
   address (a hostname counts as metered even on your own network) also needs
   `"allow_metered": true` and `api_key_env`, the name of the environment variable that holds
   its key. Use a name of its own: a system variable such as `PATH` or `LANG` is refused.

3. Chat, one message per line. Ctrl-C cancels a running turn; Ctrl-C between turns or end of
   input quits:

   ```bash
   ada chat              # ./ada in a clone; -new starts a new session, -resume ID continues one
   ```

`ada serve` runs the channel plugins, scheduled jobs and the learning-proposal sweep. It can
also let you talk to Ada and manage her records [in your browser](docs/desktop.md), which is off
by default. Only one `ada chat` or `ada serve` can use a data directory at a time. Run `ada` alone
for the full command list.

## A real run

Recorded on 2026-11-26 with a local Gemma 4 26B model served by `llama-server`, a fresh data
directory, `read_roots` set to a `notes` folder holding one `todo.txt`, and `ada` on the PATH.
Messages were piped in, so they are not echoed; the answers are the model's, unedited, and the
commands are shown in the order they ran.

```console
$ printf '%s\n' "Hi Ada, what can you do? Two sentences." \
    "What is on my shopping list in todo.txt in my notes folder?" | ada chat -config settings.json
Session 20261126T203251-JAYQNJNHDEXU7YR2KSXIH47QDT
I can assist you with a wide range of tasks, such as answering questions, writing creative content, and solving complex problems. I can also help with coding, translating languages, and summarizing information to make your work more efficient.
Your shopping list in `todo.txt` is: milk, eggs, and coffee beans.
```

The second answer came from the `read_file` tool. Everything stays in the local data directory,
where the CLI can list and search it:

```console
$ ada sessions -config settings.json
20261126T203251-JAYQNJNHDEXU7YR2KSXIH47QDT	2026-11-26T20:33:14.5433379Z	cli/local/owner	Hi Ada, what can you do? Two sentences.
$ ada profile -config settings.json add "Prefers short answers"
Q5353LEKVA3HOLER2L3MFLE76V
$ ada profile -config settings.json list
Q5353LEKVA3HOLER2L3MFLE76V	Prefers short answers
$ ada search -config settings.json coffee
session:20261126T203251-JAYQNJNHDEXU7YR2KSXIH47QDT#4  session  2026-11-26T20:33:14.5433379Z  excerpt of an earlier message from a tool result
> Shopping: milk, eggs, coffee beans.

session:20261126T203251-JAYQNJNHDEXU7YR2KSXIH47QDT#5  session  2026-11-26T20:33:14.5433379Z  excerpt of an earlier message from Ada
> Your shopping list in `todo.txt` is: milk, eggs, and coffee beans.
```

A later `ada chat` within `session_idle` (12 hours by default) continues the same session:

```console
$ echo "Which file did you read for me earlier?" | ada chat -config settings.json
Session 20261126T203251-JAYQNJNHDEXU7YR2KSXIH47QDT
I read `notes/todo.txt`.
```

## Documentation

- [Conversation loop, providers and tools](docs/design.md)
- [Connect Windows chat to an HTTP MCP server](docs/design.md#platform-mcp-from-windows-chat), including optional read-only services and [reviewed tool results](docs/design.md#reviewed-http-tool-results).
- [Memory: sessions, profile, search, knowledge](docs/memory.md)
- [Channels and pairing](docs/channels.md)
- [Approvals](docs/approvals.md)
- [Scheduled jobs](docs/schedule.md)
- [Desktop pages](docs/desktop.md)
- [Learning](docs/learning.md)
- [Security: commands and isolation](docs/security.md)

Part of the AdaNext tools, with [AdaNext OS](https://github.com/cristiangirlea/adanext-os) as
the desktop. Contributors and agents: read [AGENTS.md](AGENTS.md) first.

MIT licensed.
