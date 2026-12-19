package loop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type Budget struct {
	MaxIterations int
	MaxTokens     int
	Timeout       time.Duration
}

func (b Budget) WithDefaults() Budget {
	if b.MaxIterations <= 0 {
		b.MaxIterations = 25
	}
	if b.MaxTokens <= 0 {
		b.MaxTokens = 200000
	}
	if b.Timeout <= 0 {
		b.Timeout = time.Hour
	}
	return b
}

const (
	skippedForMissing = "Skipped: the turn stopped to ask the user for missing facts."
	skippedForRefusal = "Skipped: the user did not approve an earlier call in this reply."
	skippedForFailure = "Skipped: a delegated run failed earlier in this reply."
	skippedForHold    = "Skipped: delegation is on hold, and the turn stopped asking for it."
	// HeldNote ends every answer of a turn that tried to delegate while delegation was on hold.
	HeldNote = "Not delegated: delegation is on hold in this chat. Send /release to allow it."
	// UnreadableHoldNote replaces HeldNote when Ada could not read the hold; /release cannot help then.
	UnreadableHoldNote = "Not delegated: Ada could not read the delegation hold for this chat, so delegation stays held. The error is in Ada's log."
	stoppedForHold     = "Stopped: delegation is on hold, and this turn asked for it again."
)

type Loop struct {
	StopOnApproval bool
	// OnMissing hears the facts a turn stopped to ask for instead of guessing.
	OnMissing func(*tool.MissingFacts)
	provider.Provider
	Tools     *tool.Registry
	System    string
	Context   func(context.Context) string
	Model     string
	MaxTokens int
	Budget
}

func (l *Loop) Turn(ctx context.Context, history []provider.Message, user string) (string, []provider.Message, error) {
	if err := ctx.Err(); err != nil {
		return "", history, err
	}
	if l.Provider == nil {
		return "", history, fmt.Errorf("conversation provider is missing")
	}
	budget := l.Budget.WithDefaults()
	turnCtx, cancel := context.WithTimeout(ctx, budget.Timeout)
	defer cancel()
	history = append(slices.Clone(history), provider.Message{
		Role: "user", Content: []provider.Block{{Type: "text", Text: user}},
	})
	maxTokens := l.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	specs := l.Tools.Specs()
	remaining := budget.MaxTokens
	// Ada, not the model, tells the user that a delegation was held back.
	var held hold
	for i := 0; i < budget.MaxIterations; i++ {
		if turnCtx.Err() != nil {
			return stoppedByContext(ctx, history, budget.Timeout, held)
		}
		req := provider.Request{
			Model: l.Model, System: l.System, Messages: history, Tools: specs, MaxTokens: maxTokens,
		}
		if l.Context != nil {
			if extra := l.Context(turnCtx); extra != "" {
				if req.System != "" {
					req.System += "\n\n"
				}
				req.System += extra
			}
		}
		res, err := l.Complete(turnCtx, req)
		if turnCtx.Err() != nil {
			return stoppedByContext(ctx, history, budget.Timeout, held)
		}
		if err != nil {
			return "", history, fmt.Errorf("complete conversation: %w", err)
		}
		assistant := provider.Message{Role: "assistant", Content: res.Content}
		history = append(history, assistant)
		if res.Usage == (provider.Usage{}) {
			remaining -= min(remaining, provider.EstimateTokens(req, res))
		} else {
			remaining -= min(remaining, max(0, res.Usage.InputTokens))
			remaining -= min(remaining, max(0, res.Usage.OutputTokens))
		}

		var stop string
		if remaining == 0 {
			stop = fmt.Sprintf("Stopped: the token budget (%d) was reached.", budget.MaxTokens)
		}
		var results []provider.Block
		var asked *tool.MissingFacts
		refused := false
		var failed *tool.RunFailed
		for _, block := range res.Content {
			if block.Type == "tool_use" {
				result := provider.Block{Type: "tool_result", ToolUseID: block.ID}
				if stop != "" {
					result.Text, result.IsError = stop, true
					switch {
					case asked != nil:
						// The question is model text; copying it per skipped call would let one reply bloat the history.
						result.Text = skippedForMissing
					case refused:
						result.Text = skippedForRefusal
					case failed != nil:
						result.Text = skippedForFailure
					case held.calls > 1:
						result.Text = skippedForHold
					}
				} else {
					text, err := l.Tools.Run(turnCtx, block.Name, block.Input)
					switch {
					case errors.As(err, &asked):
						result.Text, stop = asked.Error(), asked.Question()
					case errors.Is(err, tool.ErrRefused):
						// A refusal ends the turn: no variant of the call and no other tool may follow it.
						result.Text, result.IsError, refused = err.Error(), true, true
						stop = fmt.Sprintf("Not run: %s was not approved. I am waiting for you.", block.Name)
					case errors.Is(err, tool.ErrHeld):
						// The turn goes on once: the hold keeps back delegation, not the model's other tools.
						// A model that asks again would otherwise spend the whole budget on held calls.
						result.Text, result.IsError = err.Error(), true
						held.calls++
						held.unreadable = held.unreadable || errors.Is(err, tool.ErrHoldUnreadable)
						if held.calls > 1 {
							stop = stoppedForHold
						}
					case errors.As(err, &failed):
						// A failed run ends the turn too: a model must not start the work again before the user hears why it failed.
						result.Text, result.IsError, stop = err.Error(), true, cmp.Or(failed.Report, fmt.Sprintf("Stopped: %s did not succeed.", block.Name))
					case err != nil:
						result.Text, result.IsError = err.Error(), true
						if l.StopOnApproval && errors.Is(err, tool.ErrNoApprover) {
							stop = fmt.Sprintf("This job needs the user to do this step: %s.", block.Name)
						}
					default:
						result.Text = text
					}
				}
				results = append(results, result)
			}
		}
		if len(results) > 0 {
			history = append(history, provider.Message{Role: "user", Content: results})
		}
		if turnCtx.Err() != nil {
			return stoppedByContext(ctx, history, budget.Timeout, held)
		}
		// Told only once the turn is sure to answer with the question, never alongside a timeout.
		if asked != nil && l.OnMissing != nil {
			l.OnMissing(asked)
		}
		if stop != "" {
			return budgetStop(heldAnswer(stop, held), history)
		}
		if len(results) == 0 {
			answer := heldAnswer(assistant.Text(), held)
			if held.calls > 0 {
				history[len(history)-1] = provider.Message{Role: "assistant", Content: []provider.Block{{Type: "text", Text: answer}}}
			}
			return answer, history, nil
		}
	}
	return budgetStop(heldAnswer(fmt.Sprintf("Stopped: the iteration budget (%d) was reached.", budget.MaxIterations), held), history)
}

type hold struct {
	calls      int
	unreadable bool
}

func heldAnswer(answer string, held hold) string {
	note := HeldNote
	if held.unreadable {
		note = UnreadableHoldNote
	}
	switch {
	case held.calls == 0:
		return answer
	case answer == "":
		return note
	}
	return answer + "\n\n" + note
}

func stoppedByContext(ctx context.Context, history []provider.Message, timeout time.Duration, held hold) (string, []provider.Message, error) {
	if err := ctx.Err(); err != nil {
		return "", history, err
	}
	return budgetStop(heldAnswer(fmt.Sprintf("Stopped: the timeout budget (%s) was reached.", timeout), held), history)
}

func budgetStop(stop string, history []provider.Message) (string, []provider.Message, error) {
	last := history[len(history)-1]
	// Saved history must alternate, whether the turn stopped after tool results or before any answer.
	if last.Role == "user" {
		history = append(history, provider.Message{Role: "assistant", Content: []provider.Block{{Type: "text", Text: stop}}})
	}
	return stop, history, nil
}
