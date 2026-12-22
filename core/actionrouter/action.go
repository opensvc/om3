package actionrouter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clientcontext"
	"github.com/opensvc/om3/v3/core/monitor"
	"github.com/opensvc/om3/v3/core/naming"
)

type (
	// T holds the action options common to all actioner implementations.
	T struct {
		Digest bool

		//
		// ObjectSelector expands into a selection of objects to execute
		// the action on.
		//
		ObjectSelector string

		//
		// NodeSelector expands into a selection of nodes to execute the
		// action on.
		//
		NodeSelector string

		RID            string
		Subset         string
		Tag            string
		Slaves         []string
		IgnoreNotFound bool
		IsAllSlaves    bool
		IsMaster       bool

		//
		// Local routes the action to the CRM instead of remoting it via
		// orchestration or remote execution.
		//
		Local bool

		//
		// DefaultIsLocal makes actions not explicitly Local nor remoted
		// via NodeSelector be treated as local (CRM level).
		//
		DefaultIsLocal bool

		//
		// Flags is the command flags as parsed by cobra. This is the struct
		// passed to the object method on local execution.
		//
		Flags any

		//
		// Target is the node or object state the daemons should orchestrate
		// to reach.
		//
		Target string

		//
		// TargetOptions is the options of the orchestration needed to reach
		// the Target.
		//
		TargetOptions any

		// Wait runs an event watcher to wait for target state or global expect reached
		Wait bool

		// WaitDuration is the maximum duration allowed for the Wait
		WaitDuration time.Duration

		//
		// Watch runs a event-driven monitor on the selected objects after
		// setting a new target. So the operator can see the orchestration
		// unfolding.
		//
		Watch bool

		// Follow streams the logs of the action until it ends: the logs of
		// its session for an action asked of the daemons of nodes, the logs
		// of its orchestration for a target state.
		Follow bool

		//
		// Output controls the output data format.
		// <empty>   => human readable format
		// tab=...   => tubular customizable format
		// yaml      => yaml machine readable format
		// json      => json machine readable format
		// flat      => flattened json (<k>=<v>) machine readable format
		// flat_json => same as flat (backward compat)
		//
		Output string

		// Sort orders the result table, which an action reaching several
		// objects or several nodes answers a row per run of.
		Sort string

		// DefaultOutput defines a default output to use when Output is
		// not specified.
		DefaultOutput string

		//
		// Color activates the colorization of outputs
		// auto => yes if os.Stdout is a tty
		// yes
		// no
		//
		Color string
	}

	// Actioner is the interface implemented by nodeaction.T and objectaction.T
	Actioner interface {
		DoRemote() error
		DoLocal() error
		DoAsync() error
		HasLocal() bool
		Options() T
	}

	// Result is a predictable type of actions return value, for reflect.
	Result struct {
		Nodename      string        `json:"nodename"`
		Path          naming.Path   `json:"path,omitempty"`
		Data          interface{}   `json:"data"`
		Error         error         `json:"-"`
		Panic         interface{}   `json:"-"`
		HumanRenderer func() string `json:"-"`
	}

	// renderer is implemented by data type stored in ActionResults.Data.
	renderer interface {
		Render() string
	}
)

func (t Result) Unstructured() map[string]any {
	return map[string]any{
		"nodename": t.Nodename,
		"path":     t.Path.String(),
		"data":     t.Data,
	}
}

// Do is the switch method between local, remote or async mode.
// If Watch is set, end up starting a monitor on the selected objects.
func Do(t Actioner) error {
	var errs error
	o := t.Options()
	switch {
	case o.NodeSelector != "":
		errs = t.DoRemote()
	case t.HasLocal() && (o.Local || o.DefaultIsLocal || o.RID != "" || o.Subset != "" || o.Tag != ""):
		errs = t.DoLocal()
	case o.Target != "":
		errs = t.DoAsync()
	case !clientcontext.IsRemote() && t.HasLocal():
		errs = t.DoLocal()
	default:
		// post action on context endpoint
		errs = t.DoRemote()
	}
	var took *taken
	if !o.Watch || (errs != nil && !errors.As(errs, &took)) {
		// An action that failed with nobody taking it changes nothing to
		// watch: every node or object refused it, or the selector matched
		// none. Its error is said now, and not once the monitor, which
		// clears the screen and has no end of its own, is interrupted.
		return errs
	}
	if errs != nil {
		_, _ = fmt.Fprintln(os.Stderr, errs)
	}
	return errors.Join(errs, Watch(o))
}

// taken is the error of an action that somebody took, see Taken.
type taken struct {
	error
}

func (t *taken) Unwrap() error {
	return t.error
}

// Taken marks err as the error of an action a node or an object took all the
// same: the others refused it, or it failed as it ran. There is something to
// watch, so Do starts the monitor of a watch after it. An error with no mark
// is one of an action nobody took.
func Taken(err error) error {
	if err == nil {
		return nil
	}
	return &taken{err}
}

// Watch runs the event-driven monitor on the objects selected, until it is
// interrupted: what an action with a watch ends up in, so the operator sees
// what the action changes.
func Watch(o T) error {
	m := monitor.New()
	m.SetColor(o.Color)
	m.SetFormat(o.Output)
	m.SetSelector(o.ObjectSelector)
	cli, err := client.New(client.WithTimeout(0))
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evReader, err := cli.NewGetEvents().SetSelector(o.ObjectSelector).SetLimit(0).WithReplay().GetReader(ctx)
	if err != nil {
		// No stream, as with the daemon down: there is nothing to watch,
		// and no reader to give the monitor, which would read it.
		return err
	}
	defer func() { _ = evReader.Close() }()
	return m.DoWatch(evReader, os.Stdout)
}

func DefaultHumanRenderer(data interface{}) string {
	if data == nil {
		return ""
	}
	switch v := data.(type) {
	case renderer:
		return v.Render()
	case *time.Duration:
		if v == nil {
			// for example, ParseDuration() error on "eval --kw validity"
			return ""
		}
		return v.String() + "\n"
	case fmt.Stringer:
		return v.String()
	case string:
		return v + "\n"
	case []string:
		s := ""
		for _, e := range v {
			s += e + "\n"
		}
		return s
	case []byte:
		return string(v)
	default:
		return fmt.Sprintln(v)
	}
}
