package nodeaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"github.com/opensvc/om3/v3/core/actionlogs"
	"github.com/opensvc/om3/v3/core/actionrouter"
	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clientcontext"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/nodeselector"
	"github.com/opensvc/om3/v3/core/output"
	"github.com/opensvc/om3/v3/core/rawconfig"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/funcopt"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/pubsub"
	"github.com/opensvc/om3/v3/util/xsession"
)

type (
	// T has is an actionrouter.T with a node func
	T struct {
		actionrouter.T
		// AsyncFunc submits the action and answers the orchestration it was
		// accepted as, which is what a wait waits for, and the node that
		// accepted it, which a wait asks.
		AsyncFunc func(context.Context) (api.OrchestrationQueued, error)

		// AsyncNodeFunc submits the action to one of the nodes selected,
		// each orchestrating it on its own, as a drain, and answers the
		// orchestration that node accepted it as. Its error is what is
		// wrong, with no node name: the node is said next to it.
		AsyncNodeFunc func(context.Context, *client.T, string) (api.OrchestrationQueued, error)

		LocalFunc  func() (any, error)
		RemoteFunc func(context.Context, string) (any, error)

		// WaitFunc waits for the orchestration to end, in place of asking
		// the node that accepted it until it says so: an upgrade of the
		// packages restarts that node's daemon.
		WaitFunc func(context.Context, *client.T, uuid.UUID, string) error

		// defaultOutputSet says the command chose its default output, an
		// empty one included: the listing of the execs started is then not
		// the default of an action submitted to nodes.
		defaultOutputSet bool

		// nodesRequired makes a node selector matching no node an error,
		// where the action is done on no node and says nothing.
		nodesRequired bool
	}

	// asyncResult is the answer to an orchestration request, in the shape an
	// object orchestration request answers with.
	asyncResult struct {
		OrchestrationID uuid.UUID `json:"orchestration_id,omitempty"`
		Status          string    `json:"status,omitempty"`
	}

	asyncResults []asyncResult
)

func (t asyncResult) Unstructured() map[string]any {
	return map[string]any{
		"orchestration_id": t.OrchestrationID.String(),
		"status":           t.Status,
	}
}

func New(opts ...funcopt.O) *T {
	t := &T{}
	_ = funcopt.Apply(t, opts...)
	if t.NodeSelector != "" && t.DefaultOutput == "" && !t.defaultOutputSet {
		t.DefaultOutput = "tab=NODE:nodename,SESSION_ID:data.session_id,EXEC_ID:data.exec_id"
	}
	return t
}

// WithDefaultOutput sets the output the results are rendered in when the
// user asks for none. Empty, a result is rendered as the action run on this
// node renders it, under the name of its node when there are several: the
// remote function of the action answers what the action did, not the ids of
// the execs it started.
func WithDefaultOutput(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.DefaultOutput = s
		t.defaultOutputSet = true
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

// WithObjectSelector expands into the selection of objects a watch runs the
// monitor on, after the action. The action itself is done on nodes.
func WithObjectSelector(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.ObjectSelector = s
		return nil
	})
}

// WithAsyncFunc sets a function to run if the action is async
func WithAsyncFunc(f func(context.Context) (api.OrchestrationQueued, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.AsyncFunc = f
		return nil
	})
}

// WithAsyncNodeFunc sets the function submitting, to each of the nodes
// selected, an action the node orchestrates on its own. The results render
// as a row per node: the orchestration id and whether it was accepted.
func WithAsyncNodeFunc(f func(context.Context, *client.T, string) (api.OrchestrationQueued, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.AsyncNodeFunc = f
		return nil
	})
}

// WithNodesRequired makes a node selector matching no node an error: an
// action on a node the cluster does not know, as a name mistyped, is not
// done, and says so.
func WithNodesRequired() funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.nodesRequired = true
		return nil
	})
}

// WithRemoteFunc sets a function to run if the action is remote
func WithRemoteFunc(f func(context.Context, string) (any, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.RemoteFunc = f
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

// WithAsyncWaitFunc sets how the end of the orchestration is waited for, in
// place of asking the node that accepted it until it says so.
func WithAsyncWaitFunc(f func(context.Context, *client.T, uuid.UUID, string) error) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.WaitFunc = f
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

// WithAsyncTime is the maximum duration to wait for an async action
// It needs WithAsyncWait(true)
func WithAsyncTime(d time.Duration) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.WaitDuration = d
		return nil
	})
}

// WithAsyncWait runs an event-watcher waiting for target state, global expect reached
func WithAsyncWait(v bool) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Wait = v
		return nil
	})
}

// WithAsyncWatch runs an event-driven monitor on the selected objects after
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

// WithFormat controls the output data format.
// <empty>   => human readable format
// json      => json machine readable format
// flat      => flattened json (<k>=<v>) machine readable format
// flat_json => same as flat (backward compat)
func WithFormat(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Output = s
		return nil
	})
}

// WithSort sets the order of the result table.
//
// An action reaching several nodes answers a row per run, and they arrive in
// whatever order the nodes answered in.
func WithSort(s string) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.Sort = s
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
func WithLocalFunc(f func() (any, error)) funcopt.O {
	return funcopt.F(func(i any) error {
		t := i.(*T)
		t.LocalFunc = f
		return nil
	})
}

// Options returns the base Action struct
func (t T) Options() actionrouter.T {
	return t.T
}

func human(r actionrouter.Result) string {
	if r.Error != nil {
		fmt.Fprintf(os.Stderr, "%s", r.Error)
	}
	if r.Panic != nil {
		fmt.Fprintf(os.Stderr, "%s", r.Panic)
	}
	s := ""
	if r.HumanRenderer != nil {
		s += r.HumanRenderer()
	} else if r.Data != nil {
		if b, err := yaml.Marshal(r.Data); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "%s", err)
		} else {
			_, _ = os.Stdout.Write(b)
		}
	}
	return s
}

func (t T) HasLocal() bool {
	return t.LocalFunc != nil
}

func (t T) DoLocal() (bool, error) {
	results := make([]actionrouter.Result, 0)
	resultQ := make(chan actionrouter.Result)
	ctx := context.Background()
	if t.LocalFunc == nil {
		return false, fmt.Errorf("local node action is not implemented")
	}
	t.nodeDo(ctx, resultQ, hostname.Hostname(), func(_ context.Context, nodename string) (any, error) { return t.LocalFunc() })
	result := <-resultQ
	results = append(results, result)
	if result.Error != nil {
		return true, result.Error
	}
	return true, output.Renderer{
		Output:        t.Output,
		Sort:          t.Sort,
		Color:         t.Color,
		Data:          []actionrouter.Result{result},
		Colorize:      rawconfig.Colorize,
		HumanRenderer: func() string { return human(result) },
	}.Print()
}

// DoAsync uses the agent API to submit a target state to reach via an
// orchestration.
func (t T) DoAsync() (bool, error) {
	var (
		ctx    context.Context
		cancel context.CancelFunc
		b      []byte

		// orchestrationID is what the daemon accepted the action as, and
		// what a wait waits for, on the node that accepted it.
		orchestrationID uuid.UUID
		acceptedBy      string

		// taken says the daemon accepted the action.
		taken bool

		orchestrationQueued api.OrchestrationQueued
	)
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return false, err
	}
	if t.WaitDuration > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), t.WaitDuration)
		defer cancel()
	} else {
		ctx, cancel = context.WithCancel(context.Background())
		defer cancel()
	}
	if t.AsyncFunc != nil {
		if queued, e := t.AsyncFunc(ctx); e != nil {
			return false, e
		} else {
			taken = true
			orchestrationID = queued.OrchestrationID
			if queued.Node != nil {
				acceptedBy = *queued.Node
			}
		}
	} else {
		switch t.Target {
		case node.MonitorGlobalExpectAborted.String():
			if resp, e := c.PostClusterActionAbortWithResponse(ctx); e != nil {
				err = e
			} else {
				switch resp.StatusCode() {
				case http.StatusOK:
					b = resp.Body
				case 400:
					err = fmt.Errorf("%s", resp.JSON400)
				case 401:
					err = fmt.Errorf("%s", resp.JSON401)
				case 403:
					err = fmt.Errorf("%s", resp.JSON403)
				case 408:
					err = fmt.Errorf("%s", resp.JSON408)
				case 409:
					err = fmt.Errorf("%s", resp.JSON409)
				case 500:
					err = fmt.Errorf("%s", resp.JSON500)
				default:
					err = fmt.Errorf("unexpected response status code %d", resp.StatusCode())
				}
			}
		case node.MonitorGlobalExpectFrozen.String():
			if resp, e := c.PostClusterActionFreezeWithResponse(ctx); e != nil {
				err = e
			} else {
				switch resp.StatusCode() {
				case http.StatusOK:
					b = resp.Body
				case 400:
					err = fmt.Errorf("%s", resp.JSON400)
				case 401:
					err = fmt.Errorf("%s", resp.JSON401)
				case 403:
					err = fmt.Errorf("%s", resp.JSON403)
				case 408:
					err = fmt.Errorf("%s", resp.JSON408)
				case 409:
					err = fmt.Errorf("%s", resp.JSON409)
				case 500:
					err = fmt.Errorf("%s", resp.JSON500)
				default:
					err = fmt.Errorf("unexpected response status code %d", resp.StatusCode())
				}
			}
		case node.MonitorGlobalExpectUnfrozen.String():
			if resp, e := c.PostClusterActionUnfreezeWithResponse(ctx); e != nil {
				err = e
			} else {
				switch resp.StatusCode() {
				case http.StatusOK:
					b = resp.Body
				case 400:
					err = fmt.Errorf("%s", resp.JSON400)
				case 401:
					err = fmt.Errorf("%s", resp.JSON401)
				case 403:
					err = fmt.Errorf("%s", resp.JSON403)
				case 408:
					err = fmt.Errorf("%s", resp.JSON408)
				case 409:
					err = fmt.Errorf("%s", resp.JSON409)
				case 500:
					err = fmt.Errorf("%s", resp.JSON500)
				default:
					err = fmt.Errorf("unexpected response status code %d", resp.StatusCode())
				}
			}
		case node.MonitorGlobalExpectUpgraded.String():
			if resp, e := c.PostClusterActionUpdatePkgWithResponse(ctx); e != nil {
				err = e
			} else {
				switch resp.StatusCode() {
				case http.StatusOK:
					b = resp.Body
				case 400:
					err = fmt.Errorf("%s", resp.JSON400)
				case 401:
					err = fmt.Errorf("%s", resp.JSON401)
				case 403:
					err = fmt.Errorf("%s", resp.JSON403)
				case 408:
					err = fmt.Errorf("%s", resp.JSON408)
				case 409:
					err = fmt.Errorf("%s", resp.JSON409)
				case 404:
					err = fmt.Errorf("the daemon of this node does not serve the cluster package update: its opensvc-server is older than this command, upgrade it first with om node update pkg")
				case 500:
					err = fmt.Errorf("%s", resp.JSON500)
				default:
					err = fmt.Errorf("unexpected response status code %d", resp.StatusCode())
				}
			}
		default:
			return false, fmt.Errorf("unexpected target: %s", t.Target)
		}

		// The same answer an object orchestration request gives: the id under
		// a header saying what it is, and whether the request was taken. A
		// bare id on stdout said neither, and skipped the renderer, so the
		// --output the command advertises did nothing.
		var result asyncResult
		if err != nil {
			result.Status = err.Error()
			err = errors.New("orchestration rejected")
		} else if e := json.Unmarshal(b, &orchestrationQueued); e != nil {
			result.Status = e.Error()
			err = errors.New("orchestration rejected")
		} else {
			taken = true
			orchestrationID = orchestrationQueued.OrchestrationID
			if orchestrationQueued.Node != nil {
				acceptedBy = *orchestrationQueued.Node
			}
			result.OrchestrationID = orchestrationID
			result.Status = orchestrationQueued.Status()
		}
		switch {
		case !t.Follow:
			err = errors.Join(err, output.Renderer{
				DefaultOutput: "tab=ORCHESTRATION_ID:orchestration_id,STATUS:status",
				Output:        t.Output,
				Sort:          t.Sort,
				Color:         t.Color,
				Data:          asyncResults{result},
				Colorize:      rawconfig.Colorize,
			}.Print())
		case err != nil:
			// A refusal has no orchestration to follow the logs of.
			err = errors.Join(err, errors.New(result.Status))
		}
	}

	// A follow streams the logs of the orchestration until it ends, so it
	// waits for its end.
	if (t.Wait || t.Follow) && err == nil {
		if t.Follow {
			orchestrationLogs, e := actionlogs.StartOrchestrationLogs(ctx, c, []uuid.UUID{orchestrationID}, t.Output)
			if e != nil {
				_, _ = fmt.Fprintln(os.Stderr, e)
			}
			defer orchestrationLogs.Stop()
		}
		if t.WaitFunc != nil {
			return taken, t.WaitFunc(ctx, c, orchestrationID, acceptedBy)
		}
		return taken, actionrouter.WaitOrchestration(ctx, c, orchestrationID, acceptedBy)
	}

	return taken, err
}

// ErrNoRemoteFunc is the answer of an action asked of a node through the
// api when the command has no remote form.
var ErrNoRemoteFunc = errors.New("this command runs on the local node only, the api serves no remote form of it")

// DoRemote posts the action to a peer node agent API, for synchronous
// execution.
func (t T) DoRemote() (bool, error) {
	if t.AsyncNodeFunc != nil {
		return t.doAsyncNodes()
	}
	if t.RemoteFunc == nil {
		return false, ErrNoRemoteFunc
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
	}
	c, err := client.New(client.WithTimeout(0))
	if err != nil {
		return false, err
	}
	// The selection of the nodes is bounded as the wait is: the client has
	// no timeout of its own.
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if t.WaitDuration > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), t.WaitDuration)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()
	nodenames, err := nodeselector.New(t.NodeSelector, nodeselector.WithClient(c), nodeselector.WithContext(ctx)).Expand()
	if err != nil {
		return false, err
	}

	results := make([]actionrouter.Result, 0)
	resultQ := make(chan actionrouter.Result)
	count := len(nodenames)
	done := 0
	todo := 0
	requesterSessionID := xsession.SessionID().UUID()

	var (
		errs  error
		waitC chan error

		// wait is the end of the execs waited for, which --follow needs
		// to know when to stop streaming their logs.
		wait = t.Wait || t.Follow

		// waitErrs are the nodes whose event stream did not open, by
		// node: the end of their exec is not watched.
		waitErrs = make(map[string]error)
	)

	if wait {
		waitC = make(chan error, count)
	}

	var sessionLogs *actionlogs.ActionLogs
	if t.Follow && len(nodenames) > 0 {
		// Opened before the action is asked, so the stream has its first
		// entries.
		if sessionLogs, err = actionlogs.StartSessionLogs(ctx, c, nodenames, requesterSessionID, t.Output); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}

	for _, nodename := range nodenames {
		if wait {
			if err := t.waitRequesterSessionEnd(ctx, c, nodename, requesterSessionID, waitC); err != nil {
				waitErrs[nodename] = err
			}
		}
		t.nodeDo(ctx, resultQ, nodename, func(ctx context.Context, nodename string) (any, error) {
			return t.RemoteFunc(ctx, nodename)
		})
		todo++
	}
	if todo == 0 {
		sessionLogs.Stop()
		if t.nodesRequired {
			return false, fmt.Errorf("no node matching %s", t.NodeSelector)
		}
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
			Colorize:      rawconfig.Colorize,
			HumanRenderer: func() string { return humanResults(results) },
		}.Print())
	}
	defer sessionLogs.Stop()
	// An action the daemon refused started no exec, whose end would never
	// come. Nor would the end of an exec started on a node whose event
	// stream did not open: nothing reads it, and the command says it can
	// not wait for that node, in place of waiting for ever.
	started := todo
	refused := 0
	for _, result := range results {
		waitErr, unwatched := waitErrs[result.Nodename]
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

// humanResults renders the results of the nodes as the action run on a node
// renders its own, each under the name of its node when there are several.
// The results of the nodes that failed are said on stderr already.
func humanResults(results []actionrouter.Result) string {
	l := make([]actionrouter.Result, 0, len(results))
	for _, r := range results {
		if r.Error == nil && r.Panic == nil {
			l = append(l, r)
		}
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].Nodename < l[j].Nodename })
	s := ""
	for _, r := range l {
		var body string
		if r.HumanRenderer != nil {
			body = r.HumanRenderer()
		}
		if len(results) > 1 {
			s += rawconfig.Colorize.Bold(r.Nodename) + "\n"
		}
		s += body
	}
	return s
}

// waitRequesterSessionEnd watches the events of the node nodename for the end
// of the exec of the session, and sends how it ended to errC. Its error is
// the event stream that did not open: nothing is then sent to errC, and the
// caller must not wait for that node.
func (t T) waitRequesterSessionEnd(ctx context.Context, c *client.T, nodename string, requesterSessionID uuid.UUID, errC chan<- error) error {
	var (
		filters []string
		msg     pubsub.Messager

		err      error
		evReader event.ReadCloser
	)
	filters = []string{
		fmt.Sprintf("NodeMonitorDeleted"),
		fmt.Sprintf("ExecFailed,.session_id=\"%s\"", requesterSessionID),
		fmt.Sprintf("ExecSuccess,.session_id=\"%s\"", requesterSessionID),
	}
	// The end of an exec is published on the bus of the node running it.
	getEvents := c.NewGetEvents().SetFilters(filters).SetNodename(nodename)
	if t.WaitDuration > 0 {
		getEvents = getEvents.SetDuration(t.WaitDuration)
	}
	evReader, err = getEvents.GetReader(ctx)
	if err != nil {
		return fmt.Errorf("can not wait for the end of the action on node %s: %w", nodename, err)
	}

	go func() {
		defer func() {
			_ = evReader.Close()
			if err != nil {
				err = fmt.Errorf("wait requester session end failed on node %s: %w", nodename, err)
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
					err = fmt.Errorf("no more events, wait %s failed: %w", nodename, err)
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
				log.Debug().Msgf("%s: stop waiting requester session id end (deleted)", nodename)
				return
			}
		}
	}()
	return nil
}

func (t T) Do() error {
	return actionrouter.Do(t)
}

func (t T) nodeDo(ctx context.Context, resultQ chan actionrouter.Result, nodename string, fn func(context.Context, string) (any, error)) {
	go func(nodename string) {
		result := actionrouter.Result{
			Nodename: nodename,
		}
		data, err := fn(ctx, nodename)
		result.Data = data
		result.Error = err
		result.HumanRenderer = func() string { return actionrouter.DefaultHumanRenderer(data) }
		resultQ <- result
	}(nodename)
}
