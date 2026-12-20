package schedule

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/internal/proctree"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/loop"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/provider"
	"github.com/cristiangirlea/adanext-ada/tool"
)

type Runner struct {
	Store      Store
	Loop       *loop.Loop
	Owner      string
	History    int
	WithoutEnv []string
	Gate       *execgate.Gate
	Isolation  *isolation.Settings
	Deliver    func(context.Context, Target, string) error
	Status     func(string)
	Now        func() time.Time
	Ticks      <-chan time.Time
	mu         sync.Mutex
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
func (r *Runner) log(line string) {
	if r.Status != nil {
		r.Status(line)
	}
}

// Serve consumes ticks synchronously so a slow job cannot overlap the next tick.
func (r *Runner) Serve(ctx context.Context) {
	ticks := r.Ticks
	if ticks == nil {
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		ticks = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
				r.log(err.Error())
			}
		}
	}
}
func (r *Runner) Tick(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	jobs, err := r.Store.List()
	if err != nil {
		return err
	}
	var errs []error
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := r.now()
		due, err := j.due(now)
		if err != nil {
			errs = append(errs, fmt.Errorf("job %s: %w", j.ID, err))
			continue
		}
		if !due {
			continue
		}
		job, due, err := r.Store.claim(j.ID, now, false)
		if errors.Is(err, errUnknownJob) {
			continue
		}
		if err == nil && due {
			_, err = r.execute(ctx, job, true)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("job %s: %w", j.ID, err))
		}
	}
	return errors.Join(errs...)
}
func (r *Runner) RunLocal(ctx context.Context, id string) (Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	j, _, err := r.Store.claim(id, r.now(), true)
	if err != nil {
		return Run{}, err
	}
	return r.execute(ctx, j, false)
}

const outputLimit = 64 << 10

func tail(s string) string {
	if len(s) > outputLimit {
		s = s[len(s)-outputLimit:]
		for len(s) > 0 && !utf8.RuneStart(s[0]) {
			s = s[1:]
		}
	}
	return strings.ToValidUTF8(s, "?")
}
func (r *Runner) execute(ctx context.Context, j Job, deliver bool) (Run, error) {
	run := Run{Job: j.ID, Started: j.LastRun, Status: "ok"}
	var err error
	if j.Kind == "prompt" {
		var missing *tool.MissingFacts
		run.Output, missing, err = r.prompt(ctx, j)
		if missing != nil {
			// The chat gets what to add to the job, never an answer built on a guess.
			run.Status = "needs input"
			run.Output = fmt.Sprintf("Scheduled job %s stopped: it needs information it was not given.\n%sAdd it to the job's prompt.", noticeName(j), missing.List())
		}
	} else {
		run.Output, run.Status, err = r.script(ctx, j)
	}
	if err != nil {
		run.Status = "error"
		run.Output = err.Error()
	}
	if deliver && j.Target != (Target{}) {
		message := run.Output
		if j.Kind == "script" {
			message = run.Status + "\n" + message
		}
		if r.Deliver == nil {
			err = fmt.Errorf("channel %q is not running", j.Target.Channel)
		} else {
			wait, cancel := context.WithTimeout(ctx, j.Budget.Timeout)
			err = r.Deliver(wait, j.Target, message)
			cancel()
		}
		run.Delivered = err == nil
		if err != nil {
			r.log(fmt.Sprintf("job %s delivery to %s: %v", j.ID, j.Target, err))
		}
	}
	run.Output = tail(run.Output)
	run.Finished = r.now().UTC()
	return run, r.Store.record(run)
}

const noticeNameLimit = 64

// noticeName keeps a notice to one short message however long the job's name is.
func noticeName(j Job) string {
	name := j.Name
	if len(name) <= noticeNameLimit {
		return strconv.Quote(name)
	}
	cut := noticeNameLimit
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return strconv.Quote(name[:cut]+"...") + " (" + j.ID + ")"
}

func (r *Runner) prompt(ctx context.Context, j Job) (string, *tool.MissingFacts, error) {
	if r.Loop == nil {
		return "", nil, fmt.Errorf("scheduled prompt requires a conversation provider")
	}
	m := r.Store.Memory
	session, err := m.OpenScheduled(r.Owner, j.ID)
	if err != nil {
		return "", nil, err
	}
	history, err := m.History(session.ID, r.History)
	if err != nil {
		return "", nil, err
	}
	ctx = approval.WithApprover(approval.WithSession(memory.WithUser(ctx, r.Owner), session.ID), nil)
	if j.Target.Channel != "" {
		// A job that answers into a chat honours that chat's hold.
		ctx = tool.WithDelegationHold(ctx, func() (bool, error) {
			held, err := m.DelegationHeld(r.Owner, j.Target.Channel, j.Target.Chat)
			if err != nil {
				r.log(fmt.Sprintf("job %s read delegation hold: %v", j.ID, err))
			}
			return held, err
		})
	}
	turn := *r.Loop
	turn.MaxIterations, turn.Timeout, turn.StopOnApproval = j.Budget.MaxIterations, j.Budget.Timeout, true
	var missing *tool.MissingFacts
	turn.OnMissing = func(f *tool.MissingFacts) { missing = f }
	answer, next, err := turn.Turn(ctx, history, j.Prompt)
	if err != nil {
		return "", nil, err
	}
	last := &next[len(next)-1]
	if last.Text() != answer {
		last.Content = []provider.Block{{Type: "text", Text: answer}}
	}
	if err = m.Append(session.ID, "schedule", j.ID, r.Owner, next[len(history):]...); err != nil {
		return "", nil, err
	}
	return answer, missing, nil
}

type outputTail []byte

func (t *outputTail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= outputLimit {
		*t = append((*t)[:0], p[n-outputLimit:]...)
	} else {
		drop := max(0, len(*t)+n-outputLimit)
		*t = append((*t)[:copy(*t, (*t)[drop:])], p...)
	}
	return n, nil
}

// gateGrace is how long Ada waits past a script's timeout before it kills the gate's tree itself,
// so the gate stops the script and writes its audit line first.
var gateGrace = 10 * time.Second

// prepareAccount is replaced in tests, which have no second account to run as.
var prepareAccount = isolation.Settings.PrepareAccount

// stopGrace is how long a gate asked to stop has before Ada kills what it started.
var stopGrace = 5 * time.Second

func (r *Runner) script(ctx context.Context, j Job) (output, status string, err error) {
	if r.Gate == nil {
		return "", "", fmt.Errorf("script jobs run only through adanext-exec, and none is set up")
	}
	var work, state, data string
	err = r.Store.Memory.WithScheduleFiles(func(root *os.Root) error {
		for _, dir := range []string{"work", "gate-state"} {
			if err := root.MkdirAll(dir, 0700); err != nil {
				return err
			}
		}
		var err error
		if work, err = filepath.Abs(filepath.Join(root.Name(), "work")); err != nil {
			return err
		}
		if state, err = filepath.Abs(filepath.Join(root.Name(), "gate-state")); err != nil {
			return err
		}
		// The schedule's files sit in Ada's data directory.
		data, err = filepath.Abs(filepath.Dir(root.Name()))
		return err
	})
	if err != nil {
		return "", "", fmt.Errorf("prepare script directory: %w", err)
	}
	gate := r.Gate
	env, err := childenv.Build(childenv.System, r.WithoutEnv)
	if err != nil {
		return "", "", err
	}
	// Only isolated work can be held to the listed hosts; anywhere else they would mean nothing.
	// A container job without egress is refused when its containers are prepared.
	if len(j.Hosts) > 0 && (r.Isolation == nil || !r.Isolation.On() || r.Isolation.Mode == isolation.User && r.Isolation.Egress == "") {
		mode := isolation.None
		if r.Isolation != nil && r.Isolation.Mode != "" {
			mode = r.Isolation.Mode
		}
		return "", "", fmt.Errorf("job %s lists hosts, and isolation.mode %s does not limit its network; it needs isolation.mode container or user with isolation.egress set", j.ID, mode)
	}
	// A script job always starts from a schedule, so it runs isolated whenever isolation is on.
	var interrupt func(*os.Process) error
	if r.Isolation != nil && r.Isolation.On() {
		var run *isolation.Run
		var perr error
		if r.Isolation.Mode == isolation.User {
			// The account must reach none of Ada's data, so its work folder is the setting's own.
			if run, perr = prepareAccount(*r.Isolation, *r.Gate, []string{data}, r.WithoutEnv); perr == nil {
				work, interrupt = run.Work, run.Interrupt
				// The account reaches the listed hosts through a proxy on loopback, and nothing else
				// only by the firewall rules the user set up.
				perr = run.HoldTo(*r.Isolation, *r.Gate, state, r.WithoutEnv, j.Hosts)
			}
		} else {
			run, perr = r.Isolation.Prepare(*r.Gate, work, state, r.WithoutEnv, j.Hosts)
		}
		if perr != nil {
			return "", "", perr
		}
		defer func() {
			// A container that outlived the run, or audit lines that could not be kept, are reported.
			rerr := run.Remove()
			if run.Notes != "" && err == nil {
				output = tail(output + "\n" + run.Notes)
			}
			if rerr != nil {
				r.log(fmt.Sprintf("schedule: job %s: %v", j.ID, rerr))
				if err != nil {
					// The caller reports err in place of the output.
					err = errors.Join(err, rerr)
				} else {
					output += "\n" + rerr.Error()
				}
			}
		}()
		gate, env = &run.Gate, run.Env
	}
	if err := gate.Check(ctx, env); err != nil {
		return "", "", err
	}
	cmd, err := gate.Command(j.Argv, env, execgate.Options{Session: "schedule:" + j.ID, Timeout: j.Budget.Timeout})
	if err != nil {
		return "", "", err
	}
	cmd.WaitDelay = time.Second
	cmd.Dir = work
	ctx, cancel := context.WithTimeout(ctx, j.Budget.Timeout+gateGrace)
	defer cancel()
	var mu sync.Mutex
	var out, stderr outputTail
	cmd.Stdout = lockedWriter{&mu, &out}
	cmd.Stderr = lockedWriter{&mu, io.MultiWriter(&out, &stderr)}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	started := time.Now()
	kill, release, err := proctree.Start(cmd)
	if err != nil {
		return "", "", fmt.Errorf("start adanext-exec: %w", err)
	}
	defer release()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		kill()
	case <-ctx.Done():
		gone := false
		if interrupt != nil && interrupt(cmd.Process) == nil {
			// The gate stops a tree Ada cannot signal; killing first would leave it running.
			select {
			case <-done:
				gone = true
			case <-time.After(stopGrace):
			}
		}
		kill()
		if !gone {
			<-done
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return tail(string(out)), "timeout", nil
	}
	if ctx.Err() != nil {
		return tail(string(out)), "canceled", nil
	}
	var exited *exec.ExitError
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) && !errors.As(err, &exited) {
		return "", "", fmt.Errorf("wait for adanext-exec: %w", err)
	}
	code := cmd.ProcessState.ExitCode()
	switch outcome, message := execgate.Judge(code, string(stderr), time.Since(started) >= j.Budget.Timeout); outcome {
	case execgate.Refused, execgate.TimedOut:
		return tail(string(out)), string(outcome), nil
	case execgate.NotRun:
		return "", "", fmt.Errorf("adanext-exec did not run the script: %s", message)
	case execgate.After:
		return "", "", fmt.Errorf("the script ran, but adanext-exec failed after it: %s", message)
	}
	return tail(string(out)), fmt.Sprintf("exit %d", code), nil
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
