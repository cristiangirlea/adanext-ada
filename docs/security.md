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

### What it does not cover yet

- The gate's matching is textual: it stops plausible accidents, not a determined program. A
  script runs with the OS permissions of the account running Ada.
- Delegated hrn runs do not yet go through the gate; that waits for hrn to accept the gate per
  task (cristiangirlea/harness#1015).
- Ada's own git commands for learning (fixed arguments, repository hooks turned off) and the
  programs it keeps running (MCP servers, channel plugins) are started directly. They are
  programs Ada is configured to run, not commands a chat or a job writes.
