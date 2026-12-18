package command

import (
	"bufio"
	"context"
	"time"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/plog"
)

// WithName sets the process args[0]
func WithName(name string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.name = name
		return nil
	})
}

// WithArgs sets the process args[1:] from a string slice
func WithArgs(args []string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.args = args
		return nil
	})
}

// WithContext sets a custom context.Context for the command execution,
// using context.Background() if none is provided.
func WithContext(ctx context.Context) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		if ctx == nil {
			ctx = context.Background()
		}
		t.ctx = ctx
		return nil
	})
}

// WithSignalRelay passes the signal the relay of ctx receives on to the
// command, see util/signalrelay, rather than leaving it running when the
// signal ends the process running it. The command is not cancelled: it ends
// as the signal makes it, and is waited on.
func WithSignalRelay(ctx context.Context) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.relayCtx = ctx
		return nil
	})
}

// WithProcessGroup runs the command in a process group of its own, which a
// cancel of its context ends as a whole: the group gets SIGTERM, and SIGKILL
// at the end of the stop grace, see WithStopGrace. The processes the command
// started die with it, rather than outliving it holding its output.
func WithProcessGroup() funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.processGroup = true
		return nil
	})
}

// WithGroupReleasedAtExit releases the process group of the command, see
// WithProcessGroup, as soon as the command exits: the processes it left in
// its group run on, whatever they hold of its output and whatever ends its
// context later, and the command says its own exit code. What it wrote
// before it exited is read, and nothing is waited for after that.
//
// It is for the command whose job is to leave processes running, as the
// start command of a forking application, whose script may put a daemon in
// the background with no redirection of its outputs and no session of its
// own. A cancel reaching the command while it runs ends its group as a
// whole, as with no such option.
//
// Out of Linux, the exit of the command is seen only once os/exec waited
// it, which calls no cancel from then on: its output is waited for
// ReleasedOutputDelay, rather than read with no wait.
func WithGroupReleasedAtExit() funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.groupReleasedAtExit = true
		return nil
	})
}

// WithStopGrace sets how long the process group of a cancelled command is
// given to end on SIGTERM before it is killed, DefaultStopGrace by default.
// Zero kills it at once.
func WithStopGrace(d time.Duration) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.stopGrace = d
		return nil
	})
}

// WithVarArgs sets the process args[1:] from a variadic string slice
func WithVarArgs(args ...string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.args = args
		return nil
	})
}

// WithLogger defines the Logger that will receive this pkg logs and process outputs
func WithLogger(l *plog.Logger) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.log = l
		return nil
	})
}

// WithLogger defines the Logger that will receive this pkg logs and process outputs
func WithPrompt(l *bufio.Reader) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.promptReader = l
		return nil
	})
}

// WithTimeout sets the max duration the process is allowed to run. After this duration,
// the process is killed and an error is reported.
func WithTimeout(timeout time.Duration) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.timeout = timeout
		return nil
	})
}

// WithCommandLogLevel show command name and args during Start
//
//	default zerolog.DebugLevel
func WithCommandLogLevel(l zerolog.Level) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.commandLogLevel = l
		return nil
	})
}

// WithWaitDelay bounds how long a command is given, after it has exited, for
// the output it wrote to reach this process.
//
// Zero waits for the output pipes to reach EOF however long that takes, which
// is never when the command left something behind holding them open. The
// default is DefaultWaitDelay, and a command whose output is worth waiting
// longer for can say so.
func WithWaitDelay(d time.Duration) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.waitDelay = d
		return nil
	})
}

// WithIgnoredExitCodes set alternate list of successful exit codes.
//
//	exit codes are checked during Wait().
//	- default successful exit code is 0 when WithIgnoredExitCodes is not used
//	- Ignore all exit codes: WithIgnoredExitCodes()
//	- Accept 0, 1 or 6 exit code: WithIgnoredExitCodes(0, 1, 6)
func WithIgnoredExitCodes(codes ...int) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.okExitCodes = codes
		return nil
	})
}

// WithErrorExitCodeLogLevel sets the level of the log entries for error exit code.
func WithErrorExitCodeLogLevel(l zerolog.Level) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.errorExitCodeLogLevel = l
		return nil
	})
}

// WithLogLevel sets the level of the log entries.
func WithLogLevel(l zerolog.Level) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.logLevel = l
		return nil
	})
}

// WithStdoutLogLevel sets the level of the log entries coming from the process stdout.
// If not set, stdout lines are not logged.
func WithStdoutLogLevel(l zerolog.Level) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.stdoutLogLevel = l
		return nil
	})
}

// WithStderrLogLevel sets the level of the log entries coming from the process stderr
// If not set, stderr lines are not logged.
func WithStderrLogLevel(l zerolog.Level) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.stderrLogLevel = l
		return nil
	})
}

// WithBufferedStdout activates the buffering of the lines emitted by the process on stdout
func WithBufferedStdout() funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.bufferStdout = true
		return nil
	})
}

// WithBufferedStderr activates the buffering of the lines emitted by the process on stderr
func WithBufferedStderr() funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.bufferStderr = true
		return nil
	})
}

func WithUser(user string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.user = user
		return nil
	})
}

func WithGroup(group string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.group = group
		return nil
	})
}

func WithCWD(cwd string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.cwd = cwd
		return nil
	})
}

func WithVarEnv(env ...string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.env = append(t.env, env...)
		return nil
	})
}

func WithEnv(env []string) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.env = append(t.env, env...)
		return nil
	})
}

// WithOnStdoutLine has f called with each line the command writes on its
// stdout, whole whatever its length: the lines are the caller's to parse,
// and a command writing no newline has its output kept until it ends. The
// lines only logged, WithStdoutLogLevel with no handler, are cut at 64 KiB.
func WithOnStdoutLine(f func(string)) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.onStdoutLine = f
		return nil
	})
}

// WithOnStderrLine is WithOnStdoutLine for the stderr of the command. A
// caller after the reason an om command failed only uses WithErrorReason,
// which keeps no more than 64 KiB of a line.
func WithOnStderrLine(f func(string)) funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.onStderrLine = f
		return nil
	})
}

// WithErrorReason has the command keep what it says on the last "Error: "
// line of its stderr, ErrorReason: the reason an om command failed, which a
// daemon running it, with no terminal to show its stderr, says with the
// failure.
func WithErrorReason() funcopt.O {
	return funcopt.F(func(i interface{}) error {
		t := i.(*T)
		t.keepErrorReason = true
		return nil
	})
}
