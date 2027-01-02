# Changelog

All notable changes to this project are documented in this file. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- memory: [Search reviewed session evidence](docs/recall.md) with `ada recall`, reopen citations and prepare handoffs within one project. Local lexical search works offline. A separate opt-in enables embedding and reranking (#135).

- tool: `ada chat` can call selected HTTP MCP tools after browser sign-in, which currently requires Windows. Reviewed contracts limit which result fields reach the model. `ada serve` reports and omits optional read-only HTTP servers (#89).
- memory: Go callers can select the newest approved checks for a project brief by run order and show missing or conflicting outcomes separately (#104).
- memory: Go callers can select approved Markdown lines alongside run summaries in a project brief. Reopening a citation rechecks access. Markdown selections also require the approved whole-file digest (#94).
- memory: Go callers can supply approved excerpts and run or check summaries to build an offline project brief, then reopen its citations after a fresh access and revision check (#90)
- hrn: a delegated run shows its run ID and progress while it runs, on stderr in `ada chat` and as at most four replies per run in a channel; each line is one tool call or command, with likely credentials replaced by `[redacted]` (#36)
- answers: when an answer needs a fact Ada was not given, such as a price, an address or a date, she asks for it instead of guessing; a scheduled job then sends its chat a short notice of what to add to its prompt, not the answer, and its run is recorded as `needs input` (#46)
- hrn: a delegation can carry `retries` (up to 2) when you ask for them. It then asks for approval even in readonly mode, the approval shows the count, and the report covers every attempt (#84)
- desktop: with `desktop.enabled`, `ada serve` shows pages in a browser on your computer, opened with a link from `ada desktop`. There you talk to Ada in the same conversation as your chats, answer the requests she makes there, and manage paired people, jobs, facts and learning proposals (#9)
- channels: send `/hold` to keep Ada from delegating to hrn in that chat until you send `/release`; `ada chat` and the desktop take the same two commands, each with a hold of its own (#117)
- schedule: a script job runs only through adanext-exec, and with `isolation.mode` `container` or `user` it runs in a container or as a low-privilege account, reaching only the hosts it lists. While isolation is on, a delegation asked for in a chat, on the desktop pages or by a schedule is refused and `ada serve` skips its knowledge review; `ada chat` at this computer delegates as before (#8)
- channels: a channel's `egress` setting runs its plugin through a proxy that reaches only the hosts in its manifest (#8)
- desktop: the jobs page shows the hosts a script job may reach (#8)

### Changed

- [Session recall](docs/recall.md) now checks for a supporting value in each record for common English questions about counts, time, frequency, percentages and prices. Both search modes can return no answer when the value is missing (#147).
- memory: [Search reviewed session evidence](docs/recall.md) matches more word forms and filters weak keyword matches. Lexical search stays the default. Optional hybrid search checks for missing qualifiers and puts the newest exact matches first (#143).

- hrn: progress lines show the home folder as `~`, so a channel reply no longer carries the full path with the account name (#48)

### Fixed

- channels: a progress reply that leaves out exactly one step says "1 earlier step not shown" (#42)
- approvals: an approval you deny, or one that expires or cannot be answered, now ends the turn; Ada says the action was not run and waits for you, instead of proposing the same work again with other arguments or another tool (#64)
- channels: `/stop` also drops the messages waiting behind the stopped turn, from every linked channel, so they never come back as new requests, even after a restart; the reply says how many were dropped (#64)
- hrn: the result of a delegated run tells Ada which shell commands the run executed and how each ended, and says plainly when it ran no tests or other checks or when that cannot be told, so Ada no longer reports test results a run never produced (#65)
- approvals: a prompt still waiting when its turn ends, through `/stop`, Ctrl-C, a shutdown or the turn's time limit, is logged as `canceled` with no deciding surface, instead of as denied by that surface; `expired` now means only that the request reached `approvals.timeout`, and `ada chat` no longer prints "Approval expired" when the turn's time limit ended the wait (#66)
- cli: `-h` after an `ada learn` proposal ID, as in `ada learn reject ID -h`, prints the flags and exits 0 like `-h` anywhere else, instead of ending with an error (#75)
- learn: a skill measurement that finishes after the system clock was set back, as an NTP correction or a resumed VM can do, is saved instead of being dropped as unsafe, and its worktree and candidate branch are cleaned up as usual (#41)
- learn: repeating `ada learn measure` on a skill that already measured `better` keeps the earlier candidate branch until the new result is saved; a repeat that fails, is canceled or stops without a result leaves the earlier result and its branch, so `ada learn keep` still accepts it (#78)
- learn: canceling `ada learn measure` while it waits for another command to release the learning data no longer lets the next command save the canceled result; if Ada cannot clear that result, it reports the error (#81)
- hrn: a delegated run that ends in an error or a timeout, or that hrn rejects or cannot start, now ends the turn with Ada's report of the run ID, status, errors and answer, instead of letting the model start the same work again without telling you (#84)
- memory: `search_memory` and `ada search` no longer cut a word such as `owner/repo#105` in the middle unless it is longer than the 300-byte excerpt, and mark left-out text with `...`; each hit says whether it quotes an earlier message from you, Ada or a tool result, or an hrn run, to keep it from being taken for your current message (#85)
- learn: while knowledge review waits after a failure, `ada serve` reports the wait once per next attempt instead of at every check (#118)

### Security

- chat: `ada chat` shows terminal escape sequences, bidi marks and other invisible characters in an answer as visible escapes, so an answer can no longer move the cursor, rewrite earlier lines or change how a following approval prompt reads; line breaks and tabs print as before (#53)
- cli: a failed chat turn's error prints on stderr as one escaped line, so a model service's error response can no longer move the cursor or add a fake line; `ada sessions` and `ada profile list` show invisible characters in origins and facts, such as bidi marks, as visible escapes; stored data is unchanged (#60)
- cli: when any `ada` command fails, its error prints on stderr with escape sequences, bidi marks and line breaks inside it shown as visible escapes, so text an error carries can no longer move the cursor or add a fake line; several errors reported together still get one line each (#72)
- cli: an unknown flag or a bad flag value is reported only as that one escaped line on stderr, no longer also on stdout with the name or value as typed; the warning logged when a delegated run cannot be recorded for knowledge review escapes the run ID and the error (#75)
- channels: approval requests, learning offers and progress notes sent to a chat show invisible characters, such as bidi marks, as visible escapes, so the text above **Approve** can no longer read differently from what would run (#125)
- cli: letters that look blank, such as Hangul fillers, and text hidden in variation selectors now print as visible escapes too (#125)
- environment: every program Ada starts gets an allowlist of variables instead of Ada's whole environment, so a provider key or a channel token reaches only the program that needs it; this includes the browser opened for an HTTP MCP server's sign-in (#8)
- settings: a provider's `api_key_env` that names a system variable such as `PATH` or `LANG`, or `XDG_CONFIG_HOME` or `XDG_STATE_HOME`, is refused, since some programs Ada starts get those names whatever is configured; a channel manifest whose `secret_env` names a container runtime variable such as `DOCKER_HOST` is refused too (#8)

## [0.1.1] - 2026-12-04

### Security

- hrn: delegated tasks no longer inherit `HRN_OPERATOR_TOKEN`; no hrn process Ada starts gets operator rights (#18)
- channels: a plugin manifest that asks for an hrn variable (`HRN_OPERATOR_TOKEN`, `HRN_TENANT_TOKEN` or any other `HRN_` name) as its secret is refused, and the plugin does not start (#25)

## [0.1.0] - 2026-11-26

### Changed

- core: a conversation loop and a provider layer, with coding work delegated to hrn (#11)
- memory: sessions, per-user profiles, local search and hrn knowledge (#12)
- approvals: ask on the user's surface before any write or send (#13)
- channels: a host for channel plugins, with pairing and approvals by buttons (#14)
- schedule: scheduled jobs that deliver their result to a channel (#15)
- learning: proposals from finished conversations and runs, kept only through a gate (#21)

[Unreleased]: https://github.com/cristiangirlea/adanext-ada/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/cristiangirlea/adanext-ada/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/cristiangirlea/adanext-ada/releases/tag/v0.1.0
