package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/common/executil"
)

var programPerform = performProgram

// messagePerform sends a message command. The daemon installs its sender
// (SetMessageSender); until then a message step fails, visibly.
var messagePerform = func(_ context.Context, _ string, command engine.Command) (Result, error) {
	now := time.Now().UTC()
	return Result{StartedAt: now, FinishedAt: now, Observation: engine.ProgramObservation{
		CommandID: command.ID, NodeID: command.NodeID, Outcome: engine.ProgramFailed, ExitCode: -1,
		Error: "no message sender is installed in this daemon",
	}}, nil
}

// SetMessageSender installs how message commands are sent. send returns the
// outcome as a Result whose Observation names the command; it is called from
// a worker goroutine, with the claimed command only.
func SetMessageSender(send func(ctx context.Context, runID string, command engine.Command) (Result, error)) {
	messagePerform = send
}

const (
	DefaultProgramTimeout     = 10 * time.Minute
	MaxProgramTimeout         = time.Hour
	MaxOutputTailBytes        = 16 * 1024
	MaxProgramArgs            = 256
	MaxProgramExecutableBytes = 4 * 1024
	MaxProgramArgBytes        = 16 * 1024
	MaxProgramArgvBytes       = 32 * 1024
	MaxProgramErrorBytes      = 4 * 1024
	MaxEnvironmentValue       = 16 * 1024
	MaxEnvironmentBytes       = 64 * 1024
	programWaitDelay          = time.Second
)

var ErrUnauthorized = errors.New("program execution is not authorized for this run")

type Result struct {
	Observation     engine.ProgramObservation `json:"observation"`
	StartedAt       time.Time                 `json:"startedAt"`
	FinishedAt      time.Time                 `json:"finishedAt"`
	Dispatched      bool                      `json:"dispatched"`
	TimedOut        bool                      `json:"timedOut,omitempty"`
	Canceled        bool                      `json:"canceled,omitempty"`
	Stdout          string                    `json:"stdout,omitempty"`
	Stderr          string                    `json:"stderr,omitempty"`
	StdoutTruncated bool                      `json:"stdoutTruncated,omitempty"`
	StderrTruncated bool                      `json:"stderrTruncated,omitempty"`
	CleanupError    string                    `json:"cleanupError,omitempty"`
	// Message is what a message command sent, and to whom.
	Message *MessageReport `json:"message,omitempty"`
}

// MessageReport is what one message attempt sent: its subject and text as
// sent (step outputs filled in) and every delivery it made. A failed attempt
// reports the deliveries it made before it failed, so a retry skips them.
type MessageReport struct {
	Subject   string            `json:"subject,omitempty"`
	Text      string            `json:"text"`
	Delivered []MessageDelivery `json:"delivered,omitempty"`
	// Round is the loop round the attempt sent in (0 outside loops): a
	// retry in the same round skips who already has it, a new round does not.
	Round int `json:"round,omitempty"`
}

// MessageDelivery is one recipient a message reached: To is the authored
// recipient it came from (role:reviewer), Key who it reached (operator, or
// an agent id) and Name that one for a person to read.
type MessageDelivery struct {
	To   string `json:"to"`
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
}

// Perform runs one claimed permission's program: argv without a shell, waited
// for through process cleanup.
//
// It is the ONLY executor entry point a worker goroutine may call. It reads
// nothing but the permission's own immutable command, mutates no run or
// checkpoint state, and touches no store. Everything durable about the result
// happens later, in the owner, through Observe. The permission must already
// have been Claimed by that owner, which is what proves the authorization was
// checked against this exact command and that no second worker can run it.
func Perform(ctx context.Context, dispatch *Dispatch) (Result, error) {
	if dispatch == nil || !dispatch.claimed.Load() {
		return Result{}, ErrStaleDispatch
	}
	// Consume the permission BEFORE the external program can start. This is the
	// last line of defence against running one command twice: it does not
	// assume the caller followed Claim-then-Perform-once, and it holds for a
	// concurrent second attempt as much as a sequential one. A program that
	// then fails, times out, or is cancelled does not hand the permission back.
	if !dispatch.spent.CompareAndSwap(false, true) {
		return Result{}, ErrStaleDispatch
	}
	if dispatch.command.Kind == engine.CommandMessage {
		return messagePerform(ctx, dispatch.runID, dispatch.command)
	}
	return programPerform(ctx, dispatch.runID, dispatch.command, dispatch.bounds)
}

func performProgram(ctx context.Context, runID string, command engine.Command, bounds *ProgramBounds) (Result, error) {
	started := time.Now().UTC()
	result := Result{
		StartedAt: started,
		Observation: engine.ProgramObservation{
			CommandID: command.ID, NodeID: command.NodeID,
			Outcome: engine.ProgramFailed, ExitCode: -1,
		},
	}
	timeout, err := validateProgram(command.Program)
	if err != nil {
		result.FinishedAt = time.Now().UTC()
		result.Observation.Error = boundedError(err.Error())
		return result, nil
	}
	environment, err := programEnvironment(runID, command.ID)
	if err != nil {
		result.FinishedAt = time.Now().UTC()
		result.Observation.Error = boundedError(err.Error())
		return result, nil
	}

	argv, err := boundedProgramArgv(command.Program, bounds)
	if err != nil {
		// Fail closed: a scope whose bounds cannot be enforced never runs its
		// program unconfined instead.
		result.FinishedAt = time.Now().UTC()
		result.Observation.Error = boundedError(err.Error())
		return result, nil
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stdout := newTailBuffer(MaxOutputTailBytes)
	stderr := newTailBuffer(MaxOutputTailBytes)
	cmd := osexec.CommandContext(runCtx, argv[0], argv[1:]...)
	configureProgramCommand(cmd)
	if bounds != nil {
		cmd.Dir = bounds.Cwd
	}
	cmd.Env = environment
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	runErr := executil.RunDrained(cmd, programWaitDelay)
	result.Dispatched = cmd.Process != nil
	if cleanupErr := cleanupProgramCommand(cmd); cleanupErr != nil {
		result.CleanupError = boundedError(cleanupErr.Error())
		if runErr == nil {
			runErr = fmt.Errorf("process-group cleanup: %w", cleanupErr)
		} else {
			runErr = fmt.Errorf("%v; process-group cleanup: %w", runErr, cleanupErr)
		}
	}
	result.FinishedAt = time.Now().UTC()
	result.Stdout, result.Stderr = stdout.String(), stderr.String()
	result.StdoutTruncated, result.StderrTruncated = stdout.Truncated(), stderr.Truncated()
	if cmd.ProcessState != nil {
		result.Observation.ExitCode = cmd.ProcessState.ExitCode()
	}
	if runErr == nil && result.Observation.ExitCode == 0 {
		result.Observation.Outcome = engine.ProgramSucceeded
		return result, nil
	}
	cause := context.Cause(runCtx)
	result.TimedOut = errors.Is(cause, context.DeadlineExceeded)
	result.Canceled = !result.TimedOut && cause != nil
	switch {
	case result.TimedOut:
		result.Observation.Error = boundedError(fmt.Sprintf("program timed out after %s", timeout))
	case result.Canceled:
		result.Observation.Error = boundedError("program canceled: " + cause.Error())
	case runErr != nil:
		result.Observation.Error = boundedError(withStderrTail(runErr.Error(), result.Stderr))
	default:
		result.Observation.Error = boundedError(withStderrTail(fmt.Sprintf("program exited with code %d", result.Observation.ExitCode), result.Stderr))
	}
	return result, nil
}

// withStderrTail adds a failed program's last stderr line to its error, so
// a run that stops there says why ("exit status 1: 3 tests failed"), not
// only that it did.
func withStderrTail(err, stderr string) string {
	lines := strings.Split(strings.TrimRight(stderr, " \t\r\n"), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return err
	}
	return err + ": " + last
}

// Observe atomically commits one worker's program observation together with
// whatever the engine can immediately advance and the at-most-one command that
// advance plans. It is owner-only, and it is the single point at which an
// external program's outcome becomes durable.
//
// Committing the observation and its follow-on plan in one transaction is what
// makes a finished branch refill exactly one concurrency slot without ever
// leaving a gap a crash could land in. The owner tops up the rest of its
// capacity with Prepare.
//
// A commit failure drops the spent permission: the program may really have run,
// so the durable command stays outstanding and becomes explicitly reconcilable
// exactly as a cold load would leave it.
func Observe(run *Run, dispatch *Dispatch, result Result) (*Dispatch, error) {
	// Claimed, still live, and still this run's permission for that node. It
	// deliberately does NOT require the permission to be spent: the owner
	// substitutes its own performer at the worker boundary, and whether that
	// performer went through Perform is not Observe's business. Running a
	// command at most once is enforced where the program actually starts.
	if run == nil || dispatch == nil || dispatch.owner != run || !dispatch.claimed.Load() ||
		run.dispatches[dispatch.command.NodeID] != dispatch {
		return nil, ErrStaleDispatch
	}
	command := dispatch.command
	if result.Observation.CommandID != command.ID || result.Observation.NodeID != command.NodeID {
		return nil, ErrStaleDispatch
	}
	next, err := engine.Apply(run.checkpoint, run.definition, engine.Transition{
		Kind: engine.TransitionProgramObserved, Observation: &result.Observation,
	})
	if err != nil {
		return nil, err
	}
	observedKind := "program_observed"
	if command.Kind == engine.CommandMessage {
		observedKind = "message_sent"
	}
	observed := event(observedKind, &command, EngineActor, result)
	// Settling this observation can activate more than one branch; the follow-on
	// advance plans one of them. The branches it did not plan stay ready until
	// the owner has capacity for them.
	//
	// A held run settles the same advance but plans nothing: the attempt that
	// was in flight is recorded, and its successor waits for the release.
	var advanced engine.Checkpoint
	var planned *engine.Command
	if run.held {
		advanced, err = engine.AdvanceUntilQuiescent(next, run.definition)
	} else {
		advanced, planned, _, err = engine.AdvanceAndPlan(next, run.definition)
	}
	if err != nil {
		return nil, err
	}
	plannedBounds := run.programBounds(planned)
	// A failed check or review verdict reworks its compound, and this
	// observation named the only gate that could have happened at. The row goes
	// immediately after the verdict that caused it.
	input := append([]db.ProcessRunEvent{observed},
		causedStageReset(run.definition, command.NodeID, run.checkpoint, advanced)...)
	// The observation is the input, what it settled at a join: any reducer comes
	// next, and the advance's own effects last. The join arrivals are read across
	// the whole commit rather than just the advance: this observation may itself
	// be the arrival that won a reducer, or a late one at a reducer somebody else
	// already won.
	// The awaited-obligation diff is taken across the WHOLE commit rather than
	// across the follow-on advance, which is what makes an obligation this very
	// observation created — a plan stage succeeding into its approval gate —
	// record its window in the same transaction that opened it.
	events := commitEvidence(run.definition, run.checkpoint, advanced,
		input, advanceEvidence(planned, plannedBounds), true)
	if err := persistEvents(run, advanced, events); err != nil {
		Abandon(run, dispatch)
		return nil, fmt.Errorf("program observation is not durable; reconciliation required: %w", err)
	}
	if planned != nil && planned.Kind == engine.CommandHuman {
		// A person's step is open once committed and needs no worker, so the
		// follow-on is whatever planning finds past it.
		return Prepare(run)
	}
	if planned != nil {
		return run.grant(*planned, plannedBounds), nil
	}
	return nil, nil
}

// boundedProgramArgv is the argv that runs program inside bounds.
func boundedProgramArgv(program engine.ProgramCommand, bounds *ProgramBounds) ([]string, error) {
	argv := append([]string{program.Run}, program.Args...)
	if bounds == nil {
		return argv, nil
	}
	if bounds.Error != "" {
		return nil, fmt.Errorf("program not started: the run scope's bounds cannot be enforced: %s", bounds.Error)
	}
	if bounds.Wrap == nil {
		return argv, nil
	}
	wrapped, err := bounds.Wrap(argv)
	if err != nil {
		return nil, fmt.Errorf("program not started: the run scope's bounds cannot be enforced: %w", err)
	}
	if len(wrapped) == 0 {
		return nil, fmt.Errorf("program not started: the run scope's sandbox rendered no command")
	}
	return wrapped, nil
}

func validateProgram(program engine.ProgramCommand) (time.Duration, error) {
	if strings.TrimSpace(program.Run) == "" || len(program.Run) > MaxProgramExecutableBytes || !utf8.ValidString(program.Run) || strings.IndexByte(program.Run, 0) >= 0 {
		return 0, fmt.Errorf("program executable must be valid UTF-8 without NUL and at most %d bytes", MaxProgramExecutableBytes)
	}
	if len(program.Args) > MaxProgramArgs {
		return 0, fmt.Errorf("program argv exceeds %d arguments", MaxProgramArgs)
	}
	total := len(program.Run)
	for index, arg := range program.Args {
		if len(arg) > MaxProgramArgBytes || !utf8.ValidString(arg) || strings.IndexByte(arg, 0) >= 0 {
			return 0, fmt.Errorf("program args[%d] must be valid UTF-8 without NUL and at most %d bytes", index, MaxProgramArgBytes)
		}
		total += len(arg)
		if total > MaxProgramArgvBytes {
			return 0, fmt.Errorf("program argv exceeds %d bytes", MaxProgramArgvBytes)
		}
	}
	if strings.TrimSpace(program.Timeout) == "" {
		return DefaultProgramTimeout, nil
	}
	timeout, err := time.ParseDuration(strings.TrimSpace(program.Timeout))
	if err != nil || timeout <= 0 || timeout > MaxProgramTimeout {
		return 0, fmt.Errorf("program timeout must be greater than zero and at most %s", MaxProgramTimeout)
	}
	return timeout, nil
}

func programEnvironment(runID, commandID string) ([]string, error) {
	names := [...]string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL"}
	environment := make([]string, 0, len(names)+2)
	total := 0
	appendEntry := func(name, value string) error {
		if len(value) > MaxEnvironmentValue || !utf8.ValidString(value) || strings.IndexByte(value, 0) >= 0 {
			return fmt.Errorf("program environment variable %s exceeds its safe bound", name)
		}
		entry := name + "=" + value
		total += len(entry)
		if total > MaxEnvironmentBytes {
			return fmt.Errorf("program environment exceeds %d bytes", MaxEnvironmentBytes)
		}
		environment = append(environment, entry)
		return nil
	}
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			if err := appendEntry(name, value); err != nil {
				return nil, err
			}
		}
	}
	if err := appendEntry("TCLAUDE_PROCESS_RUN_ID", runID); err != nil {
		return nil, err
	}
	if err := appendEntry("TCLAUDE_PROCESS_COMMAND_ID", commandID); err != nil {
		return nil, err
	}
	return environment, nil
}

func boundedError(value string) string {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= MaxProgramErrorBytes {
		return value
	}
	value = value[:MaxProgramErrorBytes]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

type tailBuffer struct {
	maximum   int
	data      []byte
	truncated bool
}

func newTailBuffer(maximum int) *tailBuffer { return &tailBuffer{maximum: maximum} }

func (b *tailBuffer) Write(p []byte) (int, error) {
	written := len(p)
	if b.maximum <= 0 {
		b.truncated = b.truncated || len(p) > 0
		return written, nil
	}
	if len(p) >= b.maximum {
		b.truncated = b.truncated || len(p) > b.maximum || len(b.data) > 0
		b.data = append(b.data[:0], p[len(p)-b.maximum:]...)
		return written, nil
	}
	if overflow := len(b.data) + len(p) - b.maximum; overflow > 0 {
		b.truncated = true
		copy(b.data, b.data[overflow:])
		b.data = b.data[:len(b.data)-overflow]
	}
	b.data = append(b.data, p...)
	return written, nil
}

func (b *tailBuffer) String() string  { return strings.ToValidUTF8(string(b.data), "?") }
func (b *tailBuffer) Truncated() bool { return b.truncated }
