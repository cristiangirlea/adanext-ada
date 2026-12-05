# Security

What stands between Ada and your computer, and what does not. The operating system is the real
boundary; the rest is checks that stop plausible accidents.

## Commands

Every command a script job runs goes through
[adanext-exec](https://github.com/cristiangirlea/adanext-exec): Ada starts
`adanext-exec run --agent ada --session schedule:<job> --timeout <timeout> -- <program> <args...>`,
never the program itself. The gate's policy allows or refuses the command, the gate kills the
command's whole process tree at the timeout, and it writes one audit line per command in its
state directory (`%LocalAppData%\adanext-exec\audit` on Windows, `~/.local/state/adanext-exec/audit`
or `$XDG_STATE_HOME` on Linux, `~/Library/Application Support/adanext-exec/audit` on macOS).

Settings:

```json
"exec": {
  "path": "adanext-exec",
  "policy": "/absolute/path/to/policy.json"
}
```

`path` is the binary, looked up in `PATH` when it is a name (default `adanext-exec`); on Windows
it may not be a batch file. `policy` is an optional policy file and must be an absolute path;
without it the gate uses its own default (`policy.json` in its config directory, or its built-in
rules). The policy has no one to ask: a command the policy answers `ask` about is refused, as a
refusal is.

Before each command Ada asks the gate for a decision on a harmless command
(`adanext-exec check --json`) and runs nothing when the binary is missing, does not answer
`adanext-exec/1`, or cannot use the policy. There is no setting that starts a script without the
gate.

A gate code counts as the gate's only when the gate's own message ends the command's standard
error, or, for 124, when the command ran its whole timeout: a script may exit with the same codes
itself. The audit line is the record of what happened.

Ada waits ten seconds past the timeout for the gate to stop the script and write its audit line,
then kills the gate's process tree itself.

## Environment

Every process Ada starts gets an allowlist of variables, never Ada's whole environment, so a
key or token reaches a program only when that program is named as needing it:

| Program | Gets |
|---|---|
| Script jobs, learning's git, MCP servers | The system variables a program needs to start and find its files: `PATH`, `PATHEXT`, `SystemRoot`, `SystemDrive`, `windir`, `ComSpec`, `TEMP`, `TMP`, `TMPDIR`, `HOME`, `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, `LANG`, `LC_ALL`. An MCP server also gets the `env` its settings give it; git also gets `LC_ALL=C`; the gate also gets `XDG_CONFIG_HOME` and `XDG_STATE_HOME`. |
| A channel plugin | The system variables and its own `secret_env`. |
| hrn | The system variables; what hrn passes to the agents it runs (the user, the terminal, proxies, where each agent and toolchain keeps its files, Windows' program folders, the gemini and agy project and login settings, the claude model names); its own `HRN_` settings and Git Credential Manager's `GCM_` settings; `HRN_TENANT_TOKEN` and `HRN_SERVER_URL` for knowledge search; and `CLAUDE_CODE_OAUTH_TOKEN`, the claude plan login. Only with `allow_metered`: the API keys (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `GEMINI_API_KEY`, `GOOGLE_API_KEY`) and where claude would send a per-token key (`ANTHROPIC_BASE_URL`, the Bedrock, Vertex and Foundry addresses, regions and profiles). |

Every configured `api_key_env` is removed from all of them. An `HRN_` name that looks like a
credential (`TOKEN`, `KEY`, `SECRET`, `PASSWORD`, `CREDENTIAL`, `AUTH`) or holds an address
(`_URL`), and a `GCM_` name that hrn would keep from its agents (one ending `_TOKEN`, `_KEY`,
`_PAT` or `_AUTH`, or holding `SECRET`, `PASSWORD` or `PRIVATE_KEY`), does not reach
hrn, apart from the two above, so `HRN_OPERATOR_TOKEN`, `HRN_WORKER_TOKEN` and a database
address stay with Ada. hrn's names compare without case on every system, as hrn compares them;
the other programs' compare without case on Windows only.

A channel's token reaches its own plugin only: a manifest whose `secret_env` names any variable
in the lists above, or any `HRN_`, `GCM_` or `LC_` name, is refused, and so are two channels
whose manifests name the same `secret_env`: neither starts. Other variables you set for
yourself, such as a token for another tool, reach none of these programs.

## Isolation

Scheduled script jobs can run isolated, and delegations from a chat channel or a schedule are
then refused. The setting:

```json
"isolation": {
  "mode": "container",
  "runtime": "docker",
  "image": "alpine:3.22",
  "gate": "/absolute/path/to/linux/adanext-exec",
  "write": false
}
```

`mode` is `none` (the default) or `container`. In container mode:

- **Script jobs** run in a fresh container of `image` (it needs a shell and the script's own
  tools, and must already be on the host: Ada never pulls one), started with `runtime` (`docker` or `podman`, by name or path). The container sees
  only the job's work folder, at `/work`, read-only unless `write` is `true`. Its root file
  system is read-only, apart from a scratch `/tmp`. It has no network, no capabilities, no
  privilege escalation, at most 256 processes, and it never runs as root.
- **The gate runs inside the container.** Ada mounts adanext-exec into it, read-only: `gate`,
  or `exec.path` when `gate` is empty. The policy is `exec.policy`, or the user's default
  policy file (`adanext-exec/policy.json` in the user's config folder) when that is empty, also
  mounted read-only; with neither, the gate's built-in rules apply. So the policy judges the script's own command, and the timeout stops its whole
  tree in there. The handshake runs in a container of its own first, so a missing image or
  runtime fails the job before the script starts. Each container writes its audit lines to a
  folder of its own; afterwards Ada appends them to `schedule/gate-state/adanext-exec/audit` in
  its data directory, not the gate's usual state directory, and removes both containers. A
  container or audit folder it could not clean up is reported in the job's output, and a
  container it could not remove is tried again with the next script job. If Ada
  stopped during a job, the next script job removes that job's container and keeps its audit
  lines, once.
- **Delegated hrn runs** started from a chat channel or a schedule are refused: hrn needs a
  model's network and its agent programs, which an isolated run cannot have until network
  limits exist. A delegation from `ada chat` at this computer runs as before.

Container mode needs a Linux host with a rootful Docker, or podman (Ada adds
`--userns=keep-id`). The gate checks that its policy and audit folder belong to the user it
runs as. A Linux host's bind mounts keep the user's ids; Docker Desktop's on Windows and macOS
show every file as root's, so there the gate refuses and nothing runs. Windows gets its own
isolation through a low-privilege account, in a later part of this work.

### What it does not cover yet

- The gate's matching is textual: it stops plausible accidents, not a determined program. A
  script runs with the OS permissions of the account running Ada.
- In container mode the script runs as the same user as the gate inside, so it can add, change or
  delete lines in its own call's audit folder. That folder is a writable folder on the host even
  with `write: false`, with no size limit, so a script can fill the disk that holds Ada's data
  directory. Ada keeps only the gate's day files from it, at most 1 MiB per call; read those
  lines as the gate's record of that container, not as proof.
- In container mode the learning pass of `ada serve` that proposes project knowledge still
  starts hrn on the host; how it should run is open (#38).
- Delegated hrn runs do not yet go through the gate; that waits for hrn to accept the gate per
  task (cristiangirlea/harness#1015).
- Without isolation, a program still runs as the account running Ada and can read the files
  that account can, including where a token is kept on disk. In container mode a script job
  cannot; a low-privilege account and network limits for isolated work are still to come.
- Ada's own git commands for learning (fixed arguments, repository hooks turned off) and the
  programs it keeps running (MCP servers, channel plugins) are started directly. They are
  programs Ada is configured to run, not commands a chat or a job writes.
