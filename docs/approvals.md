# Approvals

Ada requires approval for each tool call it classifies as a write or send.
An approval authorizes one call. Read tools and `readonly` hrn delegations
without retries run directly. Requesting one or more retries requires approval
even in `readonly` mode. Ada refuses calls classified as account or money
operations and calls with an unknown effect.

Set `hrn.mode` to `auto` to allow a write-capable delegation after approval.
The approval summary includes the backend, mode, resolved working directory, timeout,
purpose and task prompt. The default mode is `readonly`. Ada refuses
`yolo` because hrn's own commands would run without individual approvals.

For MCP, you configure one effect for all tools on a server. Ada accepts
only `read` or `write`. A `read` declaration lets calls run without a prompt.
It does not enforce read-only access to the operating system. Only mark a
server as `read` if you trust every tool it exposes to honor that restriction.
For `write`, the summary includes the server, tool and JSON arguments.

**Check the whole request.** Chat channels shorten long summaries and mark
them with `[truncated]`. You may be missing part of the task, MCP arguments
or the retry count. Approval still covers the full call and all requested
retries. Decline any request you cannot inspect in full.

## Answering in the CLI

During `ada chat`, Ada prints the request to stderr and waits for a line on
the same stdin used for chat.

    Ada asks to write: MCP server="notes" tool="add" arguments={"text":"Call Jo"}
    Type K7RD to approve, anything else to deny (expires in 10m):

Ada generates a fresh four-character code for each prompt. Type the displayed
code and press Enter to approve. Letter case and surrounding whitespace are
ignored. Every other answer and EOF deny the request. The code appears only
on stderr and is kept out of the conversation and approval log.

If chat input is already buffered or an earlier line read is pending, Ada
denies the request as `typed ahead`. The waiting input stays available to chat.
`approvals.timeout` sets the wait using a Go duration such as `"2m"` and
defaults to ten minutes. On expiry Ada prints `Approval expired; nothing was run.`
You can continue chatting. A late confirmation code is discarded.
Ada shows only one prompt at a time. Without an approver, the call is refused.

## A refusal ends the turn

When a request is denied, expires, is denied as `typed ahead`, or the approval
surface fails to return a decision, the turn ends there. This holds even when
the decision cannot be written to the approval log. Ada does not ask the model again in that turn, so it cannot propose the
same call with other arguments or reach for another tool instead. Other tool
calls from the same model reply are skipped, not run or asked about. The turn
answers `Not run: <tool> was not approved. I am waiting for you.` The refused
call and its result stay in the session, so the next turn knows about it.
A prompt that is still waiting when the turn itself ends is `canceled`: that
turn ends the way `/stop` or the turn's time limit ends it, without the
`Not run` answer.
A delegated run that ends in an error or a timeout, or a task hrn rejects or
cannot start, ends the turn as a refusal does, with a report of the run in
place of the `Not run` answer (see [delegation](design.md#tools-and-delegation)).
A delegation with a positive retry count requires approval even in `readonly`
mode. The complete summary ends in ` retries=N` and approval covers exactly
those restarts. A command that may have run outside the gate stops the
delegation even when retries were approved.
While delegation is on hold in a chat (`/hold`), a delegation there is neither
run nor asked about until `/release`.

Only the surface asking the user supplies a decision. Chat history, model
messages, pages, email and tool output cannot grant approval. [Channel plugins](channels.md) present buttons bound to the original sender, chat and delivery.
The [desktop pages](desktop.md) ask about turns started there, and show past decisions from every surface.

## History

Ada appends the request and decision to `<data_dir>/approvals/<session>.jsonl`
before running an approved tool. Sessionless requests use `none.jsonl`. The
log includes the full summary, timestamps, decision reason and deciding
surface when available.

The reason is one of `approved`, `denied`, `typed ahead`, `expired`,
`canceled` and `no approver`. `expired` means the request reached its own
`approvals.timeout`. `canceled` means the turn ended while the prompt was
still waiting, through `/stop`, Ctrl-C, a service shutdown or the turn's own
time limit. Nobody decided a canceled request, so it names no surface. Ada
refuses the call either way. On Unix, directories use mode 0700 and files use
0600. Windows inherits directory access controls.

Run `ada approvals` to list the owner's latest 20 decisions, newest first.
Use `ada approvals -n 5` to show five. As with chat, `-config FILE` selects
a settings file.
