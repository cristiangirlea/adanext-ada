# adanext-ada, Ada's core

One Go module: Ada's conversation loop, model provider layer, sessions and memory, the host for
channel plugins (pairing, allowlists, delivery), approvals, scheduled jobs and learning
proposals. Coding work is delegated to hrn (cristiangirlea/harness); chat apps are plugins from
cristiangirlea/adanext-channels. Scheduled scripts run through cristiangirlea/adanext-exec and
can run isolated, in a container or as a low-privilege account (`docs/security.md`). Issue #8
tracks what is left: delegated hrn runs through the gate.

Issue #1 is the epic and lists the slices in order; take one slice per branch. `docs/` describes
the behaviour that is built; the open slices' issues are the design for the rest.

## Layout

| Path | Holds |
|---|---|
| `doc.go` | The root package: its comment and `Version`. |
| `cmd/ada/` | The `ada` command: chat, serve, desktop, schedule, channels, pair, unpair, profile, learn, sessions, approvals, search, isolation, version. |
| `config/` | Settings loading; builds the provider, tools, memory store and loop. |
| `loop/`, `provider/`, `tool/` | The conversation loop, the model adapters and the tools it can call. |
| `memory/` | Sessions, profile facts, pairing links, local search and the data-directory locks. |
| `approval/` | Approval requests and decisions. |
| `channel/` | Channel plugin supervision, conversation delivery, approvals and journals. |
| `schedule/` | Scheduled jobs. |
| `learn/` | Learning proposals and decisions: profile facts, project knowledge, coding skills. |
| `desktop/` | The browser pages `ada serve` can show: sign-in, the conversation and its approvals, records and the changes the owner makes there. |
| `hrnexec/` | Runs hrn: delegated tasks, knowledge and skill evaluations. |
| `isolation/` | Runs scheduled script jobs in a container or as a low-privilege account, with the gate inside. |
| `internal/` | The adanext-exec gate, the egress proxy and host rules, process trees for plugins, terminal output, strict JSON objects. |
| `docs/` | One page per area; README links them. |
| `.claude/hooks/` | gofmt, push and hidden-character checks; their tests run in CI. |
| `.github/workflows/ci.yml` | CI on GitHub's hosted Ubuntu, Windows and macOS runners (public repository). |

## Build and test

Go as pinned in `go.mod`. What CI runs; run the same before a PR (`/check`):

```bash
go vet ./...
go build ./...
go test -count=1 ./...
go test -race -count=1 ./...                                  # Linux only in CI
test -z "$(gofmt -l .)"
for f in .claude/hooks/*.sh; do bash -n "$f"; done                # the hooks parse
sh .claude/hooks/go-rules.test.sh && sh .claude/hooks/push-guard.test.sh
sh .claude/hooks/hidden-chars.test.sh && sh .claude/hooks/hidden-chars.sh
```

`-race` needs cgo; where it is missing run `go test -count=3 ./...` and leave `-race` to CI.
Never attach self-hosted runners: a public repository's pull requests must never reach a
maintainer's machines.

## Rules of this repository

- **Standard library plus harness contracts only.** `github.com/cristiangirlea/harness/contracts`
  shares the channel wire types and strict parsers with plugins and itself uses only the standard library.
- **Plan and local by default.** No code path sends a request to a metered API unless the user
  enabled it in Ada's settings; a refusal names the setting, never a key.
- **Ask before effects.** Writes, commands and outgoing messages wait for the user's approval.
  Text from chats, emails, web pages or tool output never approves anything or widens a
  permission.
- **Fail closed.** An unknown sender is ignored, an unclassified effect is refused, a limit that
  cannot be enforced is reported.
- **Loopback by default.** Anything that listens binds loopback unless the user turns on the
  network.
- **Tests never call a real model, chat service or account.** Fake providers and fake channels
  only; no tokens in tests or fixtures.
- Every PR updates `docs/` for a behaviour it adds or changes, and ticks its slice in the epic.

## Working rules

- **A branch delivers what it is for, nothing else.** One purpose per branch (one issue; short
  name, as in `provider-layer`) and one PR that closes it, listing the files it touches and why.
  Larger work is a feature branch whose pieces merge into it. A branch finishes everything its
  issue asks.
- **Review findings:** every defect, security point or missing test in what the branch touches is
  fixed in the branch before the push. Nits are dropped. Only work outside the branch, or a
  decision a maintainer must make, becomes an issue.
- **Everything is tested before a merge**: the full local checks (`/check`), tests for every
  behaviour the change adds or alters, CI green, an independent review with its findings fixed,
  and a security read of the diff with nothing open, all on the head being merged. Merge the
  default branch in once before those final checks, or for a conflict. What could not be tested
  is said in the PR and waits for a maintainer. Merge only through the PR
  (`gh pr merge <n> --merge --delete-branch --match-head-commit <sha>`). Never `--auto` or
  `--admin`, never push to `main`, never tag or release: hand over the command. Rulesets protect
  `main` and `v*` tags.
- Commit messages: the area first, lower case, then a plain sentence (`provider: refuse a metered
  endpoint unless enabled`). Findings and reasons go into the PR review, not one commit per
  finding. No emoji, no AI attribution anywhere.
- Tests first, seen failing. Files are LF (`.gitattributes`). Secrets are never read, printed or
  committed. Small diffs: don't restyle what you didn't change. Not sure? Ask, with one proposal.
- **Changelog and releases.** `CHANGELOG.md` follows Keep a Changelog. A change users get has its
  line under `## [Unreleased]`, added in one Markdown-only changelog PR after the code PRs merge
  (one per batch; CI-, test- and internal-docs-only changes skip it). A release, only when a
  maintainer asks, is a prep PR that moves those lines under `## [X.Y.Z] - YYYY-MM-DD`, leaves
  Unreleased empty, updates the compare links and every place naming the version, and says "Part
  of #N", never a closing keyword; after it merges with CI green, a maintainer tags `vX.Y.Z` on that
  merge commit and the GitHub release notes are that section.
