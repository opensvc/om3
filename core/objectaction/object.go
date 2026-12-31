package objectaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/mattn/go-isatty"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/opensvc/om3/v3/core/actioncontext"
	"github.com/opensvc/om3/v3/core/actionlogs"
	"github.com/opensvc/om3/v3/core/actionrouter"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clientcontext"
	"github.com/opensvc/om3/v3/core/env"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/object"
	"github.com/opensvc/om3/v3/core/objectselector"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/core/topology"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/render/tree"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// T has the same attributes as Action, but the interface
	// method implementation differ.
	T struct {
		actionrouter.T
		LocalFunc  func(context.Context, naming.Path) (any, error)
		RemoteFunc func(context.Context, naming.Path, string) (any, error)

		// PeerFunc does through the api what LocalFunc does on the
		// files of this node, for an object selected that has no
		// instance here: the daemon relays to a node holding it.
		PeerFunc func(context.Context, *client.T, naming.Path) (any, error)

		// defaultOutputSet says the command chose its default output, an
		// empty one included: the listing of the execs started is then not
		// the default of an action submitted to nodes.
		defaultOutputSet bool
	}

	asyncResult struct {
		OrchestrationID uuid.UUID `json:"orchestration_id,omitempty"`
		Path            string    `json:"path"`
		Status          string    `json:"status,omitempty"`
	}

	asyncResults []asyncResult
)

// New allocates a new client configuration and returns the reference
// so users are not tempted to use client.Config{} dereferenced, which would
// make loadContext useless.
func New(opts ...funcopt.O) *T {
	t := &T{}
	_ = funcopt.Apply(t, opts...)
	if t.NodeSelector != "" {
		t.setRemoteDefaultOutput()
	}
	return t
}

// remoteDefaultOutput is the default output of an action submitted to
// nodes: the ids of the execs started, for their logs to be followed.
const remoteDefaultOutput = "tab=OBJECT:path,NODE:nodename,SESSION_ID:data.session_id,EXEC_ID:data.exec_id"

// setRemoteDefaultOutput makes the ids of the execs started the default
// output, unless the command chose its own, an empty one included.
func (t *T) setRemoteDefaultOutput() {
	if t.DefaultOutput == "" && !t.defaultOutputSet {
		t.DefaultOutput = remoteDefaultOutput
	}
}

// WithObjectSelector expands into a selection of objects to execute
// the action on.
func WithObjectSelector(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.ObjectSelector = s
		return nil
	})
}

// WithRemoteNodes expands into a selection of nodes to execute the
// action on.
func WithRemoteNodes(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.NodeSelector = s
		return nil
	})
}

// WithRID expands into a selection of resources to execute the action on.
func WithRID(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.RID = s
		return nil
	})
}

// WithTag expands into a selection of resources to execute the action on.
func WithTag(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Tag = s
		return nil
	})
}

// WithSubset expands into a selection of resources to execute the action on.
func WithSubset(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Subset = s
		return nil
	})
}

// WithSlaves expands into a selection of encap nodes to execute the action on.
func WithSlaves(s []string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Slaves = s
		return nil
	})
}

// WithAllSlaves select only encap nodes to execute the action on.
func WithAllSlaves(s bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.IsAllSlaves = s
		return nil
	})
}

// WithIgnoreNotFound allow empty selections.
func WithIgnoreNotFound(s bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.IgnoreNotFound = s
		return nil
	})
}

// WithMaster do to execute the action on encap nodes.
func WithMaster(s bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.IsMaster = s
		return nil
	})
}

// WithLocal routes the action to the CRM instead of remoting it via
// orchestration or remote execution.
func WithLocal(v bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Local = v
		return nil
	})
}

// LocalFirst makes actions not explicitly Local nor remoted
// via NodeSelector be treated as local (CRM level).
func LocalFirst() funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.DefaultIsLocal = true
		return nil
	})
}

// WithAsyncTarget is the node or object state the daemons should orchestrate
// to reach.
func WithAsyncTarget(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Target = s
		return nil
	})
}

// WithAsyncTargetOptions is the options of the target defined by WithAsyncTarget.
func WithAsyncTargetOptions(o any) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.TargetOptions = o
		return nil
	})
}

// WithAsyncTime is the maximum duration to wait for an async action
// It needs WithAsyncWait(true)
func WithAsyncTime(d time.Duration) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.WaitDuration = d
		return nil
	})
}

// WithAsyncWait runs an event-watcher waiting for target state, global expect return to none
func WithAsyncWait(v bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Wait = v
		return nil
	})
}

// WithAsyncWatch runs a event-driven monitor on the selected objects after
// setting a new target. So the operator can see the orchestration
// unfolding.
func WithAsyncWatch(v bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Watch = v
		return nil
	})
}

// WithAsyncFollow streams the logs of the action until it ends, rather than
// answering the ids it was accepted as: the logs of its session for an
// action asked of the daemons of nodes, of its orchestration for a target
// state.
func WithAsyncFollow(v bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Follow = v
		return nil
	})
}

// WithOutput controls the output data format.
// <empty>   => human readable format
// json      => json machine readable format
// flat      => flattened json (<k>=<v>) machine readable format
// flat_json => same as flat (backward compat)
func WithOutput(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Output = s
		return nil
	})
}

// WithSort sets the order of the result table.
//
// An action reaching several objects or several nodes answers a row per run,
// and they arrive in whatever order the nodes answered in.
func WithSort(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Sort = s
		return nil
	})
}

// WithDefaultOutput sets the output the results are rendered in when the
// user asks for none. Empty, a result is rendered as the action run locally
// renders it: the remote function of the action answers what the action did,
// not the ids of the execs it started.
func WithDefaultOutput(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.DefaultOutput = s
		t.defaultOutputSet = true
		return nil
	})
}

// WithColor activates the colorization of outputs
// auto => yes if os.Stdout is a tty
// yes
// no
func WithColor(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Color = s
		return nil
	})
}

// WithLocalFunc sets a function to run if the action is local
func WithLocalFunc(f func(context.Context, naming.Path) (any, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.LocalFunc = f
		return nil
	})
}

// WithPeerFunc sets the function a local action runs, through the api, for
// an object selected that has no instance on this node. Without one, a local
// action selecting only such objects fails, naming them.
func WithPeerFunc(f func(context.Context, *client.T, naming.Path) (any, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.PeerFunc = f
		return nil
	})
}

// WithRemoteFunc sets a function to run if the action is local
func WithRemoteFunc(f func(context.Context, naming.Path, string) (any, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.RemoteFunc = f
		return nil
	})
}

// Options returns the base Action struct
func (t T) Options() actionrouter.T {
	return t.T
}

func rsHumanRender(rs []actionrouter.Result) string {
	var (
		rsTree *tree.Tree
		rsNode *tree.Node
	)
	type treeProvider interface {
		Tree() *tree.Tree
	}
	s := ""
	manyResults := len(rs) > 1
	for i, r := range rs {
		switch {
		case errors.Is(r.Error, object.ErrDisabled):
			if manyResults {
				fmt.Printf("%s: %s\n", r.Path, r.Error)
			} else {
				fmt.Printf("%s\n", r.Error)
			}
			rs[i].Error = nil
			//		case (r.Error != nil) && fmt.Sprint(r.Error) != "":
			//			log.Error().Msgf("%s: %s", r.Path, r.Error)
		case r.Panic != nil:
			switch err := r.Panic.(type) {
			case error:
				log.Fatal().Stack().Msgf("%s: %s", r.Path, err)
			default:
				log.Fatal().Msgf("%s: %s", r.Path, err)
			}
		}
		if i, ok := r.Data.(treeProvider); ok {
			if rsTree == nil {
				rsTree = tree.New()
			}
			branch := i.Tree()
			if !branch.IsZero() {
				rsNode = rsTree.AddNode()
				rsNode.AddColumn().AddText(r.Path.String() + " @ " + r.Nodename).SetColor(rawconfig.Color.Bold)
				rsNode.PlugTree(branch)
			}
			continue
		}
		switch {
		case r.HumanRenderer != nil:
			s += r.HumanRenderer()
		case r.Data != nil:
			switch v := r.Data.(type) {
			case string:
				s += fmt.Sprintln(v)
			case []string:
				for _, e := range v {
					s += fmt.Sprintln(e)
				}
			default:
				log.Error().Msgf("%s: unimplemented default renderer for local action result of type %s", r.Path, reflect.TypeOf(v))
			}
		}
	}
	if rsTree != nil {
		return rsTree.Render()
	}
	return s
}

func (t T) HasLocal() bool {
	return t.LocalFunc != nil
}

func (t T) DoLocal() (bool, error) {
	if t.LocalFunc == nil {
		return false, fmt.Errorf("local mode is not available (use 'om' on a cluster node or 'ox --node ...')")
	}
	log.Debug().
		Str("format", t.Output).
		Str("selector", t.ObjectSelector).
		Msgf("do local object selection action")
	paths, peerPaths, c, err := t.localSelection()
	if err != nil {
		if t.IgnoreNotFound && (errors.Is(err, xerrors.ObjectNotFound) || errors.Is(err, xerrors.InstanceNotFound)) {
			return false, nil
		}
		return false, err
	}

	if t.Digest && isatty.IsTerminal(os.Stdin.Fd()) && (zerolog.GlobalLevel() != zerolog.DebugLevel) {
		fmt.Printf("session_id=%s\n", xsession.SessionID())
	}
	var errs error
	results := make([]actionrouter.Result, 0)
	resultQ := make(chan actionrouter.Result)
	done := 0
	todo := len(paths) + len(peerPaths)
	if todo == 0 {
		return false, nil
	}
	ctx := context.Background()
	ctx = actioncontext.WithRID(ctx, t.RID)
	ctx = actioncontext.WithTag(ctx, t.Tag)
	ctx = actioncontext.WithSubset(ctx, t.Subset)
	ctx = actioncontext.WithSlaves(ctx, t.Slaves)
	ctx = actioncontext.WithAllSlaves(ctx, t.IsAllSlaves)
	ctx = actioncontext.WithMaster(ctx, t.IsMaster)

	for _, path := range paths {
		t.instanceDo(ctx, resultQ, hostname.Hostname(), path, func(ctx context.Context, n string, p naming.Path) (any, error) {
			v, err := t.LocalFunc(ctx, p)
			if err != nil {
				return v, fmt.Errorf("%s: %w", p, err)
			}
			return v, nil
		})
	}
	for _, path := range peerPaths {
		// No node is named: the daemon chooses the node it relays to.
		t.instanceDo(ctx, resultQ, "", path, func(ctx context.Context, n string, p naming.Path) (any, error) {
			return t.PeerFunc(ctx, c, p)
		})
	}
	for {
		result := <-resultQ
		results = append(results, result)
		if result.Error != nil {
			errs = errors.Join(errs, result.Error)
		}
		done++
		if done >= todo {
			break
		}
	}
	errs = errors.Join(errs, output.Renderer{
		DefaultOutput: t.DefaultOutput,
		Output:        t.Output,
		Sort:          t.Sort,
		Color:         t.Color,
		Data:          results,
		HumanRenderer: func() string { return rsHumanRender(results) },
		Colorize:      rawconfig.Colorize,
	}.Print())
	// The action ran, whatever came of it.
	return true, errs
}

// ErrNoLocalInstance is the error of a local action on objects the cluster
// knows, none of which has an instance on this node. It is an
// xerrors.InstanceNotFound, where an object no node knows is an
// xerrors.ObjectNotFound.
type ErrNoLocalInstance struct {
	Paths naming.Paths
}

func (t ErrNoLocalInstance) Error() string {
	return fmt.Sprintf("%s: no instance on this node", t.Paths)
}

func (t ErrNoLocalInstance) Unwrap() error {
	return xerrors.InstanceNotFound
}

// localSelection returns the objects a local action is for: the ones of the
// selection with an instance on this node, which the action does on their
// files, and, for an action that has a PeerFunc, the ones the daemon knows
// with no instance here, with the client to reach them.
//
// The daemon is asked only when its answer matters: for an action with a
// PeerFunc, unless the selection is the path of an object of this node, and
// to say of a selection matching nothing here whether the cluster knows the
// objects. A daemon that is down leaves the selection to the files of this
// node, so a local action still works with the daemon down, and so does an
// action the daemon runs, which does not ask it.
//
// A daemon that is up and fails to answer has not said which objects the
// other nodes hold. An action with a PeerFunc then fails, where it would do
// on the objects of this node alone and report a success. An action with
// none is for the objects of this node anyway: finding none, it says so,
// and that the daemon did not tell the rest.
func (t T) localSelection() (naming.Paths, naming.Paths, *client.T, error) {
	local, err := objectselector.New(t.ObjectSelector, objectselector.WithLocal(true)).MustExpand()
	switch {
	case errors.Is(err, xerrors.ObjectNotFound):
		local = nil
	case err != nil:
		return nil, nil, nil, err
	}
	local = local.Existing()
	if len(local) > 0 && (t.PeerFunc == nil || t.isThePathOf(local)) {
		return local, nil, nil, nil
	}
	var (
		c      *client.T
		peers  naming.Paths
		askErr error
	)
	if !env.HasDaemonOrigin() {
		cli, known, err := t.clusterSelection()
		switch {
		case err == nil:
			c = cli
			for _, p := range known {
				if !p.Exists() {
					peers = append(peers, p)
				}
			}
		case !client.IsDaemonDown(err):
			askErr = err
		}
	}
	switch {
	case askErr != nil && t.PeerFunc != nil:
		return nil, nil, nil, fmt.Errorf("%s: the daemon did not say the objects the other nodes hold: %w", t.ObjectSelector, askErr)
	case len(local) == 0 && len(peers) == 0 && askErr != nil:
		return nil, nil, nil, fmt.Errorf("%s: %w on this node, and the daemon did not say if another node holds it: %v", t.ObjectSelector, xerrors.ObjectNotFound, askErr)
	case len(local) == 0 && len(peers) == 0:
		return nil, nil, nil, fmt.Errorf("%s: %w", t.ObjectSelector, xerrors.ObjectNotFound)
	case t.PeerFunc == nil:
		return nil, nil, nil, ErrNoLocalInstance{Paths: peers}
	}
	return local, peers, c, nil
}

// isThePathOf says the selection is the path of the one object of paths:
// no other node holds an object it selects that this node does not.
func (t T) isThePathOf(paths naming.Paths) bool {
	if len(paths) != 1 {
		return false
	}
	p, err := naming.ParsePath(t.ObjectSelector)
	return err == nil && p == paths[0]
}

// clusterSelection returns the objects of the selection the daemon knows,
// and the client that asked.
func (t T) clusterSelection() (*client.T, naming.Paths, error) {
	c, err := client.New()
	if err != nil {
		return nil, nil, err
	}
	paths, err := objectselector.New(t.ObjectSelector, objectselector.WithClient(c)).DaemonExpand()
	if err != nil {
		return nil, nil, err
	}
	return c, paths, nil
}

// doPostObjectAction makes the appropriate API call based on target and handles the response.
// This factorizes the per-target switch and error handling.
func doPostObjectAction(ctx context.Context, c *client.T, target instance.MonitorGlobalExpect, p naming.Path, targetOptions any) ([]byte, error) {
	switch target {
	case instance.MonitorGlobalExpectAborted:
		resp, err := c.PostObjectActionAbortWithResponse(ctx, p.Namespace, p.Kind, p.Name)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectDeleted:
		params := api.PostObjectActionDeleteParams{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsDeleted); ok && options.Force {
			params.Force = &options.Force
		}
		resp, err := c.PostObjectActionDeleteWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectFrozen:
		resp, err := c.PostObjectActionFreezeWithResponse(ctx, p.Namespace, p.Kind, p.Name)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectProvisioned:
		params := api.PostObjectActionProvisionParams{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsProvisioned); ok && options.Adopt {
			params.Adopt = &options.Adopt
		}
		resp, err := c.PostObjectActionProvisionWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectPurged:
		params := api.PostObjectActionPurgeParams{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsPurged); ok && options.Force {
			params.Force = &options.Force
		}
		resp, err := c.PostObjectActionPurgeWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectCapped:
		// The caps are the daemon's to write, and the configuration it wrote
		// is the one it queues the orchestration for.
		params := api.PostObjectActionCapParams{}
		if options, ok := targetOptions.(api.PostObjectActionCapParams); ok {
			params = options
		}
		resp, err := c.PostObjectActionCapWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectResized:
		// The size is the daemon's to write, and the configuration it wrote
		// is the one it queues the orchestration for, so nothing here names
		// a configuration for the orchestration to wait on.
		params := api.PostObjectActionResizeParams{}
		body := api.PostObjectActionResize{}
		if options, ok := targetOptions.(api.PostObjectActionResize); ok {
			body = options
		}
		resp, err := c.PostObjectActionResizeWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params, body)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectRestarted:
		params := api.PostObjectActionRestart{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsRestarted); !ok {
			return nil, fmt.Errorf("unexpected orchestration options: %#v", targetOptions)
		} else {
			params.Force = &options.Force
		}
		resp, err := c.PostObjectActionRestartWithResponse(ctx, p.Namespace, p.Kind, p.Name, params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectStarted:
		resp, err := c.PostObjectActionStartWithResponse(ctx, p.Namespace, p.Kind, p.Name)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectStopped:
		params := api.PostObjectActionStopParams{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsStopped); ok && options.InterruptSyncs {
			params.InterruptSyncs = &options.InterruptSyncs
		}
		resp, err := c.PostObjectActionStopWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectUnfrozen:
		resp, err := c.PostObjectActionUnfreezeWithResponse(ctx, p.Namespace, p.Kind, p.Name)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectUnprovisioned:
		params := api.PostObjectActionUnprovisionParams{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsUnprovisioned); ok && options.Force {
			params.Force = &options.Force
		}
		resp, err := c.PostObjectActionUnprovisionWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectPlaced:
		resp, err := c.PostObjectActionGivebackWithResponse(ctx, p.Namespace, p.Kind, p.Name)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	case instance.MonitorGlobalExpectPlacedAt:
		params := api.PostObjectActionSwitch{}
		if options, ok := targetOptions.(instance.MonitorGlobalExpectOptionsPlacedAt); !ok {
			return nil, fmt.Errorf("unexpected orchestration options: %#v", targetOptions)
		} else {
			params.Destination = options.Destination
			params.Live = options.Live
			if options.InterruptSyncs {
				params.InterruptSyncs = &options.InterruptSyncs
			}
		}
		resp, err := c.PostObjectActionSwitchWithResponse(ctx, p.Namespace, p.Kind, p.Name, params)
		if err != nil {
			return nil, err
		}
		return handleStatusCode(resp.StatusCode(), resp.Body, resp.JSON400, resp.JSON401, resp.JSON403, resp.JSON404, resp.JSON408, resp.JSON409, resp.JSON500)
	default:
		return nil, fmt.Errorf("unexpected global expect: %s", target)
	}
}

// DoAsync uses the agent API to submit a target state to reach via an
// orchestration.
func (t T) DoAsync() (bool, error) {
	target, ok := instance.MonitorGlobalExpectValues[t.Target]
	if !ok {
		return false, fmt.Errorf("unexpected action: %s", t.Target)
	}
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return false, err
	}
	sel := objectselector.New(
		t.ObjectSelector,
		objectselector.WithClient(c),
	)
	paths, err := sel.MustExpand()
	if err != nil {
		if t.IgnoreNotFound && errors.Is(err, xerrors.ObjectNotFound) {
			return false, nil
		}
		return false, err
	}
	var (
		ctx          context.Context
		cancel       context.CancelFunc
		errs         error
		postErrCount int
		waitC        chan error
		toWait       int
	)
	if t.WaitDuration > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), t.WaitDuration)
		defer cancel()
	} else {
		ctx, cancel = context.WithCancel(context.Background())
		defer cancel()
	}
	rs := make(asyncResults, 0)
	// A follow streams the logs of the orchestrations until they end, so
	// it waits for their end.
	wait := t.Wait || t.Follow
	if wait {
		waitC = make(chan error, len(paths))
	}

	for _, p := range paths {
		var (
			err error
			b   []byte
			// Buffered, because the waiter gives up when the wait deadline
			// expires: an unbuffered send of the id, from a submission that
			// took the whole of that deadline, would then block for ever and
			// the command would never return.
			idC = make(chan api.OrchestrationQueued, 1)
		)
		if wait {
			t.waitExpectation(ctx, c, idC, target, p, waitC, t.TargetOptions)
		}

		b, err = doPostObjectAction(ctx, c, target, p, t.TargetOptions)
		var r asyncResult
		if err != nil {
			postErrCount++
			r = asyncResult{
				Path:   p.String(),
				Status: err.Error(),
			}
			// A refusal is recorded under an id, which "daemon
			// orchestration list" and "wait" answer about.
			var refused errRefused
			if errors.As(err, &refused) {
				r.OrchestrationID = refused.id
			}
			if wait {
				idC <- api.OrchestrationQueued{}
			}
		} else {
			toWait++
			var orchestrationQueued api.OrchestrationQueued
			if err := json.Unmarshal(b, &orchestrationQueued); err == nil {
				r = asyncResult{
					OrchestrationID: orchestrationQueued.OrchestrationID,
					Path:            p.String(),
					Status:          orchestrationQueued.Status(),
				}
				if wait {
					idC <- orchestrationQueued
				}
			} else {
				r = asyncResult{
					Path:   p.String(),
					Status: err.Error(),
				}
				if wait {
					idC <- api.OrchestrationQueued{}
				}
			}
		}
		rs = append(rs, r)
	}
	if t.Follow {
		// The logs of the orchestrations accepted, rather than their ids,
		// and the refusals, which have no logs.
		ids := make([]uuid.UUID, 0, len(rs))
		for _, r := range rs {
			if r.OrchestrationID != uuid.Nil && (r.Status == api.OrchestrationStatusAccepted || r.Status == api.OrchestrationStatusQueued) {
				ids = append(ids, r.OrchestrationID)
			} else {
				errs = errors.Join(errs, fmt.Errorf("%s: %s", r.Path, r.Status))
			}
		}
		if len(ids) > 0 {
			orchestrationLogs, err := actionlogs.StartOrchestrationLogs(ctx, c, ids, t.Output)
			if err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
			}
			defer orchestrationLogs.Stop()
		}
	} else {
		errs = errors.Join(errs, output.Renderer{
			DefaultOutput: "tab=OBJECT:path,ORCHESTRATION_ID:orchestration_id,STATUS:status",
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          rs,
			Colorize:      rawconfig.Colorize,
		}.Print())
	}
	if wait && toWait > 0 {
		for i := 0; i < toWait; i++ {
			select {
			case <-ctx.Done():
				return true, errors.Join(errs, ctx.Err())
			case err := <-waitC:
				if err != nil {
					errs = errors.Join(errs, err)
				}
			}
		}
	}
	if postErrCount > 0 {
		errs = errors.Join(errs, fmt.Errorf("actions rejected: %d", postErrCount))
	}
	return toWait > 0, errs
}

// selectedNodes returns the cluster nodes a node selector names, and an
// error when it names none, as a node the cluster does not know.
func selectedNodes(selector string, opts ...funcopt.O) (map[string]any, error) {
	l, err := nodeselector.New(selector, opts...).Expand()
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fmt.Errorf("no node matching %s", selector)
	}
	nodenames := make(map[string]any)
	for _, s := range l {
		nodenames[s] = nil
	}
	return nodenames, nil
}

// selectInstances returns the instances of an object an action is asked to,
// among the nodes selected.
//
// A node of the object whose instance this daemon has not heard of yet, as
// right after the object is created on another node, is asked all the same:
// its daemon has the configuration, and skipping it did nothing and said
// nothing.
//
// A namespace configuration is on every node of the cluster, and a daemon of a
// former release, as during an upgrade, lists no instance of it nor a scope:
// every node selected is asked, where
// an action as "instance pg update --node <peer>" did nothing, said "no
// instance", and exited 0, the cap of the namespace taken as applied there.
func selectInstances(p naming.Path, core api.ObjectCore, nodenames map[string]any) api.InstanceMap {
	selected := make(api.InstanceMap)
	for n, i := range core.Instances {
		if _, ok := nodenames[n]; ok {
			selected[n] = i
		}
	}
	scope := core.Scope
	if p.Kind == naming.KindNscfg {
		scope = make([]string, 0, len(nodenames))
		for n := range nodenames {
			scope = append(scope, n)
		}
	}
	for _, n := range scope {
		if _, ok := nodenames[n]; !ok {
			continue
		}
		if _, ok := selected[n]; !ok {
			selected[n] = api.Instance{}
		}
	}
	return selected
}

// DoRemote posts the action to the agent API of the selected nodes. A node
// answers once the action is started there, with the session it runs in:
// the action is done when the command returns only with --wait, which waits
// for the end of these sessions.
func (t T) DoRemote() (bool, error) {
	if t.RemoteFunc == nil {
		return false, fmt.Errorf("no remote function defined")
	}
	if t.NodeSelector == "" {
		// With no context, the daemon reached is the one of the node
		// this runs on, through the root or the user socket: the node
		// the action is for unless told otherwise. A context names a
		// cluster, with no node of its own.
		if clientcontext.IsSet() {
			return false, fmt.Errorf("remote execution requires a node selector expression")
		}
		t.NodeSelector = hostname.Hostname()
		// The action is submitted to that node as to one named: its
		// results are the ids of the execs started, rendered so, and
		// not as the structs they are, as ox <path> stop rendered
		// them with no --node.
		t.setRemoteDefaultOutput()
	}

	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return false, err
	}
	params := api.GetObjectsParams{Path: &t.ObjectSelector}
	resp, err := c.GetObjectsWithResponse(context.Background(), &params)
	if err != nil {
		return false, fmt.Errorf("api: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return false, fmt.Errorf("unexpected GET /objects status: %s", resp.Status())
	}

	nodenames, err := selectedNodes(t.NodeSelector, nodeselector.WithClient(c))
	if err != nil {
		return false, err
	}

	results := make([]actionrouter.Result, 0)
	resultQ := make(chan actionrouter.Result)
	done := 0
	todo := 0
	requesterSessionID := xsession.SessionID().UUID()

	var (
		cancel context.CancelFunc
		errs   error
		waitC  chan error
		count  int

		// wait is the end of the execs waited for, which --follow needs
		// to know when to stop streaming their logs.
		wait = t.Wait || t.Follow

		// followNodes are the nodes the action runs on, whose log streams
		// --follow opens.
		followNodes = make(map[string]any)

		// waitErrs are the instances whose event stream did not open, by
		// node then path: the end of their exec is not watched.
		waitErrs = make(map[string]map[naming.Path]error)
	)

	ctx := context.Background()

	if t.WaitDuration > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), t.WaitDuration)
		defer cancel()
	} else {
		ctx, cancel = context.WithCancel(context.Background())
		defer cancel()
	}

	for i, item := range resp.JSON200.Items {
		core, err := item.Data.AsObjectCore()
		if err != nil {
			return false, err
		}
		p, err := naming.ParsePath(item.Meta.Object)
		if err != nil {
			return false, err
		}
		selectedInstances := selectInstances(p, core, nodenames)
		for n := range selectedInstances {
			followNodes[n] = nil
		}
		if t.Target == "started" {
			actor, err := item.Data.AsObjectActor()
			if err != nil {
				return false, err
			}
			if string(actor.Topology) == topology.Failover.String() && len(selectedInstances) > 1 {
				return false, fmt.Errorf("%s: cowardly refusing to start multiple instances: topology is failover", item.Meta.Object)
			}
		}
		core.Instances = selectedInstances
		resp.JSON200.Items[i].Data.FromObjectCore(core)
		count += len(selectedInstances)
	}

	if wait {
		waitC = make(chan error, count)
	}

	var sessionLogs *actionlogs.ActionLogs
	if t.Follow && len(followNodes) > 0 {
		// Opened before the action is asked, so the stream has its first
		// entries.
		l := make([]string, 0, len(followNodes))
		for n := range followNodes {
			l = append(l, n)
		}
		slices.Sort(l)
		if sessionLogs, err = actionlogs.StartSessionLogs(ctx, c, l, requesterSessionID, t.Output); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}

	for _, item := range resp.JSON200.Items {
		core, err := item.Data.AsObjectCore()
		if err != nil {
			return false, err
		}
		for n := range core.Instances {
			p, err := naming.ParsePath(item.Meta.Object)
			if err != nil {
				return false, err
			}
			if wait {
				if err := t.waitRequesterSessionEnd(ctx, c, requesterSessionID, n, p, waitC); err != nil {
					if waitErrs[n] == nil {
						waitErrs[n] = make(map[naming.Path]error)
					}
					waitErrs[n][p] = err
				}
			}
			t.instanceDo(ctx, resultQ, n, p, func(ctx context.Context, n string, p naming.Path) (any, error) {
				return t.RemoteFunc(ctx, p, n)
			})
			todo++
		}
	}
	if todo == 0 {
		sessionLogs.Stop()
		fmt.Fprintf(os.Stderr, "no instance of %s on %s\n", t.ObjectSelector, t.NodeSelector)
		return false, nil
	}
	for {
		result := <-resultQ
		switch {
		case result.Panic != nil:
			fmt.Fprintln(os.Stderr, result.Panic)
			errs = errors.New("remote action error")
		case result.Error != nil:
			fmt.Fprintln(os.Stderr, result.Error)
			errs = errors.New("remote action error")
		}
		results = append(results, result)
		done++
		if done >= todo {
			break
		}
	}
	if !t.Follow {
		// The ids of the execs started, for their logs to be followed. A
		// follow streams those logs instead, and an error is said above.
		errs = errors.Join(errs, output.Renderer{
			DefaultOutput: t.DefaultOutput,
			Output:        t.Output,
			Sort:          t.Sort,
			Color:         t.Color,
			Data:          results,
			HumanRenderer: func() string { return rsHumanRender(results) },
			Colorize:      rawconfig.Colorize,
		}.Print())
	}
	defer sessionLogs.Stop()
	// An action the daemon refused started no exec, whose end would never
	// come. Nor would the end of an exec started on a node whose event
	// stream did not open: nothing reads it, and the command says it can
	// not wait for that instance, in place of waiting for ever.
	started := todo
	refused := 0
	for _, result := range results {
		waitErr, unwatched := waitErrs[result.Nodename][result.Path]
		switch {
		case result.Error != nil || result.Panic != nil:
			started--
			refused++
		case unwatched:
			started--
			errs = errors.Join(errs, waitErr)
		}
	}
	if wait && started > 0 {
		for i := 0; i < started; i++ {
			select {
			case <-ctx.Done():
				return true, errors.Join(errs, ctx.Err())
			case err := <-waitC:
				if err != nil {
					errs = errors.Join(errs, err)
				}
			}
		}
	}
	return refused < todo, errs
}

func (t T) Do() error {
	return actionrouter.Do(t)
}

// handleStatusCode returns an error based on the HTTP status code and the corresponding
// JSON error field. This factorizes the common status code handling pattern.
// errRefused is an action refused by the instance monitor, with the id the
// refusal is recorded under.
type errRefused struct {
	id     uuid.UUID
	detail string
}

func (t errRefused) Error() string {
	return "error: " + t.detail
}

// problemText returns what an error answer says: its detail, else its
// title, else the text of its status code, never nothing, as a daemon
// answering a problem with no detail, which left the error empty.
func problemText(code int, title, detail string) string {
	switch {
	case detail != "":
		return detail
	case title != "":
		return title
	}
	return http.StatusText(code)
}

func handleStatusCode(status int, body []byte, json400, json401, json403, json404, json408, json409, json500 any) ([]byte, error) {
	handleProblem := func(code int, i any) error {
		if i == nil {
			return fmt.Errorf("error: %s", http.StatusText(code))
		}
		if prob, ok := i.(*api.Problem); ok {
			return fmt.Errorf("error: %s", problemText(code, prob.Title, prob.Detail))
		}
		if refused, ok := i.(*api.OrchestrationRefused); ok && refused != nil {
			detail := problemText(code, refused.Title, refused.Detail)
			if refused.OrchestrationID != nil {
				return errRefused{id: *refused.OrchestrationID, detail: detail}
			}
			return fmt.Errorf("error: %s", detail)
		}
		return fmt.Errorf("error: unexpected problem format: %#v", i)
	}

	switch status {
	case http.StatusOK:
		return body, nil
	case 400:
		return nil, handleProblem(400, json400)
	case 401:
		return nil, handleProblem(401, json401)
	case 403:
		return nil, handleProblem(403, json403)
	case 404:
		return nil, handleProblem(404, json404)
	case 408:
		return nil, handleProblem(408, json408)
	case 409:
		return nil, handleProblem(409, json409)
	case 500:
		return nil, handleProblem(500, json500)
	default:
		return nil, fmt.Errorf("unexpected status code: %d", status)
	}
}

// instanceDo executes the action in a goroutine
func (t T) instanceDo(ctx context.Context, resultQ chan actionrouter.Result, nodename string, path naming.Path, fn func(context.Context, string, naming.Path) (any, error)) {
	// push a progress view to the context, so objects can use it to
	// display what they are doing.

	go func(n string, p naming.Path) {
		result := actionrouter.Result{
			Path:     p,
			Nodename: n,
		}
		/*
			defer func() {
				if r := recover(); r != nil {
					result.Panic = r
					fmt.Println(string(debug.Stack()))
					resultQ <- result
				}
			}()
		*/
		data, err := fn(ctx, n, p)
		result.Data = data
		result.Error = err
		result.HumanRenderer = func() string { return actionrouter.DefaultHumanRenderer(data) }
		resultQ <- result
	}(nodename, path)
}

// waitExpectation waits for the orchestration the action was answered with,
// and says how it went.
//
// It asks the daemon for the orchestration rather than watching the event
// stream for the event ending it. The orchestration outlives the request in
// the daemon, which answers the moment it ends and goes on answering
// afterwards, so a client that asks late, or that lost its connection and
// asks again, is still told how its request went. An end event missed is
// missed for good, which is what made this fail on a slow client.
//
// The node asked is the one that accepted the orchestration, whose verdict
// it is, then the node the client talks to, which says it over from its own
// data a heartbeat later: see actionrouter.WaitOrchestration.
//
// The verdict is the orchestration's own. The states the object reached are
// not read back and judged here any more: the daemon knows what its instances
// ended on, and the assertions this used to make were a second description of
// the same thing, which went stale twice when the first one changed.
func (t T) waitExpectation(ctx context.Context, c *client.T, idC <-chan api.OrchestrationQueued, globalExpect instance.MonitorGlobalExpect, p naming.Path, errC chan<- error, targetOptions any) {
	go func() {
		var err error
		defer func() {
			if err != nil {
				err = fmt.Errorf("wait expectation %s failed on object %s: %w", globalExpect, p, err)
			}
			select {
			case <-ctx.Done():
			case errC <- err:
			}
		}()

		var queued api.OrchestrationQueued
		select {
		case <-ctx.Done():
			return
		case queued = <-idC:
		}
		if queued.OrchestrationID == uuid.Nil {
			// The action was refused, and the refusal is the answer. There
			// is no orchestration to wait for.
			return
		}

		var acceptedBy string
		if queued.Node != nil {
			acceptedBy = *queued.Node
		}
		err = actionrouter.WaitOrchestration(ctx, c, queued.OrchestrationID, acceptedBy)
	}()
}

// waitRequesterSessionEnd watches the events of the node n for the end of the
// exec of the session on the object p, and sends how it ended to errC. Its
// error is the event stream that did not open: nothing is then sent to errC,
// and the caller must not wait for that instance.
func (t T) waitRequesterSessionEnd(ctx context.Context, c *client.T, requesterSessionID uuid.UUID, n string, p naming.Path, errC chan<- error) error {
	var (
		filters []string
		msg     pubsub.Messager

		err      error
		evReader event.ReadCloser
	)
	filters = []string{
		fmt.Sprintf("ObjectStatusDeleted,path=%s", p),
		fmt.Sprintf("ExecFailed,path=%s,.session_id=\"%s\"", p, requesterSessionID),
		fmt.Sprintf("ExecSuccess,path=%s,.session_id=\"%s\"", p, requesterSessionID),
	}
	getEvents := c.NewGetEvents().SetFilters(filters).SetNodename(n)
	if t.WaitDuration > 0 {
		getEvents = getEvents.SetDuration(t.WaitDuration)
	}
	evReader, err = getEvents.GetReader(ctx)
	if err != nil {
		return fmt.Errorf("can not wait for the end of the action on object %s on node %s: %w", p, n, err)
	}

	go func() {
		defer func() {
			_ = evReader.Close()
			if err != nil {
				err = fmt.Errorf("wait requester session end failed on object %s: %w", p, err)
			}
			select {
			case <-ctx.Done():
			case errC <- err:
			}
		}()

		for {
			ev, readError := evReader.Read()
			if readError != nil {
				if errors.Is(readError, io.EOF) {
					err = fmt.Errorf("no more events, wait %v failed: %w", p, err)
				} else {
					err = readError
				}
				return
			}
			msg, err = msgbus.EventToMessage(*ev)
			if err != nil {
				return
			}
			switch m := msg.(type) {
			case *msgbus.ExecSuccess:
				return
			case *msgbus.ExecFailed:
				err = errors.New(m.ErrS)
				return
			case *msgbus.ObjectStatusDeleted:
				log.Debug().Msgf("%s: stop waiting requester session id end (deleted)", p)
				return
			}
		}
	}()
	return nil
}

func (t asyncResult) Unstructured() map[string]any {
	return map[string]any{
		"orchestration_id": t.OrchestrationID.String(),
		"path":             t.Path,
		"status":           t.Status,
	}
}
