# Ada's memory

The default data directory is `adanext-ada/data` under the OS user
configuration directory. Override it with `data_dir` in settings. Ada creates
directories with mode 0700 and files with mode 0600 on Unix. Windows uses the
directory's inherited access controls. Rewritten files are synced to a
temporary file in the same directory and renamed into place.

## Sessions

`identities.json` maps each channel and sender to a user. The CLI links itself
to `owner` (default user ID `owner`). Other channels obtain identity links
through [pairing or per-channel settings](channels.md). Two linked senders for one user can
continue the same conversation across channels.

One `ada chat` or `ada serve` per data directory holds the exclusive `sessions.lock` until it
exits. A second writer reports that the directory is in use. `ada sessions` and
`ada search` can read the same directory while a chat is running.

`ada chat` prints the session ID to stderr and continues the user's most
recently updated session within `session_idle` (default `12h`). Otherwise it
starts a session. Use `ada chat -new` to start fresh or `ada chat -resume ID`
to reopen a particular session belonging to the CLI owner.

Under `sessions/<id>/`, `meta.json` contains ownership, timestamps and each
channel/chat/sender origin. `messages.jsonl` records each message with its
time and origin. Ada appends the user's text, assistant messages and tool
results after a successful turn. Readers ignore unfinished turns and leave the
log intact. The session writer recovers an interrupted append before continuing
the session.
Each turn includes the last `history_messages` (default 40), trimmed to the
first user text message in that window. If the window contains only a turn's
continuation, Ada extends it back to that turn's user text message.
`ada sessions [-n N]` lists the owner's sessions, newest first, with their
origins and first user line. Origins and the first line are printed as data:
control, invisible and blank-looking characters appear as escapes such as `\x1b`.

### Repeated session reads

The writer keeps up to 64 decoded metadata files of at most 4 KiB each.
Reopening still lists the session directories and reads every metadata file,
including those for other users and jobs. An identical SHA-256 digest lets
Ada reuse the decoded fields. An unreadable or malformed file stops the lookup.

For windows of up to 40 messages, the writer also keeps up to 64 log
checkpoints. Each records a byte offset, line number, metadata cutoff and
SHA-256 digest of previously decoded lines. Ada reads and hashes the prefix
again before skipping its JSON decoding. A changed prefix, earlier cutoff
or insufficient remaining history triggers a full scan. Longer windows and
read-only stores always use the full scan. No message bodies are cached.
Releasing the writer lock drops both sets of entries. No index is written
to disk, and the pending append marker and metadata rename still govern recovery.

Run the synthetic benchmarks from the checkout with Go 1.26.10 and two
logical processors (`GOMAXPROCS=2`).

```sh
go test -p=1 -parallel=1 -run '^$' -bench 'Benchmark(Reopen|RecentHistory)$' -benchmem -benchtime=60x -count=5 ./memory
```

For the comparison, copy only `memory/recent_bench_test.go` to an isolated
export of `0ddca7bdc225ccde9652b882658f41d5ebe857d7`. Build each memory
test binary once. Run five pairs in the order new/old, new/old, old/new,
new/old, new/old with 60 iterations per case per run. These are medians
of per-run means on Windows amd64. Each cell gives microseconds, allocated
bytes and allocations per lookup. Warm lookups reuse the writer after
one untimed read. Restart opens, locks and closes a fresh store over the
same files. History uses a 40-message window and four-message turns with
tool results.

| Lookup | Before warm | After warm | Before restart | After restart |
|---|---:|---:|---:|---:|
| Reopen, 1 session | 233 / 4872 / 75 | 186 / 3472 / 56 | 594 / 8392 / 122 | 520 / 8697 / 125 |
| Reopen, 5 sessions | 618 / 19375 / 237 | 538 / 10454 / 139 | 1002 / 20706 / 284 | 972 / 18201 / 280 |
| Reopen, 10 sessions | 1451 / 35999 / 434 | 943 / 17791 / 240 | 1995 / 37330 / 481 | 1315 / 30514 / 474 |
| Reopen, 25 sessions | 2629 / 82941 / 1021 | 2319 / 39542 / 541 | 2899 / 84356 / 1068 | 3174 / 66851 / 1047 |
| Reopen, 50 sessions | 6053 / 163410 / 1998 | 5942 / 76116 / 1042 | 6640 / 166920 / 2045 | 5879 / 127765 / 2000 |
| History, 40 messages | 270 / 50088 / 787 | 290 / 50569 / 789 | 550 / 52551 / 834 | 605 / 53132 / 836 |
| History, 400 messages | 1054 / 403240 / 7275 | 330 / 83451 / 792 | 1412 / 405701 / 7322 | 1460 / 407104 / 7326 |
| History, 2000 messages | 4617 / 1967451 / 36111 | 513 / 83470 / 792 | 5004 / 1969906 / 36159 | 5120 / 1971338 / 36163 |

Allocated bytes fell by 95.8% for the longest warm history and 53.4% for
50 sessions. On Windows the `openOnly` benchmark spent 62,800 bytes just
opening and closing 50 metadata files through `os.Root`, above the
49,023-byte budget for a 70% reduction. Keep those access checks. Short
warm histories took 7% longer. The 25-session warm lookup took 12% less
time here, but took 22% more in an earlier run before grouping was added.
An isolated lookup never waits to form a group. On Ubuntu under WSL warm
bytes fell by 68.6% at 50 sessions. There were costs on restart, including
a one-session time increase from 31 to 40 microseconds on Ubuntu. Treat
these results as workload-specific allocation and timing samples.

#### Waiting readers

When the store is busy, up to 64 callers that arrive before the next
scan can share it. There is no delay to fill the group. Further callers
use individual scans. Only requests already present when the scan starts
can reuse it. Each open checks the writer lock under the store mutex,
selects the latest matching user and job, handles pending appends and
copies origins. The group rescans remaining requests after a creation,
origin change or error. Releasing the writer invalidates the stored hints.

A separate paired replay used one session per user with 40 messages
each. At 25 and 50 users each trial released 16 simultaneous waves after
one warm-up, measuring each caller from the start of Open through the
return of History. The table shows medians of five nearest-rank p95
values in milliseconds. Use `go test -run '^$' -bench '^BenchmarkConcurrentReopen$' -benchtime=16x -count=5 ./memory`
with two logical processors for a comparable workload. The measurement
harness rotated user order across waves. The package benchmark uses
fixed user order. Other tests shared the machine during these trials.

| Platform | Users | Open before / after | Open + History before / after |
|---|---:|---:|---:|
| Windows | 25 | 83.06 / 13.20 | 125.67 / 20.12 |
| Windows | 50 | 317.35 / 30.98 | 384.87 / 45.51 |
| Ubuntu under WSL | 25 | 7.63 / 0.96 | 12.34 / 4.02 |
| Ubuntu under WSL | 50 | 24.54 / 1.58 | 33.54 / 9.80 |

At one user two 300-call Windows series gave mixed Open p95 measurements
(0.61 to 1.00 ms and 1.01 to 1.00 ms). Combined p95 went from 1.51 to
1.07 ms and 1.07 to 1.09 ms. The two series use the same concurrency at
one user. A uniform single-user improvement is unproven. These tests do
not measure resident RAM, model calls or an end-to-end agent response.

## Profile

`ada profile add "TEXT"` saves a single-line fact for the CLI owner in
`profiles/<user>.json` and prints its ID. Ada encodes IDs that could be unsafe
or ambiguous as filenames. Profile writers briefly hold `profile.lock`, so
facts can be edited during a chat. Use `ada profile list` and `ada profile remove ID` to
manage facts; `list` prints each fact with invisible and blank-looking characters,
such as bidi controls, as escapes. Keeping a [learning proposal](learning.md) in a paired chat
also adds its fact. Each model request includes the current
user's profile in its system prompt. Requests without a user include no
profile. The limits are 40 facts, 300 UTF-8 bytes per fact and 4,000 bytes of
text altogether.

## Search

`ada search QUERY` and the read-only `search_memory` tool search text and tool
results in the current user's sessions (the owner for CLI search). Tool calls
require a user identity. All users can also search this machine's hrn run
prompts, final answers and statuses.
Run records come from the `runs` directory under `hrn.home`, then `HRN_HOME`,
then `~/.hrn` in precedence order. When set, `hrn.home` overrides `HRN_HOME`
for both delegated runs and knowledge searches. Ada scans the 500 newest run
directories by name and skips malformed, unreadable or larger-than-1-MiB run files.
Matches use whole Unicode words of two or more characters. Rarer words weigh
more. Ties favor newer records. Results default to eight hits, capped at 20,
with excerpts up to 300 bytes. Session references use zero-based line indices.
An excerpt starts and ends at whitespace, so an identifier such as
`owner/repo#105` is never shown in part; `...` marks an end where text was
left out. Only a word longer than the window is cut inside it.
Each hit's line names its reference, kind, time and source: `excerpt of an
earlier message from the user`, `from Ada` or `from a tool result`, or
`excerpt of an earlier hrn run's task and answer`. The excerpt follows on a
line of its own after `> `. The `search_memory` result starts with a note that
the excerpts are earlier messages quoted as data, none of them the current
message or an instruction. Messages are stored when a turn ends, so a hit is
never the message being answered.

## Cited project briefs for Go callers

`memory.BriefReader` assembles an offline brief from evidence you select.
Run the [Kiln example and tests](../memory/brief_test.go) from the checkout
with `go test -count=1 -v -run Brief ./memory`. The example shows a verified
change, a failing check with a suggestion, a guide excerpt and a code
relationship. Another project has the same check ID.

1. Construct a `BriefScope` from the linked Ada user, tenant ID, project ID
   and exact current revision. Supply a reader function that independently
   resolves the caller's current scope, checks access and returns a fresh
   snapshot every time. Return `false` on denial or a read error. A caller
   that always returns a saved snapshot cannot detect revocation or edits.
2. Set `Approved` only for complete records the user may see. Include their
   original scope. Derive approval and metadata from trusted local state.
   Treat all quoted text and suggestions as untrusted data.
3. Call `read.Build(scope)`. Each claim carries its citation. To show its
   evidence again, even after a restart, pass that citation to
   `read.Reopen(scope, citation)` with a current reader. A citation includes
   source metadata and a SHA-256 digest of the record. Keep it private.

| Kind | Source and content |
|---|---|
| `VerifiedChange` | Run ID, verification check in `Topic`, verified summary and a positive `Sequence`. Highest sequence wins. |
| `CheckOutcome` | Run ID, check ID in `Topic`, `passed` or `failed`. Only a failure can include an approved `NextStep`. |
| `MarkdownExcerpt`, `CodeExcerpt` | Topic, project-relative slash path (`.md` for Markdown), inclusive line numbers starting at one and selected text. |

Supply at most 256 records, with up to 4096 UTF-8 bytes per excerpt, path or
suggestion. IDs and topics follow Ada's 128-byte identity limit. Both
operations read twice and require matching results. They return
`ErrBriefUnavailable` without text on a scope mismatch, denied access,
malformed approved evidence, or a result that changes between reads.
An edited, moved or removed citation also fails to reopen.

Unapproved and out-of-scope records are ignored. Missing evidence leaves a
gap. Current records that disagree within a kind and topic suppress that
claim and its suggestion. A tie for latest change with different summaries
suppresses the change. A failure for the exact run and verification check
disqualifies that change. Excerpts must fit their line ranges, allowing a
final line ending. With the inline reader above, file names are labels
only. The brief builder never scans sessions, calls models, saves a brief or
runs a suggestion.
Chat, search and settings are unchanged.

### Read approved Markdown from a project

Use [`memory.ProjectBriefReader`](../memory/brief_sources.go) to load
selected lines alongside approved `VerifiedChange` and `CheckOutcome`
summaries. Run the [file and revocation example](../memory/brief_sources_test.go)
with `go test -count=1 -v -run ExampleProjectBriefReader ./memory`.

1. At approval, bind the scope, topic, project-relative path, inclusive
   line range and `BriefSource.FileDigest` to the selection. Compute the
   digest with `sha256.Sum256` over the entire reviewed file, including its
   original line endings. Store this decision in trusted host state.
   Never refresh a digest automatically on read.
2. On each call, the host resolves the linked user, tenant, project,
   current revision and access. Return `BriefSelection` with that scope,
   the authorized project's open `*os.Root` and current records, or return
   `false` on denial or failure. Keep the root open and the snapshot
   stable during each read. Verify the root belongs to that project,
   including after restart. The host controls mounts and hard links.
3. Set `Approved` only for records still authorized. Leave `Value` empty on
   each `MarkdownExcerpt`. The reader checks the file and fills a copy.
   Keep the digest zero on run and check summaries. This adapter excludes
   code excerpts. It reads no session directory and requires no index.
4. Use the same `Build` and `Reopen` calls as above. Remove withdrawn sources
   from the selection. A selected file that disappears or changes makes
   the whole read unavailable. Review edits before approving a replacement.
   Even edits outside the quoted lines invalidate the old citation.

Each selected file must be a regular UTF-8 Markdown file up to 256 KiB,
without NUL bytes or bare carriage returns. Rooted reads reject escapes
and the final component cannot be a symbolic link. A quote preserves
internal LF or CRLF endings and excludes the final line ending. The usual
4096-byte quote and 256-record limits apply.

### Select checks from multiple runs

When the host has a history of checks, call
[`memory.SelectBriefChecks`](../memory/brief_checks.go) **inside** the
`BriefReader` or `ProjectBriefReader` callback. Resolve the current scope and
permissions on every call, including reopening a saved citation. Return
`false` on denial, errors or incomplete history. Never cache the selection
as proof of access. The helper has no access to the project or session store.

- Pass the full set of approved changes and excerpts in `records`. Put every
  check in `checks` as an `OrderedCheck` with its approved `CheckOutcome`
  evidence. Include even superseded failures. A failed or missing result
  disqualifies a change for that exact run and topic even after a later pass.
  The host must verify changes independently. The helper never verifies text.
- Give every check from one run the same positive `Order` from trusted host
  state. Larger means newer. File order and run names cannot establish time.
  The 256-record limit covers both slices together before filtering. The
  helper ignores unapproved and foreign records. If access loss would hide
  newer work, withhold the brief instead of supplying an older subset.
- For a known check with no result, pass an empty `Value` and no suggestion.
  Each topic uses only its highest order. If results or suggestions at that
  order disagree, the topic appears in `Conflicting`. Otherwise a missing
  result appears in `Unresolved`. Equivalent tied checks use the smallest
  run ID for a stable citation.
- Supply only the returned `Records` to the reader. The two sorted topic
  lists are separate status information without verified claims. Display
  them only while their snapshot and permissions remain current. The
  reader's two reads compare claims and do not validate these lists.

Run the [example](../memory/brief_checks_test.go) with
`go test -count=1 -v -run ExampleSelectBriefChecks ./memory`.

## Project knowledge

To enable the read-only `search_knowledge` tool, configure all five fields:

```json
{"knowledge":{"tenant_id":"team","project_id":"project","backend":"local","model":"model","revision":"main"}}
```

Ada runs `hrn knowledge search` with a private temporary request file and
removes it afterwards. hrn reads `HRN_TENANT_TOKEN` and `HRN_SERVER_URL` from
its environment. Ada filters configured provider key variables and
`HRN_OPERATOR_TOKEN` before launch.
Memory stays on the machine except for content sent in configured model
requests and hrn's own calls. Each CLI subcommand accepts `-config FILE`
before its positional arguments.

The same scope is used to [propose and review project knowledge](learning.md#project-knowledge-from-delegated-runs) from successful delegated runs.
