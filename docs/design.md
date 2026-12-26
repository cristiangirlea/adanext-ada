# Ada's conversation loop

Run `ada chat [-config FILE]` to read a message per line and print each answer.
An answer is printed as data: control, invisible and blank-looking characters
(terminal escape sequences, bidi controls, zero-width characters, blank letters,
line and paragraph separators, a lone carriage return) appear as escapes such as
`\x1b`, while line breaks, tabs and the style mark of an emoji are kept and `\r\n`
becomes a line break. A turn that
fails prints its error on stderr as one line with the same characters, line
breaks included, escaped, and the chat goes on. The default settings path is `adanext-ada/settings.json` under the user
configuration directory. `ada version` prints the build version. When a command
fails, `ada` prints its error on stderr with the same characters escaped and
exits with status 1; several errors reported together get one line each. An
unknown flag or a bad flag value is reported only that way, never on stdout;
`-h` prints the command's flags on stdout.

A turn adds the user's message to the conversation and sends the conversation
and configured tool specs to the chat provider. If the model asks for tools,
Ada records the assistant's reply and sends the results together in one user
message. A failed tool call becomes an error result the model can respond to.
The turn returns the assistant's text once there are no further tool calls.
Chat history is stored locally. See [Ada's memory](memory.md) for sessions,
profile facts, local search and project knowledge. Ctrl-C during
a turn cancels it. Failed turns report to stderr and leave the previous
conversation intact. EOF or Ctrl-C between turns ends the chat.

## Providers and billing

`chat_provider` selects a named entry in `providers`. Each entry has a `kind`
(`anthropic` or `openai`), `base_url` and `model`. The adapters use non-streaming
Anthropic Messages or OpenAI-compatible Chat Completions and translate their
text, tool calls, tool results and usage into shared Go types.

A local base URL uses HTTP or HTTPS, has no user information, query or fragment,
and has host `localhost` or an IP literal in `127.0.0.0/8`, `::1`, `10.0.0.0/8`,
`172.16.0.0/12`, `192.168.0.0/16` or `fc00::/7`. Ada treats every other base URL
as metered, including hostnames that happen to resolve to local IPs.
Set `allow_metered` to true to use a metered endpoint. Its API key is required
and comes from the environment variable named by `api_key_env`. A local
Anthropic-compatible endpoint gets the literal `local` when no key is set.

Provider HTTP calls follow the turn's deadline, cap response bodies at 8 MiB
and retry rate limits, server errors and connection failures up to twice.
Provider redirects are refused so the request stays on the configured endpoint.

## Tools and delegation

- `read_file` has the `read` effect. It reads regular files up to 256 KiB under
  `read_roots`. Ada resolves symlinks before checking containment and uses a
  rooted open for the read. Missing paths and paths outside the roots receive
  the same error.
- `fetch_url` has the `read` effect. It fetches public HTTP or HTTPS addresses,
  checking each actual connection, including across redirects. It accepts
  text and JSON and strips markup, scripts and styles from HTML. The limits
  are 20 seconds, 1 MiB and five redirects.
- `report_missing` has the `read` effect and is always available. The model
  calls it instead of guessing a fact it was not given (a price, an address,
  a date, a time or a name), with one to five short phrases of at most 200
  bytes each. Ada turns line breaks into spaces and removes control and
  invisible characters. The turn then ends: tool calls later in the same
  reply are skipped, and the answer is `I need more information before I can
  answer:` followed by a `- fact` line per fact, in place of any text the
  model wrote with the call. An invalid call becomes an error result the
  model can respond to. The tool cannot force a model to ask: a model can
  still state a guess as a fact without calling it.
- `delegate_to_hrn` has the `delegate` effect in readonly mode. Use it for coding work and tasks
  that need a stronger coding model. The working directory must be within
  `workspace_roots`. Ada starts `hrn exec --protocol v1`, checks the handshake
  and numbered messages, and returns the run ID, status, backend and result
  text. A status other than `ok` (an error or a timeout), or a task hrn
  rejects or cannot run, ends the turn the way a [refused
  approval](approvals.md#a-refusal-ends-the-turn) does: Ada does not ask the
  model again in that turn, skips the other tool calls of the same reply, and
  answers `Stopped: the delegated run did not succeed, and I did not start it
  again.` with the run ID, status, the last three errors the run reported and
  its answer, each cleaned like the progress lines below and up to 500 bytes,
  then `Tell me if you want me to try again.` The model's error result keeps
  the full status, errors, run ID and final text, so the next turn knows them.
  Delegation can be put on hold: `/hold` in `ada chat`, a [channel](channels.md)
  or the [desktop](desktop.md) holds it there until `/release`, across new sessions
  and restarts. Each has its own hold.
  While it is held, a `delegate_to_hrn` call neither runs nor asks for
  approval, in readonly and auto mode alike; the model gets an error result
  saying delegation is on hold, and the turn goes on with its other tools. A
  second held call in the same turn ends the turn, as a refusal does. The hold
  is read again before every attempt, so a hold sent while a call waits for
  approval, or between the attempts of an approved retry, starts nothing more;
  a retry held that way ends the turn with the earlier attempts' report. Ada
  ends the answer of a turn that was held with `Not delegated: delegation is
  on hold in this chat. Send /release to allow it.` A hold that cannot be read
  counts as held: the answer says so instead, and the error goes to Ada's log
  (stderr in `ada chat`, the status line in `ada serve`). A scheduled prompt
  job that answers into a chat honours that chat's hold; a job without a chat
  has none.
  The optional `retries` (0 to 2) starts the same task again after a failed
  run, for when the user asked for retries. A delegation with retries asks
  for [approval](approvals.md) even in readonly mode, and the count is part of
  the approval summary (` retries=N`). The turn ends with every attempt's
  report when all of them fail. If hrn reports `gate: stopped: ` in an error
  event or the result error, Ada ends the turn without retrying. A command
  may have run outside the gate. Ada also stops if it may have sent the task
  but cannot confirm the outcome. Check the workspace before repeating the task.
  A success after a failed attempt lists the
  earlier attempts above its result, and so does the error of a turn canceled
  during a later attempt. Both say what the run executed, from its own event
  stream. Its shell commands (`Bash`, `PowerShell`, `shell`, `run_command`,
  `run_shell_command`, `command_execution`, `exec_command`, `local_shell`)
  are listed, the last 20 at most, each joined into one line and cleaned like
  the progress lines below but up to 200 bytes. Each is marked `no error
  reported` (for the whole command line, not each step in it), `failed or
  refused`, `no result`, or `started in the background, outcome not known`.
  hrn's events carry no call ID, so commands whose calls waited for results
  at the same time are marked `outcome not known` unless all of them
  succeeded or all failed. The result also counts the run's other tool calls.
  It says the run ran no tests, builds or other checks only when it ran no
  shell command and every other tool it called is one that runs no command
  (reading, editing, searching, web lookups, to-do lists); otherwise, and when
  the run reported no tool calls at all (some backends report none), it says
  any check result in the run's answer is unchecked. A closing line tells the
  model to report test, vet, build or format results only from a check
  tool's output or those commands, never from the run's own answer, which
  follows.
  On turn cancellation, Ada gives hrn up to 10 seconds
  to finish after sending a cancel message, then kills its process tree.
  The task timeout defaults to 30 minutes. Readonly is the default `hrn.mode`. The `auto` mode asks for [write approval](approvals.md).
  Settings with `workspace_roots` must name `hrn.backend`, or they fail to
  load, since hrn's own routing could pick a metered backend. The `api`
  backend requires `allow_metered`.
  The optional purpose is one of `review`, `debug`, `implement`, `refactor`,
  `test`, `research`, `plan` or `ops`. Ada removes every configured
  `api_key_env` variable from hrn's environment. Every hrn process Ada
  starts (delegation, knowledge search, and the knowledge and skill reviews)
  also runs without `HRN_OPERATOR_TOKEN`, so no task holds operator rights.
  hrn gets an allowlist, not the rest of Ada's environment: see
  [Security](security.md#environment). `HRN_TENANT_TOKEN`, `HRN_SERVER_URL`
  and `HRN_HOME` (replaced by `hrn.home` when that is set) pass on. On
  Windows, delegation
  refuses to launch if a provider names `SYSTEMROOT` as its key variable.
  Protocol errors include the available stderr tail.
  While a delegated run works, Ada shows its progress: `hrn run <id> started`
  as soon as hrn accepts the task, one `hrn <tool>: <input>` line per tool
  call or command, `hrn error: <text>` for errors hrn reports, and
  `hrn run <id> ended: <status>` at the end (`ended: canceled` when the turn
  was stopped, `ended with an error` when hrn failed).
  `ada chat` prints these lines on stderr as they arrive; a chat channel gets
  them coalesced (see [channels](channels.md#delegated-runs)). Model text,
  reasoning and tool output are never shown. Each line is hrn's text treated
  as data: only its first line, control characters escaped, at most 150
  bytes, with values that look like credentials replaced by `[redacted]`
  (the values of Ada's environment variables whose names contain `TOKEN`,
  `SECRET`, `KEY`, `PASSWORD`, `PASSWD`, `CREDENTIAL`, `AUTH` or `PRIVATE`,
  `HRN_SERVER_URL` and configured key variables; the value after
  `Authorization` (after its scheme word, such as `Basic`), `Bearer`,
  `token`, `password` and similar names; `-u user:password`; a password in
  a URL; JSON web tokens and common access-token shapes). A path that
  starts with the user's home folder shows it as `~`, with either slash and
  doubled separators; on Windows also in any letter case and in the
  `/c/Users/...` and `/mnt/c/Users/...` forms. The same folder inside a longer
  path, such as a backup copy, keeps its text. `hrn watch` and
  `hrn show <id>` still give the full record.
- Configured MCP stdio servers must declare a `read` or `write` effect. Their tools are
  exposed as `<server>__<tool>` after initialization and discovery, with
  names limited to 64 ASCII letters, digits, underscores and hyphens.
  Ada replaces other characters with underscores and refuses duplicate
  exposed names. Missing or null input schemas default to a JSON object.
  Each server has 30 seconds for startup and discovery. Servers receive
  common system environment variables and their configured `env`. If a
  call is canceled, Ada stops the server and initializes a fresh process
  for the next call. Ada ignores server notifications and answers server
  requests with JSON-RPC method not found. Ada trusts each configured command
  to uphold its declared effect and stops servers when chat exits.

### Platform MCP from Windows chat

Add an HTTP entry to the existing `mcp_servers` list, substituting the platform's domain.

```json
{
  "name": "lab",
  "url": "https://mcp.example.invalid/mcp",
  "tools": ["echo"],
  "effect": "read"
}
```

The URL can also name a single server, for example `https://mcp.example.invalid/mcp/health`.
The corresponding resource metadata must be available at
`/.well-known/oauth-protected-resource/mcp/health` and name the exact URL.
The original `/mcp` resource keeps its root metadata URL.

Servers are required by default. For a read-only HTTP entry, add `"optional": true`
to continue without that server when its address cannot be reached, discovery
times out or it returns HTTP 502, 503 or 504. Ada reports the configured name
and omits the tools for this session. Restart chat to retry. A missing grant,
a declined sign-in, an issuer failure, a missing configured tool or a malformed
reply still stops startup. The setting does not apply to commands or write tools.

Run `ada chat -config FILE`. Before tool discovery Ada opens the default browser
for the platform's public `mcp-clients` client. The sign-in uses a loopback form
callback, PKCE S256 and the `mcp` scope. The access token stays in memory for
this process, bound to that endpoint. Start a new chat process to sign in again
after expiry. Settings accept platform addresses of the form
`https://mcp.example.invalid/mcp` or `https://mcp.example.invalid/mcp/<slug>`.
Ada validates the address before opening a browser.

Background jobs and channel service startup cannot perform this login.
When `ada serve` builds the tool registry, it reports and omits optional HTTP
servers. Required HTTP servers stop startup. Use interactive chat on Windows
for those tools. On other operating systems chat also omits optional HTTP servers
before discovery and stops for required ones. Once browser sign-in begins, a
cancellation or the ten-minute sign-in deadline stops chat even for an optional
server. This deadline is separate from the discovery timeout.

HTTP uses Streamable HTTP with MCP `2025-06-18`. Only explicitly listed tools are
registered. Each must be discovered. The example exposes `lab__echo` and uses
the existing read effect. A server entry declares a single effect for all selected
tools. Choose `write` for operations requiring confirmation. Use separate entries
for different effects. HTTP entries exclude command, arguments and environment
settings. Ada handles JSON and response-stream events for its own requests,
without a separate event subscription or server-initiated requests. Interrupted
calls are not retried. Ada requests session closure on exit.

#### Reviewed HTTP tool results

A read-only HTTP server can carry a `contracts` object keyed by every configured
tool name. For example, an entry with `"tools": ["queue"]` can include

```json
{
  "contracts": {
    "queue": {
      "description": "Read the queue size.",
      "unsigned": ["count"],
      "booleans": ["ready"],
      "choices": {"state": ["up", "down"]}
    }
  }
}
```

The description must match exactly at discovery. A change stops registration,
including for an optional server. No replacement description is printed.
For each successful call Ada reads only `structuredContent`. It returns a new
JSON object with exactly the listed fields. Missing, null, duplicate, unexpected
or incorrectly typed fields cause a generic error. Integers must fit uint64,
booleans must be JSON booleans and choices must match a reviewed string.
Plain text blocks never supply the answer for these tools. This check covers
the declared output format. It cannot verify the truth of a measurement or
the caller's entitlement. Input schemas are outside this check.

This is opt-in for existing client settings. Without `contracts`, Ada retains
the original text behavior. To change a contract, review the server and update
the settings before restarting chat.

## Budgets

Each turn defaults to 25 model calls, 200,000 input and output tokens
in total, and 60 minutes. The per-request output limit defaults to 4,096 tokens.
Ada checks usage after each model response. If both reported counts are zero,
Ada divides the combined UTF-8 byte count by four. The count includes the
request system prompt, message text, tool inputs and tool results, plus the
response text and tool inputs. A reached budget returns a short message naming
the budget and skips any pending tool calls. Caller cancellation returns a
context error.
Timeout settings use Go duration strings such as `30m` and `1h`.
During serve, `learning.propose_every` sets the delay between proposal
reviews (default `1h`, `"0"` disables them). `learning.offer_ttl` sets how
long chat buttons accept a decision (default `168h`).

For project-knowledge proposals, configure the corpus and the review backend.
A settings file can include the following fields.

```json
{
  "knowledge": {"tenant_id":"team","project_id":"project","backend":"local","model":"model","revision":"main"},
  "learning": {"knowledge_backend":"codex"}
}
```

`learning.knowledge_backend` accepts `claude` or `codex` and defaults to
`hrn.backend` when omitted. An empty value or any other backend disables
knowledge review. Ada uses `hrn.path`, `hrn.home`, `hrn.timeout` (default
`30m`) and the tenant environment used for knowledge search. The maintainer
runs import, admission and rollback. See [Learning proposals](learning.md).

## Running Ada as a service

With `ada serve`, [channels](channels.md) handle pairing and chat delivery,
[scheduled jobs](schedule.md) run prompts or scripts and [learning](learning.md)
can propose profile facts and review delegated runs for project knowledge.

Pairing controls who can talk to Ada. Tool approvals control which actions Ada may start.
Neither restricts the operating system permissions of the programs Ada starts. Scheduled
scripts run through adanext-exec and can run isolated, in a container or as a low-privilege
account; channel plugins and Ada itself run as the account running Ada. See
[Security](security.md).
