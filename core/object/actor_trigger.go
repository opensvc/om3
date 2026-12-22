package object

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/rs/zerolog"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/trigger"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/key"
)

// triggerSection is the section of the triggers of the object, run once
// around an action of its instance. A resource section sets the triggers of
// its resource, and takes none from this one.
const triggerSection = "DEFAULT"

// TriggerCommand returns the command of the trigger hook of the resource
// rid, as blocking_post_provision, evaluated now, as the trigger runs. The
// DEFAULT section in place of a rid names the trigger of the object.
//
// The command of a resource is evaluated when the action reaches the
// resource, before it acts: a post trigger naming what the action makes, as
// the mount point of the volume the resource provisions, would read it
// empty. Evaluated at the time it runs, it reads what the action made.
//
// A reference evaluating only at run time that is not available, as the
// mount point of a volume not provisioned or the devices of a disk not
// started, fails the evaluation, rather than run the command with a path
// left empty: "rm -rf {volume#1.mnt}/cache" would remove /cache.
func (t *actor) TriggerCommand(rid, hook string) (string, error) {
	k := key.New(rid, hook)
	v, err := t.config.EvalStrictAs(k, "", judgeRuntimeReference)
	if err != nil {
		return "", fmt.Errorf("%s: %w", k, err)
	}
	s, _ := v.(string)
	return s, nil
}

// judgeRuntimeReference refuses a reference evaluating only at run time that
// failed or evaluated empty: nothing a command can act on.
func judgeRuntimeReference(ref, val string, err error) error {
	if !isRuntimeReference(ref) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("{%s}: %w", ref, err)
	}
	if strings.TrimSpace(val) == "" {
		return fmt.Errorf("{%s} evaluates empty", ref)
	}
	return nil
}

// actionTriggers runs the triggers the DEFAULT section sets for the action
// of ctx, before or after its resources, as v2 did: once for the action,
// however many resources it acts on, and whichever it selects.
//
// The blocking trigger runs first, as the triggers of a resource do, and
// its error is returned, for the action to fail on. The error of the other
// one is a warning.
//
// The commands run as the triggers of a resource do: evaluated now, within
// the timeout of the action, in a process group of their own, with the
// environment of the action and an empty OPENSVC_RID.
func (t *actor) actionTriggers(ctx context.Context, hook trigger.Hook) error {
	action := actioncontext.Props(ctx).Triggers
	if action == "" {
		return nil
	}
	if err := t.actionTrigger(ctx, trigger.Block, hook, action); err != nil {
		return fmt.Errorf("%s %s trigger: %w", hook, action, err)
	}
	if err := t.actionTrigger(ctx, trigger.NoBlock, hook, action); err != nil {
		code := 0
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
		t.log.Warnf("trigger: %s (exitcode %d)", err, code)
	}
	return nil
}

func (t *actor) actionTrigger(ctx context.Context, blocking trigger.Blocking, hook trigger.Hook, action string) error {
	option := hook.String() + "_" + action
	if blocking == trigger.Block {
		option = "blocking_" + option
	}
	s, err := t.TriggerCommand(triggerSection, option)
	if err != nil {
		return fmt.Errorf("trigger %s %s %s not run: %w", blocking, hook, action, err)
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	cmdArgs, err := command.CmdArgsFromString(s)
	if err != nil {
		return err
	}
	if len(cmdArgs) == 0 {
		return nil
	}
	t.log.Infof("trigger %s %s %s: %s", blocking, hook, action, s)
	cmd := command.New(
		command.WithContext(ctx),
		command.WithProcessGroup(),
		command.WithName(cmdArgs[0]),
		command.WithVarArgs(cmdArgs[1:]...),
		command.WithLogger(t.log),
		command.WithEnv(t.actionTriggerEnv(ctx)),
		command.WithStdoutLogLevel(zerolog.InfoLevel),
		command.WithStderrLogLevel(zerolog.ErrorLevel))
	return cmd.Run()
}

// actionTriggerEnv returns what a trigger of the object adds to the
// environment of the process: the variables naming the object and the
// action set again, and OPENSVC_RID emptied, the command adding to the
// environment and removing nothing. The action of a volume, done by a
// resource of this object within this process, sets the variables of the
// volume, and the command running a trigger of the object may be a trigger
// of a resource of another one.
func (t *actor) actionTriggerEnv(ctx context.Context) []string {
	action := actioncontext.Props(ctx)
	leader := "0"
	switch action.Name {
	case "provision", "unprovision":
		if actioncontext.IsLeader(ctx) {
			leader = "1"
		}
	}
	return []string{
		"OPENSVC_SVCPATH=" + t.path.String(),
		"OPENSVC_SVCNAME=" + t.path.Name,
		"OPENSVC_NAMESPACE=" + t.path.Namespace,
		"OPENSVC_ACTION=" + action.Name,
		"OPENSVC_LEADER=" + leader,
		"OPENSVC_RID=",
	}
}
