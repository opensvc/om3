package object

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/opensvc/om3/v3/core/oc3path"
	"github.com/opensvc/om3/v3/util/args"
	"github.com/opensvc/om3/v3/util/command"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/httphelper"
	"github.com/opensvc/om3/v3/util/key"
)

type (
	// QueuedAction defines the model for QueuedAction.
	QueuedAction struct {
		Command    string    `json:"command"`
		DequeuedAt time.Time `json:"dequeued_at"`
		Id         int       `json:"id"`
		Nodename   string    `json:"nodename"`
		QueuedAt   time.Time `json:"queued_at"`
		Status     string    `json:"status"`
		SvcId      string    `json:"svc_id"`
		Svcname    string    `json:"svcname"`
	}

	// QueuedActionDone defines the action queued result processed by the node
	QueuedActionDone struct {
		DequeuedAt time.Time `json:"dequeued_at"`
		Id         int       `json:"id"`
		Ret        int       `json:"ret"`
		Stderr     string    `json:"stderr"`
		Stdout     string    `json:"stdout"`
	}

	// QueuedActionRunning defines the model for QueuedActionRunning.
	QueuedActionRunning struct {
		// Ids list of queued action ids
		Ids []int `json:"ids"`
	}

	// QueuedActions defines the model for QueuedActions.
	QueuedActions struct {
		Actions []QueuedAction `json:"actions"`
	}

	oc3dequeue struct {
		oc3 *httphelper.T
	}
)

// collectorRequestTimeout is how long a request of the dequeue to the
// collector may take.
const collectorRequestTimeout = 10 * time.Second

// collectorContext returns the context of one request to the collector.
func collectorContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), collectorRequestTimeout)
}

// Dequeue runs the actions the collector queued for the node, and posts
// their results.
//
// Each request to the collector has a deadline of its own, and the actions
// have none, as in v2: an action is an array disk creation or a service
// action, which can run for minutes, and killing it midway would leave the
// array or the service half changed, with no result telling the collector
// so.
func (t *Node) Dequeue() error {
	log.Info().Msg("fetch actions from collector")

	oc3, err := t.CollectorFeeder()
	if err != nil {
		return err
	}
	var refusal string
	if !t.MergedConfig().GetBool(key.New(kwCollectorActions.Section, kwCollectorActions.Option)) {
		refusal = fmt.Sprintf("refused: node %s does not run the actions of the collector, %s is not true", hostname.Hostname(), kwCollectorActions.String())
	}
	return dequeue(&oc3dequeue{oc3: oc3}, refusal)
}

// dequeuer is the collector side of the dequeue.
type dequeuer interface {
	getActions(ctx context.Context) ([]QueuedAction, error)
	ackReceive(ctx context.Context, ids []int) error
	sendDone(ctx context.Context, result QueuedActionDone) error
}

// dequeue fetches the actions the collector queued for the node, runs them,
// and posts their results. With a refusal, as when the node does not run
// the actions of the collector, an action is not run: it is taken all the
// same, and its result says the refusal, so the collector shows why, and
// stops telling the node it has actions queued.
func dequeue(runner dequeuer, refusal string) error {
	ctx, cancel := collectorContext()
	queuedActions, err := runner.getActions(ctx)
	cancel()
	if err != nil {
		return fmt.Errorf("dequeue actions: %w", err)
	}
	log.Info().Msgf("fetch %d actions from collector", len(queuedActions))

	if len(queuedActions) == 0 {
		return nil
	}

	ids := make([]int, 0, len(queuedActions))
	for _, a := range queuedActions {
		ids = append(ids, a.Id)
	}
	ctx, cancel = collectorContext()
	err = runner.ackReceive(ctx, ids)
	cancel()
	if err != nil {
		return fmt.Errorf("dequeue action running: %w", err)
	}

	for _, action := range queuedActions {
		var (
			done QueuedActionDone
			err1 error
		)
		if refusal != "" {
			log.Warn().Msgf("dequeue action %d: %s: %s", action.Id, action.Command, refusal)
			done = QueuedActionDone{
				Id:         action.Id,
				DequeuedAt: time.Now(),
				Ret:        1,
				Stderr:     refusal,
			}
		} else {
			done, err1 = action.exec(context.Background())
			if err1 != nil {
				log.Error().Msgf("dequeue action %d: %d", action.Id, done.Ret)
			} else {
				log.Info().Msgf("dequeue action %d: %d", action.Id, done.Ret)
			}
		}
		err = errors.Join(err, err1)

		ctx, cancel := collectorContext()
		err2 := runner.sendDone(ctx, done)
		cancel()
		err = errors.Join(err, err2)
	}

	return err
}

func (t *oc3dequeue) ackReceive(ctx context.Context, ids []int) error {
	var (
		req  *http.Request
		resp *http.Response
		err  error

		ioReader io.Reader

		method = http.MethodPost
		path   = oc3path.FeedNodeActionQRunning
	)

	data := &QueuedActionRunning{
		Ids: ids,
	}
	if b, err := json.Marshal(data); err != nil {
		return fmt.Errorf("encode request body: %w", err)
	} else {
		ioReader = bytes.NewBuffer(b)
	}

	req, err = t.oc3.NewRequestWithContext(ctx, method, path, ioReader)
	if err != nil {
		return fmt.Errorf("create request %s %s: %w", method, path, err)
	}

	resp, err = t.oc3.Do(req)
	if err != nil {
		return fmt.Errorf("collector %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	return CollectorResponseStatusCheck(resp, method, path, []int{http.StatusAccepted})
}

func (t *oc3dequeue) sendDone(ctx context.Context, result QueuedActionDone) error {
	var (
		req  *http.Request
		resp *http.Response
		err  error

		ioReader io.Reader

		method = http.MethodPost
		path   = oc3path.FeedNodeActionQDone
	)

	if b, err := json.Marshal(result); err != nil {
		return fmt.Errorf("encode request body: %w", err)
	} else {
		ioReader = bytes.NewBuffer(b)
	}

	req, err = t.oc3.NewRequestWithContext(ctx, method, path, ioReader)
	if err != nil {
		return fmt.Errorf("create request %s %s: %w", method, path, err)
	}

	resp, err = t.oc3.Do(req)
	if err != nil {
		return fmt.Errorf("collector %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	return CollectorResponseStatusCheck(resp, method, path, []int{http.StatusAccepted})
}

func (t *oc3dequeue) getActions(ctx context.Context) ([]QueuedAction, error) {
	var (
		req  *http.Request
		resp *http.Response
		err  error

		method = http.MethodGet
		path   = oc3path.FeedNodeActionQ
	)

	req, err = t.oc3.NewRequestWithContext(ctx, method, path, nil)
	if err != nil {
		return nil, fmt.Errorf("create request %s %s: %w", method, path, err)
	}

	resp, err = t.oc3.Do(req)
	if err != nil {
		return nil, fmt.Errorf("collector %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if err := CollectorResponseStatusCheck(resp, method, path, []int{http.StatusOK}); err != nil {
		return nil, err
	}

	dec := json.NewDecoder(resp.Body)
	data := &QueuedActions{}
	if err := dec.Decode(data); err != nil {
		return nil, fmt.Errorf("decode response body: %w", err)
	}
	return data.Actions, nil
}

func (a *QueuedAction) exec(ctx context.Context) (QueuedActionDone, error) {
	failedResult := func(err error) QueuedActionDone {
		return QueuedActionDone{
			Id:         a.Id,
			DequeuedAt: time.Now(),
			Ret:        1,
			Stderr:     err.Error(),
		}
	}
	cmd, err := a.asCmd(ctx)
	if err != nil {
		return failedResult(err), err
	}
	log.Info().Msgf("run deueued action %d: %s", a.Id, cmd.String())
	if err := cmd.Start(); err != nil {
		return failedResult(err), err
	}
	err = cmd.Wait()

	result := QueuedActionDone{
		Id:         a.Id,
		DequeuedAt: time.Now(),
		Ret:        cmd.ExitCode(),
		Stderr:     string(cmd.Stderr()),
		Stdout:     string(cmd.Stdout()),
	}
	return result, err
}

// asCmd returns the om command of a queued action: a service action runs
// under "svc -s <name>", a node action under "node", and an action of the
// whole cluster, which the collector queues on one of its nodes as a command
// starting with "cluster", runs as it is.
func (a *QueuedAction) asCmd(ctx context.Context) (*command.T, error) {
	cmdArgs, err := a.cmdArgs()
	if err != nil {
		return nil, err
	}
	cmd := command.New(
		command.WithName(os.Args[0]),
		command.WithArgs(cmdArgs),
		command.WithContext(ctx),
		command.WithBufferedStderr(),
		command.WithBufferedStdout(),
	)
	return cmd, nil
}

func (a *QueuedAction) cmdArgs() ([]string, error) {
	parsed, err := args.Parse(a.Command)
	if err != nil {
		return nil, fmt.Errorf("parse action command: %w", err)
	}
	words := parsed.Get()
	var cmdArgs []string
	switch {
	case a.Svcname != "":
		cmdArgs = append(cmdArgs, "svc", "-s", a.Svcname)
	case a.SvcId != "":
	case len(words) > 0 && words[0] == "cluster":
	default:
		cmdArgs = append(cmdArgs, "node")
	}
	return append(cmdArgs, words...), nil
}
