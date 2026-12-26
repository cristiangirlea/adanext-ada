package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/hrnexec"
	"github.com/cristiangirlea/adanext-ada/internal/terminal"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
)

const DefaultDelegateTimeout = 30 * time.Minute

const (
	// maxRetries bounds the runs one approved delegation may start.
	maxRetries = 2
	// failedText bounds each piece of a failed run quoted to the user.
	failedText = 500
)

var delegatePurposes = []string{"review", "debug", "implement", "refactor", "test", "research", "plan", "ops"}

type Delegate struct {
	Skills           bool
	RecordDelegation func(runID, user, session string) error
	Roots            []string
	Options          hrnexec.Options
	Mode             string
	Timeout          time.Duration
	Backend          string
	Isolation        isolation.Settings
}

func (Delegate) Spec() provider.ToolSpec {
	purposes, _ := json.Marshal(delegatePurposes)
	return provider.ToolSpec{
		Name:        "delegate_to_hrn",
		Description: "Use this tool for any request that changes code or needs a strong coding model.",
		InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"prompt":{"type":"string"},"dir":{"type":"string"},"purpose":{"type":"string","enum":%s},"retries":{"type":"integer","minimum":0,"maximum":%d,"description":"Start the task again this many times if a run fails or times out. Only when the user asked for retries; otherwise a failed run ends the turn with a report."}},"required":["prompt","dir"],"additionalProperties":false}`, purposes, maxRetries)),
	}
}

func (Delegate) Effect() Effect { return DelegateEffect }

func (t Delegate) EffectFor(raw json.RawMessage) (Effect, error) {
	switch t.Mode {
	case "readonly":
		// Restarts need the user's word, so retries make a readonly run ask too; an invalid count is refused by Run.
		if retries, err := retriesIn(raw); err == nil && retries > 0 {
			return Write, nil
		}
		return DelegateEffect, nil
	case "auto":
		return Write, nil
	default:
		return "", fmt.Errorf("hrn.mode must be readonly or auto")
	}
}

// delegation is one approved task and the times it may start again after a failed run.
type delegation struct {
	task    hrnexec.Task
	retries int
}

func (t Delegate) delegation(raw json.RawMessage) (delegation, error) {
	task, err := t.task(raw)
	if err != nil {
		return delegation{}, err
	}
	retries, err := retriesIn(raw)
	if err != nil {
		return delegation{}, err
	}
	return delegation{task, retries}, nil
}

// retriesIn reads the optional retries count of a delegation's input.
func retriesIn(raw json.RawMessage) (int, error) {
	var input struct {
		Retries json.RawMessage `json:"retries"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return 0, fmt.Errorf("decode tool input: %w", err)
	}
	var retries int
	if input.Retries != nil {
		if err := json.Unmarshal(input.Retries, &retries); err != nil || retries < 0 || retries > maxRetries {
			return 0, fmt.Errorf("retries must be a whole number from 0 to %d", maxRetries)
		}
	}
	return retries, nil
}

func (t Delegate) task(raw json.RawMessage) (hrnexec.Task, error) {
	var input struct {
		Prompt  string          `json:"prompt"`
		Dir     string          `json:"dir"`
		Purpose json.RawMessage `json:"purpose"`
		Retries json.RawMessage `json:"retries"`
	}
	if err := decodeInput(raw, &input); err != nil {
		return hrnexec.Task{}, err
	}
	if input.Prompt == "" {
		return hrnexec.Task{}, fmt.Errorf("delegation prompt is required")
	}
	if _, err := t.EffectFor(raw); err != nil {
		return hrnexec.Task{}, err
	}
	// hrn's own routing could pick a metered backend, so settings must name one.
	if strings.TrimSpace(t.Backend) == "" {
		return hrnexec.Task{}, fmt.Errorf("hrn.backend is required for delegation")
	}
	var purpose string
	if input.Purpose != nil {
		if err := json.Unmarshal(input.Purpose, &purpose); err != nil {
			return hrnexec.Task{}, fmt.Errorf("decode delegation purpose: %w", err)
		}
		if !slices.Contains(delegatePurposes, purpose) {
			return hrnexec.Task{}, fmt.Errorf("invalid delegation purpose %q", purpose)
		}
	}
	root, rel, err := WithinRoots(input.Dir, t.Roots)
	if err != nil {
		return hrnexec.Task{}, fmt.Errorf("delegate workspace: %w", err)
	}
	dir := filepath.Join(root, rel)
	info, err := os.Stat(dir)
	if err != nil {
		return hrnexec.Task{}, fmt.Errorf("inspect delegate workspace: %w", err)
	}
	if !info.IsDir() {
		return hrnexec.Task{}, fmt.Errorf("delegate workspace must be a directory")
	}
	if t.Timeout <= 0 {
		t.Timeout = DefaultDelegateTimeout
	}
	var skills *bool
	if t.Skills {
		skills = &t.Skills
	}
	return hrnexec.Task{
		Skills: skills,
		Prompt: input.Prompt, Dir: dir, Backend: t.Backend, Mode: t.Mode,
		Timeout: t.Timeout.String(), Purpose: purpose,
	}, nil
}

func delegateSummary(d delegation) string {
	task := d.task
	var skills, retries string
	if task.Skills != nil {
		skills = fmt.Sprintf(" skills=%t", *task.Skills)
	}
	if d.retries > 0 {
		retries = fmt.Sprintf(" retries=%d", d.retries)
	}
	return fmt.Sprintf("hrn exec backend=%q mode=%q dir=%q timeout=%s purpose=%q%s prompt=%q%s",
		task.Backend, task.Mode, task.Dir, task.Timeout, task.Purpose, skills, task.Prompt, retries)
}

func (t Delegate) Summary(raw json.RawMessage) (string, error) {
	d, err := t.delegation(raw)
	if err != nil {
		return "", err
	}
	return delegateSummary(d), nil
}

func (t Delegate) Run(ctx context.Context, raw json.RawMessage) (string, error) {
	// hrn needs a model's network and its own agent programs, which an isolated run cannot have yet.
	if t.Isolation.Isolated(ctx) {
		return "", fmt.Errorf("delegation from a chat channel, the desktop pages or a schedule is refused while isolation.mode is %s", t.Isolation.Mode)
	}
	d, err := t.delegation(raw)
	if err != nil {
		return "", err
	}
	// Resolving the workspace again binds the launch to the directory shown before the wait.
	if t.Mode == "auto" && ctx.Value(approvedSummaryKey{}) != delegateSummary(d) {
		return "", fmt.Errorf("hrn auto mode requires approval for this exact task")
	}
	if d.retries > 0 && ctx.Value(approvedSummaryKey{}) != delegateSummary(d) {
		return "", fmt.Errorf("retries require approval for this exact task")
	}
	var details, reports []string
	for range d.retries + 1 {
		// A hold set while this call waited for approval, or between attempts, keeps hrn from starting.
		if held := heldError(ctx, "delegate_to_hrn"); held != nil {
			if len(details) == 0 {
				return "", held
			}
			next := "Send /release, then tell me if you want me to try again."
			if errors.Is(held, ErrHoldUnreadable) {
				// /release cannot help when the hold itself cannot be read.
				next = "Ada could not read the delegation hold for this chat; the error is in Ada's log."
			}
			return "", &RunFailed{
				Detail: strings.Join(details, "\n\n") + "\n\nNot started again: " + held.Error(),
				Report: "Stopped: the delegated run did not succeed, and I did not start it again because delegation is on hold.\n- " +
					strings.Join(reports, "\n- ") + "\n" + next,
			}
		}
		text, failed, err := t.attempt(ctx, d.task)
		if err != nil {
			if len(details) > 0 {
				// The turn ends as canceled, but the next turn should still learn of the attempts that failed.
				err = fmt.Errorf("%w\n\nEarlier attempts that did not succeed:\n%s", err, strings.Join(details, "\n\n"))
			}
			return "", err
		}
		if failed == nil {
			if len(details) > 0 {
				text = "Earlier attempts that did not succeed:\n- " + strings.Join(reports, "\n- ") + "\n\n" + text
			}
			return text, nil
		}
		details = append(details, failed.Detail)
		reports = append(reports, failed.Report)
		if failed.stopRetries {
			return "", &RunFailed{
				Detail: strings.Join(details, "\n\n"),
				Report: "Stopped.\n- " + strings.Join(reports, "\n- "),
			}
		}
	}
	report := "Stopped: the delegated run did not succeed, and I did not start it again.\n- " + reports[0]
	if len(reports) > 1 {
		report = fmt.Sprintf("Stopped: the delegated task did not succeed in any of the %d attempts you allowed.\n- %s", len(reports), strings.Join(reports, "\n- "))
	}
	return "", &RunFailed{
		Detail: strings.Join(details, "\n\n"),
		Report: report + "\nTell me if you want me to try again.",
	}
}

// attempt runs the task once. A run that did not succeed, or that hrn could
// not start, comes back as a RunFailed; an error is a canceled turn.
func (t Delegate) attempt(ctx context.Context, task hrnexec.Task) (string, *RunFailed, error) {
	progress := newRunProgress(ctx, t.Options)
	ran := ranLog{cleaner: newCleaner(t.Options)}
	watch := progress.event()
	result, err := hrnexec.Run(ctx, t.Options, task, func(e hrnexec.Event) {
		ran.event(e)
		if watch != nil {
			watch(e)
		}
	})
	progress.end(result.Status, err)
	if result.GateStopped || result.Unknown {
		warning := "The task outcome is unknown."
		if result.GateStopped {
			warning = "A command may have run outside the gate."
		}
		if result.RunID != "" {
			warning = "hrn run " + ran.cleaner.clean(result.RunID, progressTool) + ". " + warning
		}
		warning += " Check the workspace before repeating the task."
		if err != nil && ctx.Err() != nil {
			return "", nil, fmt.Errorf("%s %w", warning, err)
		}
		return "", &RunFailed{
			Detail:      warning + "\n" + ran.report(),
			Report:      warning,
			stopRetries: true,
		}, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, fmt.Errorf("delegate to hrn: %w", err)
		}
		return "", &RunFailed{
			Detail: fmt.Sprintf("delegate to hrn: %s", err),
			Report: "hrn could not run the task: " + ran.cleaner.quote(err.Error()),
		}, nil
	}
	executed := ran.report()
	if result.Status != "ok" {
		report := fmt.Sprintf("hrn run %s ended with status %s.", ran.cleaner.clean(result.RunID, progressTool), ran.cleaner.clean(result.Status, progressTool))
		if len(ran.errors) > 0 {
			report += " It reported: " + strings.Join(ran.errors, "; ") + "."
		}
		if final := ran.cleaner.quote(result.Final); final != "" {
			report += " Its answer: " + final
		} else {
			report += " Its answer was empty."
		}
		detail := fmt.Sprintf("hrn run %s ended with status %s.\n", result.RunID, result.Status)
		if len(ran.errors) > 0 {
			detail += "Errors the run reported:\n- " + strings.Join(ran.errors, "\n- ") + "\n"
		}
		return "", &RunFailed{Detail: detail + executed + "\n\nThe run's answer:\n" + result.Final, Report: report}, nil
	}
	text := fmt.Sprintf("Status: %s\nRun ID: %s\nBackend: %s\n%s\n\nThe run's answer:\n%s", result.Status, result.RunID, result.Backend, executed, result.Final)
	if t.RecordDelegation != nil {
		user, _ := memory.UserFrom(ctx)
		if err := t.RecordDelegation(result.RunID, user, approval.SessionFrom(ctx)); err != nil {
			log.Printf("hrn run %s was not recorded for knowledge review: %s", terminal.Field(result.RunID), terminal.Field(err.Error()))
			text += "\nThis run was not recorded for knowledge review."
		}
	}
	return text, nil, nil
}
